// Package service implements the notification inbox use cases.
package service

import (
	"context"
	"log/slog"
	"time"

	"zyad.cloud/internal/core/realtime/userbus"
	"zyad.cloud/internal/modules/inbox/domain"
)

const (
	defaultLimit = 20
	maxLimit     = 50
)

// Sink is used by other modules (social, crm, worker) to emit notifications.
// It never returns an error to the caller; failures are logged.
type Sink interface {
	Notify(ctx context.Context, e domain.Entry)
}

// Publisher pushes realtime events to a user.
type Publisher = userbus.Publisher

type Repository interface {
	Insert(ctx context.Context, e domain.Entry) (inserted bool, err error)
	List(ctx context.Context, userID string, after *domain.Cursor, limit int) ([]domain.Notification, error)
	UnreadCount(ctx context.Context, userID string) (int, error)
	MarkRead(ctx context.Context, userID string, ids []string) (int, error)
}

type Page struct {
	Items      []domain.Notification
	NextCursor string
}

type InboxService struct {
	repo  Repository
	pub   Publisher
	clock func() time.Time
}

func NewInboxService(repo Repository, pub Publisher, clock func() time.Time) *InboxService {
	if clock == nil {
		clock = time.Now
	}
	return &InboxService{repo: repo, pub: pub, clock: clock}
}

var _ Sink = (*InboxService)(nil)

// Notify stores the entry and pushes the new unread count. Self-notifications
// are ignored; repository errors are logged and swallowed.
func (s *InboxService) Notify(ctx context.Context, e domain.Entry) {
	if e.UserID == "" || (e.ActorUserID != "" && e.UserID == e.ActorUserID) {
		return
	}
	inserted, err := s.repo.Insert(ctx, e)
	if err != nil {
		slog.ErrorContext(ctx, "inbox: insert notification failed", "type", e.Type, "user_id", e.UserID, "error", err)
		return
	}
	if !inserted || s.pub == nil {
		return
	}
	unread, err := s.repo.UnreadCount(ctx, e.UserID)
	if err != nil {
		slog.ErrorContext(ctx, "inbox: unread count failed", "user_id", e.UserID, "error", err)
		return
	}
	s.pub.PublishUser(ctx, e.UserID, userbus.Event{Type: "notification.new", NotificationUnread: &unread})
}

func (s *InboxService) List(ctx context.Context, userID, cursor string, limit int) (Page, error) {
	if limit <= 0 {
		limit = defaultLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	var after *domain.Cursor
	if cursor != "" {
		c, err := domain.DecodeCursor(cursor)
		if err != nil {
			return Page{}, err
		}
		after = &c
	}
	items, err := s.repo.List(ctx, userID, after, limit+1)
	if err != nil {
		return Page{}, err
	}
	page := Page{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		last := page.Items[limit-1]
		page.NextCursor = domain.Cursor{At: last.UpdatedAt, ID: last.ID}.Encode()
	}
	return page, nil
}

func (s *InboxService) UnreadCount(ctx context.Context, userID string) (int, error) {
	return s.repo.UnreadCount(ctx, userID)
}

// MarkRead marks the given notifications read (all when ids is empty) and
// returns how many rows changed.
func (s *InboxService) MarkRead(ctx context.Context, userID string, ids []string) (int, error) {
	return s.repo.MarkRead(ctx, userID, ids)
}
