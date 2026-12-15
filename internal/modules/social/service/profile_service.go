package service

import (
	"context"
	"log/slog"

	"zyad.cloud/internal/modules/social/domain"
)

// RegionNameDTO names a district for the profile. It is defined here so the
// social module never imports the region module.
type RegionNameDTO struct {
	Code         string
	DistrictName string
	RegencyName  string
}

// RegionNamer resolves a district code to display names; implemented in
// internal/app. (nil, nil) means "no usable region" (profile shows null).
type RegionNamer interface {
	Describe(ctx context.Context, code string) (*RegionNameDTO, error)
}

// ProfileStore is the profile persistence (repository.ProfileRepository).
type ProfileStore interface {
	GetProfile(ctx context.Context, targetID, viewerID string) (domain.Profile, error)
	ResolveUsername(ctx context.Context, username string) (string, error)
	ListUserPosts(ctx context.Context, targetID, viewerID string, after *domain.Cursor, limit int) ([]domain.PostView, error)
	SearchUsers(ctx context.Context, viewerID, q string, limit int) ([]domain.UserSummary, error)
}

// PostPager renders post views into a signed page (FeedService).
type PostPager interface {
	PublishedPage(views []domain.PostView, limit int) FeedPage
}

// ProfileDTO is a profile plus its resolved region names.
type ProfileDTO struct {
	domain.Profile
	Region *RegionNameDTO
}

// ProfileService serves public profiles and a user's post list.
type ProfileService struct {
	store   ProfileStore
	regions RegionNamer
	posts   PostPager
}

func NewProfileService(store ProfileStore, regions RegionNamer, posts PostPager) *ProfileService {
	return &ProfileService{store: store, regions: regions, posts: posts}
}

func (s *ProfileService) Get(ctx context.Context, viewerID, targetID string) (ProfileDTO, error) {
	p, err := s.store.GetProfile(ctx, targetID, viewerID)
	if err != nil {
		return ProfileDTO{}, err
	}
	return s.withRegion(ctx, p), nil
}

func (s *ProfileService) GetByUsername(ctx context.Context, viewerID, username string) (ProfileDTO, error) {
	id, err := s.store.ResolveUsername(ctx, username)
	if err != nil {
		return ProfileDTO{}, err
	}
	return s.Get(ctx, viewerID, id)
}

// SearchLimit is the maximum number of users one search returns.
const SearchLimit = 20

// SearchUsers returns users whose name or username matches q (already trimmed
// and length-checked by the caller), excluding the viewer, blocks and suspended users.
func (s *ProfileService) SearchUsers(ctx context.Context, viewerID, q string) ([]domain.UserSummary, error) {
	return s.store.SearchUsers(ctx, viewerID, q, SearchLimit)
}

// withRegion never fails the profile because of a region lookup: on error or
// an unusable code the region is null.
func (s *ProfileService) withRegion(ctx context.Context, p domain.Profile) ProfileDTO {
	out := ProfileDTO{Profile: p}
	if p.RegionCode == nil || *p.RegionCode == "" || s.regions == nil {
		return out
	}
	region, err := s.regions.Describe(ctx, *p.RegionCode)
	if err != nil {
		slog.WarnContext(ctx, "social profile region lookup failed", "error", err)
		return out
	}
	out.Region = region
	return out
}

// ListUserPosts returns the target's visible posts (mutes are not applied).
func (s *ProfileService) ListUserPosts(ctx context.Context, viewerID, targetID, cursor string, limit int) (FeedPage, error) {
	after, err := parseCursor(cursor)
	if err != nil {
		return FeedPage{}, err
	}
	limit = clampFeedLimit(limit)
	views, err := s.store.ListUserPosts(ctx, targetID, viewerID, after, limit+1)
	if err != nil {
		return FeedPage{}, err
	}
	return s.posts.PublishedPage(views, limit), nil
}
