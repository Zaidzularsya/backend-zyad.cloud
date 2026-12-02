package service

import (
	"context"
	"strings"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/region/domain"
)

// ServiceAreaStore persists an organization's service area districts inside its tenant scope.
type ServiceAreaStore interface {
	// List returns the stored districts with ancestor names.
	List(ctx context.Context, scope coretenant.Context) ([]RegionWithAncestors, error)
	// Replace swaps the whole list and writes the audit row in one transaction.
	Replace(ctx context.Context, scope coretenant.Context, in domain.ServiceAreaReplace) error
}

// DistrictValidator is satisfied by RegionService.
type DistrictValidator interface {
	// ValidateDistricts returns *domain.InvalidRegionCodeError for the first code that is not
	// an active district.
	ValidateDistricts(ctx context.Context, codes []string) error
}

// LimitReader returns an organization's cap for a quota key; nil means unlimited.
// Implemented by the organization module's QuotaEnforcer (wired in internal/app).
type LimitReader interface {
	Limit(ctx context.Context, organizationID, featureKey string) (*int64, error)
}

// ServiceAreaView is an organization's service area with its quota state.
type ServiceAreaView struct {
	Items     []RegionWithAncestors
	Used      int
	Limit     *int64
	OverLimit bool
}

type ServiceAreaService struct {
	store     ServiceAreaStore
	districts DistrictValidator
	limits    LimitReader
}

func NewServiceAreaService(store ServiceAreaStore, districts DistrictValidator, limits LimitReader) *ServiceAreaService {
	return &ServiceAreaService{store: store, districts: districts, limits: limits}
}

func (s *ServiceAreaService) List(ctx context.Context, scope coretenant.Context) (ServiceAreaView, error) {
	limit, err := s.limits.Limit(ctx, scope.OrganizationID(), domain.FeatureMaxServiceAreas)
	if err != nil {
		return ServiceAreaView{}, err
	}
	return s.view(ctx, scope, limit)
}

// Replace sets the organization's service area to codes (deduplicated). Every code must be an
// active district. The new count may exceed the limit only when it does not grow the current
// count, so a tenant left over the limit (e.g. after a grant expired) can still remove or swap
// districts.
//
// The limit is checked before the codes are validated, so an oversized list is rejected
// without validating it; the codes are then validated in one query. The authoritative limit
// check runs again inside the store transaction, under the per-organization lock.
func (s *ServiceAreaService) Replace(ctx context.Context, scope coretenant.Context, actorUserID string, codes []string) (ServiceAreaView, error) {
	unique := dedupCodes(codes)
	limit, err := s.limits.Limit(ctx, scope.OrganizationID(), domain.FeatureMaxServiceAreas)
	if err != nil {
		return ServiceAreaView{}, err
	}
	allow := func(current int) error {
		if limit != nil && int64(len(unique)) > *limit && len(unique) > current {
			return &domain.ServiceAreaLimitExceededError{Limit: *limit}
		}
		return nil
	}
	// Only a list above the limit can fail the check, so only then read the current count.
	if limit != nil && int64(len(unique)) > *limit {
		current, err := s.store.List(ctx, scope)
		if err != nil {
			return ServiceAreaView{}, err
		}
		if err := allow(len(current)); err != nil {
			return ServiceAreaView{}, err
		}
	}
	if err := s.districts.ValidateDistricts(ctx, unique); err != nil {
		return ServiceAreaView{}, err
	}
	err = s.store.Replace(ctx, scope, domain.ServiceAreaReplace{
		Codes:       unique,
		ActorUserID: actorUserID,
		Allow: func(_ context.Context, current []string) error {
			return allow(len(current))
		},
	})
	if err != nil {
		return ServiceAreaView{}, err
	}
	return s.view(ctx, scope, limit)
}

func (s *ServiceAreaService) view(ctx context.Context, scope coretenant.Context, limit *int64) (ServiceAreaView, error) {
	items, err := s.store.List(ctx, scope)
	if err != nil {
		return ServiceAreaView{}, err
	}
	if items == nil {
		items = []RegionWithAncestors{}
	}
	return ServiceAreaView{
		Items:     items,
		Used:      len(items),
		Limit:     limit,
		OverLimit: limit != nil && int64(len(items)) > *limit,
	}, nil
}

// dedupCodes trims codes and drops repeats, keeping first-seen order.
func dedupCodes(codes []string) []string {
	seen := make(map[string]bool, len(codes))
	out := make([]string, 0, len(codes))
	for _, c := range codes {
		c = strings.TrimSpace(c)
		if seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}
