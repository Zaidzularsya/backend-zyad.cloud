package service

import (
	"context"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

// SaveStore is the saved-post persistence (repository.SaveRepository).
type SaveStore interface {
	// Save reports whether a new row was inserted (false on a repeat save).
	Save(ctx context.Context, userID, postID string, now time.Time) (bool, error)
	Unsave(ctx context.Context, userID, postID string) error
	ListSaved(ctx context.Context, userID string, after *domain.Cursor, limit int) ([]domain.PostView, error)
}

// SavedPager renders saved views into a signed page keyed on save time (FeedService).
type SavedPager interface {
	SavedPage(views []domain.PostView, limit int) FeedPage
}

// SaveService implements saving posts and the saved list.
type SaveService struct {
	store  SaveStore
	posts  SavedPager
	events EventSink
	clock  func() time.Time
}

func NewSaveService(store SaveStore, posts SavedPager, events EventSink, clock func() time.Time) *SaveService {
	if events == nil {
		events = NopEventSink{}
	}
	if clock == nil {
		clock = time.Now
	}
	return &SaveService{store: store, posts: posts, events: events, clock: clock}
}

// Save is idempotent; the event is emitted only when a row was inserted.
func (s *SaveService) Save(ctx context.Context, userID, postID string) error {
	now := s.clock().UTC()
	inserted, err := s.store.Save(ctx, userID, postID, now)
	if err != nil {
		return err
	}
	if inserted {
		s.events.Emit(ctx, domain.Event{UserID: &userID, PostID: postID, Type: domain.EventSave, CreatedAt: now})
	}
	return nil
}

func (s *SaveService) Unsave(ctx context.Context, userID, postID string) error {
	return s.store.Unsave(ctx, userID, postID)
}

func (s *SaveService) ListSaved(ctx context.Context, userID, cursor string, limit int) (FeedPage, error) {
	after, err := parseCursor(cursor)
	if err != nil {
		return FeedPage{}, err
	}
	limit = clampFeedLimit(limit)
	views, err := s.store.ListSaved(ctx, userID, after, limit+1)
	if err != nil {
		return FeedPage{}, err
	}
	return s.posts.SavedPage(views, limit), nil
}
