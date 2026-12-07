package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/core/realtime/userbus"
	"zyad.cloud/internal/modules/inbox/domain"
)

type fakeRepo struct {
	inserted  []domain.Entry
	insertOK  bool
	insertErr error
	unread    int
	items     []domain.Notification
	gotLimit  int
}

func (f *fakeRepo) Insert(_ context.Context, e domain.Entry) (bool, error) {
	if f.insertErr != nil {
		return false, f.insertErr
	}
	f.inserted = append(f.inserted, e)
	return f.insertOK, nil
}
func (f *fakeRepo) List(_ context.Context, _ string, _ *domain.Cursor, limit int) ([]domain.Notification, error) {
	f.gotLimit = limit
	return f.items, nil
}
func (f *fakeRepo) UnreadCount(context.Context, string) (int, error)        { return f.unread, nil }
func (f *fakeRepo) MarkRead(context.Context, string, []string) (int, error) { return 0, nil }

type fakePub struct {
	user   string
	events []userbus.Event
}

func (p *fakePub) PublishUser(_ context.Context, userID string, ev userbus.Event) {
	p.user = userID
	p.events = append(p.events, ev)
}

func newSvc(r *fakeRepo, p *fakePub) *InboxService {
	return NewInboxService(r, p, time.Now)
}

func TestNotify_SkipsSelf(t *testing.T) {
	r, p := &fakeRepo{insertOK: true}, &fakePub{}
	newSvc(r, p).Notify(context.Background(), domain.Entry{UserID: "u1", ActorUserID: "u1", Type: domain.TypeLike})
	if len(r.inserted) != 0 || len(p.events) != 0 {
		t.Fatalf("self notification stored/published: %v %v", r.inserted, p.events)
	}
}

func TestNotify_PublishesUnreadCount(t *testing.T) {
	r, p := &fakeRepo{insertOK: true, unread: 7}, &fakePub{}
	newSvc(r, p).Notify(context.Background(), domain.Entry{UserID: "u1", ActorUserID: "u2", Type: domain.TypeLike})
	if p.user != "u1" || len(p.events) != 1 {
		t.Fatalf("published to %q: %v", p.user, p.events)
	}
	ev := p.events[0]
	if ev.Type != "notification.new" || ev.NotificationUnread == nil || *ev.NotificationUnread != 7 {
		t.Fatalf("event = %+v", ev)
	}
}

func TestNotify_DedupeIgnoredNotPublished(t *testing.T) {
	r, p := &fakeRepo{insertOK: false}, &fakePub{}
	newSvc(r, p).Notify(context.Background(), domain.Entry{UserID: "u1", Type: domain.TypeInvoiceDue, DedupeKey: "k"})
	if len(p.events) != 0 {
		t.Fatalf("published for ignored dedupe: %v", p.events)
	}
}

func TestNotify_RepoErrorIsLoggedNotPanicked(t *testing.T) {
	r, p := &fakeRepo{insertErr: errors.New("boom")}, &fakePub{}
	newSvc(r, p).Notify(context.Background(), domain.Entry{UserID: "u1", ActorUserID: "u2", Type: domain.TypeLike})
	if len(p.events) != 0 {
		t.Fatalf("published after repo error: %v", p.events)
	}
}

func TestList_PagesWithCursor(t *testing.T) {
	at := time.Now().UTC()
	items := []domain.Notification{
		{ID: "11111111-1111-1111-1111-111111111111", UpdatedAt: at},
		{ID: "22222222-2222-2222-2222-222222222222", UpdatedAt: at},
		{ID: "33333333-3333-3333-3333-333333333333", UpdatedAt: at},
	}
	r := &fakeRepo{items: items}
	page, err := newSvc(r, &fakePub{}).List(context.Background(), "u1", "", 2)
	if err != nil || len(page.Items) != 2 || page.NextCursor == "" || r.gotLimit != 3 {
		t.Fatalf("page=%+v err=%v limit=%d", page, err, r.gotLimit)
	}
	if _, err := newSvc(r, &fakePub{}).List(context.Background(), "u1", "!!", 2); !errors.Is(err, domain.ErrCursorInvalid) {
		t.Fatalf("bad cursor err = %v", err)
	}
	_, _ = newSvc(r, &fakePub{}).List(context.Background(), "u1", "", 500)
	if r.gotLimit != maxLimit+1 {
		t.Fatalf("limit not capped: %d", r.gotLimit)
	}
}
