package service

import (
	"context"
	"errors"
	"time"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/social/domain"
)

// PageSource reads what a page snapshot needs from tables the social module does
// not own (organizations, landing branding, service areas). The adapter lives in
// internal/app and runs in the given tenant context.
type PageSource interface {
	// Eligibility reports whether the organization may have a page; reason is a
	// stable machine string when not allowed (not_customer, inactive, checkout_workspace).
	Eligibility(ctx context.Context, scope coretenant.Context) (allowed bool, reason string, err error)
	Snapshot(ctx context.Context, scope coretenant.Context) (domain.PageSnapshot, error)
}

// PageStore persists social_pages.
type PageStore interface {
	Upsert(ctx context.Context, orgID, actorID string, snap domain.PageSnapshot, now time.Time) (domain.Page, error)
	Deactivate(ctx context.Context, orgID string, now time.Time) error
	Get(ctx context.Context, orgID string) (domain.Page, error)
}

// Page status values reported by PageService.Status; "none" = never activated.
const pageStatusNone = "none"

// PageStatusDTO is the tenant's own page state plus whether it can activate.
type PageStatusDTO struct {
	Status      string
	CanActivate bool
	Reason      *string
	Page        *domain.Page
}

type PageService struct {
	source PageSource
	store  PageStore
	clock  func() time.Time
}

func NewPageService(source PageSource, store PageStore, clock func() time.Time) *PageService {
	return &PageService{source: source, store: store, clock: clock}
}

func (s *PageService) Status(ctx context.Context, scope coretenant.Context) (PageStatusDTO, error) {
	allowed, reason, err := s.source.Eligibility(ctx, scope)
	if err != nil {
		return PageStatusDTO{}, err
	}
	out := PageStatusDTO{Status: pageStatusNone, CanActivate: allowed}
	if !allowed {
		out.Reason = &reason
	}
	page, err := s.store.Get(ctx, scope.OrganizationID())
	switch {
	case err == nil:
		out.Status = page.Status
		out.Page = &page
	case errors.Is(err, domain.ErrPageNotFound):
	default:
		return PageStatusDTO{}, err
	}
	return out, nil
}

// Activate activates the page or refreshes its snapshot. The snapshot is read
// first (tenant context), then stored in the social table's own write.
func (s *PageService) Activate(ctx context.Context, scope coretenant.Context, actorID string) (domain.Page, error) {
	allowed, _, err := s.source.Eligibility(ctx, scope)
	if err != nil {
		return domain.Page{}, err
	}
	if !allowed {
		return domain.Page{}, domain.ErrPageNotAllowed
	}
	snap, err := s.source.Snapshot(ctx, scope)
	if err != nil {
		return domain.Page{}, err
	}
	return s.store.Upsert(ctx, scope.OrganizationID(), actorID, snap, s.clock())
}

// Deactivate hides the page and keeps its posts and followers. A tenant that
// never activated has nothing to deactivate (ErrPageNotFound); repeating it is fine.
func (s *PageService) Deactivate(ctx context.Context, scope coretenant.Context) error {
	return s.store.Deactivate(ctx, scope.OrganizationID(), s.clock())
}
