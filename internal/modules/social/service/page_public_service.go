package service

import (
	"context"
	"log/slog"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

// PagePublicStore is the viewer-facing page persistence (repository.PagePublicRepository).
type PagePublicStore interface {
	FollowPage(ctx context.Context, userID, orgID string, now time.Time) (int, error)
	UnfollowPage(ctx context.Context, userID, orgID string) (int, error)
	GetPublicPage(ctx context.Context, orgID, viewerID string) (domain.PublicPage, error)
	ListPagePosts(ctx context.Context, orgID, viewerID string, after *domain.Cursor, limit int) ([]domain.PostView, error)
}

// PublicPageDTO is a public page plus its resolved service-area names.
type PublicPageDTO struct {
	domain.PublicPage
	ServiceAreas []RegionNameDTO
}

// PagePublicService serves follow, the public page and its post list.
type PagePublicService struct {
	store   PagePublicStore
	regions RegionNamer
	posts   PostPager
	clock   func() time.Time
	// suspension is optional; see WithSuspension.
	suspension SuspensionChecker
}

func NewPagePublicService(store PagePublicStore, regions RegionNamer, posts PostPager, clock func() time.Time) *PagePublicService {
	if clock == nil {
		clock = time.Now
	}
	return &PagePublicService{store: store, regions: regions, posts: posts, clock: clock}
}

// WithSuspension makes following a page refuse suspended users (unfollow stays allowed).
func (s *PagePublicService) WithSuspension(g SuspensionChecker) *PagePublicService {
	s.suspension = g
	return s
}

func (s *PagePublicService) Follow(ctx context.Context, userID, orgID string) (FollowResult, error) {
	if err := requireNotSuspended(ctx, s.suspension, userID, s.clock()); err != nil {
		return FollowResult{}, err
	}
	n, err := s.store.FollowPage(ctx, userID, orgID, s.clock().UTC())
	if err != nil {
		return FollowResult{}, err
	}
	return FollowResult{Following: true, FollowerCount: n}, nil
}

func (s *PagePublicService) Unfollow(ctx context.Context, userID, orgID string) (FollowResult, error) {
	n, err := s.store.UnfollowPage(ctx, userID, orgID)
	if err != nil {
		return FollowResult{}, err
	}
	return FollowResult{FollowerCount: n}, nil
}

// Get never fails the page because of a region lookup: a code that errors or is
// no longer a usable district is left out of service_areas.
func (s *PagePublicService) Get(ctx context.Context, viewerID, orgID string) (PublicPageDTO, error) {
	p, err := s.store.GetPublicPage(ctx, orgID, viewerID)
	if err != nil {
		return PublicPageDTO{}, err
	}
	out := PublicPageDTO{PublicPage: p, ServiceAreas: []RegionNameDTO{}}
	if s.regions == nil {
		return out, nil
	}
	for _, code := range p.ServiceAreaCodes {
		region, err := s.regions.Describe(ctx, code)
		if err != nil {
			slog.WarnContext(ctx, "social page region lookup failed", "error", err)
			continue
		}
		if region != nil {
			out.ServiceAreas = append(out.ServiceAreas, *region)
		}
	}
	return out, nil
}

// ListPosts returns the page's visible posts (mutes are not applied).
func (s *PagePublicService) ListPosts(ctx context.Context, viewerID, orgID, cursor string, limit int) (FeedPage, error) {
	after, err := parseCursor(cursor)
	if err != nil {
		return FeedPage{}, err
	}
	limit = clampFeedLimit(limit)
	views, err := s.store.ListPagePosts(ctx, orgID, viewerID, after, limit+1)
	if err != nil {
		return FeedPage{}, err
	}
	return s.posts.PublishedPage(views, limit), nil
}
