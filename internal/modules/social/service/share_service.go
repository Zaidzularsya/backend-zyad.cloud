package service

import (
	"context"
	"strings"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

const (
	// shareCardLimit is the number of cards on every share page list.
	shareCardLimit = 6
	// shareTrendingWindow bounds the age of "Lagi ramai" posts before the
	// list is topped up with the newest posts.
	shareTrendingWindow = 7 * 24 * time.Hour
	maxShareHandleLen   = 64
)

// ShareStore is the anonymous read side for the share pages
// (repository.ShareRepository).
type ShareStore interface {
	ListTrending(ctx context.Context, excludePostID string, since time.Time, limit int) ([]domain.PostView, error)
	ListRecentWithPhotos(ctx context.Context, excludePostIDs []string, limit int) ([]domain.PostView, error)
	ResolvePageSlug(ctx context.Context, slug string) (string, error)
}

// ShareService reads what a logged-out visitor may see on /p /u /t /r. Every
// read uses domain.AnonymousViewerID, so nothing viewer-specific leaks.
type ShareService struct {
	store    ShareStore
	feed     *FeedService
	profiles *ProfileService
	pages    *PagePublicService
	clock    func() time.Time
}

func NewShareService(store ShareStore, feed *FeedService, profiles *ProfileService, pages *PagePublicService, clock func() time.Time) *ShareService {
	if clock == nil {
		clock = time.Now
	}
	return &ShareService{store: store, feed: feed, profiles: profiles, pages: pages, clock: clock}
}

// Post returns a post as an anonymous viewer. A non-UUID id or any post the
// visitor may not see is ErrPostNotFound.
func (s *ShareService) Post(ctx context.Context, postID string) (PostDTO, error) {
	if !feedUUIDPattern.MatchString(postID) {
		return PostDTO{}, domain.ErrPostNotFound
	}
	return s.feed.Get(ctx, domain.AnonymousViewerID, strings.ToLower(postID))
}

// Trending returns up to six "Lagi ramai" posts: the top posts of the last 7
// days, topped up with the newest posts with a photo. excludePostID (may be "")
// and duplicates are left out.
func (s *ShareService) Trending(ctx context.Context, excludePostID string) ([]PostDTO, error) {
	excludePostID = strings.ToLower(excludePostID)
	since := s.clock().Add(-shareTrendingWindow)
	hot, err := s.store.ListTrending(ctx, excludePostID, since, shareCardLimit)
	if err != nil {
		return nil, err
	}
	if len(hot) > shareCardLimit {
		hot = hot[:shareCardLimit]
	}
	views := hot
	if missing := shareCardLimit - len(hot); missing > 0 {
		exclude := make([]string, 0, len(hot)+1)
		if excludePostID != "" {
			exclude = append(exclude, excludePostID)
		}
		for _, v := range hot {
			exclude = append(exclude, v.ID)
		}
		recent, err := s.store.ListRecentWithPhotos(ctx, exclude, missing)
		if err != nil {
			return nil, err
		}
		if len(recent) > missing {
			recent = recent[:missing]
		}
		views = append(append([]domain.PostView{}, hot...), recent...)
	}
	return s.feed.PublishedPage(views, shareCardLimit).Items, nil
}

// Profile returns the public profile and its six newest posts. A missing,
// suspended or deleted user is ErrSocialUserNotFound.
func (s *ShareService) Profile(ctx context.Context, username string) (ProfileDTO, []PostDTO, error) {
	username = strings.TrimSpace(username)
	if username == "" || len(username) > maxShareHandleLen {
		return ProfileDTO{}, nil, domain.ErrSocialUserNotFound
	}
	profile, err := s.profiles.GetByUsername(ctx, domain.AnonymousViewerID, username)
	if err != nil {
		return ProfileDTO{}, nil, err
	}
	page, err := s.profiles.ListUserPosts(ctx, domain.AnonymousViewerID, profile.ID, "", shareCardLimit)
	if err != nil {
		return ProfileDTO{}, nil, err
	}
	return profile, page.Items, nil
}

// Tenant returns the public tenant page and its six newest posts. An unknown or
// inactive slug is ErrPageNotFound.
func (s *ShareService) Tenant(ctx context.Context, slug string) (PublicPageDTO, []PostDTO, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if slug == "" || len(slug) > maxShareHandleLen {
		return PublicPageDTO{}, nil, domain.ErrPageNotFound
	}
	orgID, err := s.store.ResolvePageSlug(ctx, slug)
	if err != nil {
		return PublicPageDTO{}, nil, err
	}
	page, err := s.pages.Get(ctx, domain.AnonymousViewerID, orgID)
	if err != nil {
		return PublicPageDTO{}, nil, err
	}
	posts, err := s.pages.ListPosts(ctx, domain.AnonymousViewerID, orgID, "", shareCardLimit)
	if err != nil {
		return PublicPageDTO{}, nil, err
	}
	return page, posts.Items, nil
}
