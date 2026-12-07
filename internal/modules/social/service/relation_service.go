package service

import (
	"context"
	"time"

	inboxdomain "zyad.cloud/internal/modules/inbox/domain"
	inboxservice "zyad.cloud/internal/modules/inbox/service"
	"zyad.cloud/internal/modules/social/domain"
)

// RelationStore is the follow/block/mute persistence (repository.RelationRepository).
type RelationStore interface {
	Follow(ctx context.Context, follower, followee string, now time.Time) (int, error)
	Unfollow(ctx context.Context, follower, followee string) (int, error)
	Block(ctx context.Context, blocker, blocked string, now time.Time) error
	Unblock(ctx context.Context, blocker, blocked string) error
	Mute(ctx context.Context, muter, muted string, now time.Time) error
	Unmute(ctx context.Context, muter, muted string) error
	ListBlocks(ctx context.Context, userID string, after *domain.Cursor, limit int) ([]domain.UserSummary, error)
	ListMutes(ctx context.Context, userID string, after *domain.Cursor, limit int) ([]domain.UserSummary, error)
	ListFollowers(ctx context.Context, targetID, viewerID string, after *domain.Cursor, limit int) ([]domain.UserSummary, error)
	ListFollowing(ctx context.Context, targetID, viewerID string, after *domain.Cursor, limit int) ([]domain.UserSummary, error)
}

// FollowResult is the follow state after a follow/unfollow.
type FollowResult struct {
	Following     bool
	FollowerCount int
}

// UserPage is one keyset page of users; NextCursor is "" on the last page.
type UserPage struct {
	Items      []domain.UserSummary
	NextCursor string
}

// RelationService implements follow, block and mute.
type RelationService struct {
	store      RelationStore
	events     EventSink
	clock      func() time.Time
	suspension SuspensionChecker
	notify     notifier
}

func NewRelationService(store RelationStore, events EventSink, clock func() time.Time) *RelationService {
	if events == nil {
		events = NopEventSink{}
	}
	if clock == nil {
		clock = time.Now
	}
	return &RelationService{store: store, events: events, clock: clock}
}

// WithSuspension makes follow refuse suspended users (unfollow, block and mute stay allowed).
func (s *RelationService) WithSuspension(g SuspensionChecker) *RelationService {
	s.suspension = g
	return s
}

// WithNotifications emits a follow notification. A nil sink or lookup leaves it off.
func (s *RelationService) WithNotifications(sink inboxservice.Sink, lookup NotifyLookup) *RelationService {
	s.notify = notifier{sink: sink, lookup: lookup}
	return s
}

func (s *RelationService) Follow(ctx context.Context, userID, targetID string) (FollowResult, error) {
	if userID == targetID {
		return FollowResult{}, domain.ErrCannotFollowSelf
	}
	if err := requireNotSuspended(ctx, s.suspension, userID, s.clock()); err != nil {
		return FollowResult{}, err
	}
	n, err := s.store.Follow(ctx, userID, targetID, s.clock().UTC())
	if err != nil {
		return FollowResult{}, err
	}
	s.emit(ctx, userID, domain.EventFollow)
	if s.notify.enabled() {
		// DedupeKey: following again after an unfollow does not notify twice.
		s.notify.send(context.WithoutCancel(ctx), inboxdomain.Entry{
			UserID: targetID, ActorUserID: userID, Type: inboxdomain.TypeFollow,
			TargetType: "user", TargetID: userID, DedupeKey: "follow:" + userID,
		})
	}
	return FollowResult{Following: true, FollowerCount: n}, nil
}

func (s *RelationService) Unfollow(ctx context.Context, userID, targetID string) (FollowResult, error) {
	if userID == targetID {
		return FollowResult{}, domain.ErrCannotFollowSelf
	}
	n, err := s.store.Unfollow(ctx, userID, targetID)
	if err != nil {
		return FollowResult{}, err
	}
	return FollowResult{FollowerCount: n}, nil
}

func (s *RelationService) Block(ctx context.Context, userID, targetID string) error {
	if userID == targetID {
		return domain.ErrCannotTargetSelf
	}
	return s.store.Block(ctx, userID, targetID, s.clock().UTC())
}

func (s *RelationService) Unblock(ctx context.Context, userID, targetID string) error {
	if userID == targetID {
		return domain.ErrCannotTargetSelf
	}
	return s.store.Unblock(ctx, userID, targetID)
}

func (s *RelationService) Mute(ctx context.Context, userID, targetID string) error {
	if userID == targetID {
		return domain.ErrCannotTargetSelf
	}
	if err := s.store.Mute(ctx, userID, targetID, s.clock().UTC()); err != nil {
		return err
	}
	s.emit(ctx, userID, domain.EventHide)
	return nil
}

func (s *RelationService) Unmute(ctx context.Context, userID, targetID string) error {
	if userID == targetID {
		return domain.ErrCannotTargetSelf
	}
	return s.store.Unmute(ctx, userID, targetID)
}

func (s *RelationService) ListBlocks(ctx context.Context, userID, cursor string, limit int) (UserPage, error) {
	return s.page(cursor, limit, func(after *domain.Cursor, n int) ([]domain.UserSummary, error) {
		return s.store.ListBlocks(ctx, userID, after, n)
	})
}

func (s *RelationService) ListMutes(ctx context.Context, userID, cursor string, limit int) (UserPage, error) {
	return s.page(cursor, limit, func(after *domain.Cursor, n int) ([]domain.UserSummary, error) {
		return s.store.ListMutes(ctx, userID, after, n)
	})
}

func (s *RelationService) ListFollowers(ctx context.Context, viewerID, targetID, cursor string, limit int) (UserPage, error) {
	return s.page(cursor, limit, func(after *domain.Cursor, n int) ([]domain.UserSummary, error) {
		return s.store.ListFollowers(ctx, targetID, viewerID, after, n)
	})
}

func (s *RelationService) ListFollowing(ctx context.Context, viewerID, targetID, cursor string, limit int) (UserPage, error) {
	return s.page(cursor, limit, func(after *domain.Cursor, n int) ([]domain.UserSummary, error) {
		return s.store.ListFollowing(ctx, targetID, viewerID, after, n)
	})
}

// page fetches limit+1 rows to learn whether another page exists.
func (s *RelationService) page(cursor string, limit int, fetch func(*domain.Cursor, int) ([]domain.UserSummary, error)) (UserPage, error) {
	after, err := parseCursor(cursor)
	if err != nil {
		return UserPage{}, err
	}
	limit = clampFeedLimit(limit)
	items, err := fetch(after, limit+1)
	if err != nil {
		return UserPage{}, err
	}
	next := ""
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		next = domain.Cursor{At: last.At, ID: last.ID}.Encode()
	}
	return UserPage{Items: items, NextCursor: next}, nil
}

// emit records a post-less server event; failures are the sink's to swallow.
func (s *RelationService) emit(ctx context.Context, userID, typ string) {
	s.events.Emit(ctx, domain.Event{UserID: &userID, Type: typ, CreatedAt: s.clock().UTC()})
}
