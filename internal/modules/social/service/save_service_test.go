package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

type fakeSaveStore struct {
	inserted  bool
	err       error
	views     []domain.PostView
	listLimit int
	after     *domain.Cursor
}

func (f *fakeSaveStore) Save(context.Context, string, string, time.Time) (bool, error) {
	return f.inserted, f.err
}
func (f *fakeSaveStore) Unsave(context.Context, string, string) error { return f.err }
func (f *fakeSaveStore) ListSaved(_ context.Context, _ string, after *domain.Cursor, limit int) ([]domain.PostView, error) {
	f.listLimit, f.after = limit, after
	return f.views, f.err
}

type fakeSavedPager struct {
	limit int
	views int
}

func (f *fakeSavedPager) SavedPage(views []domain.PostView, limit int) FeedPage {
	f.limit, f.views = limit, len(views)
	return FeedPage{NextCursor: "next"}
}

type captureSink struct{ events []domain.Event }

func (c *captureSink) Emit(_ context.Context, e domain.Event) { c.events = append(c.events, e) }

func TestSaveEmitsEventOnlyWhenInserted(t *testing.T) {
	sink := &captureSink{}
	store := &fakeSaveStore{inserted: true}
	svc := NewSaveService(store, &fakeSavedPager{}, sink, nil)
	if err := svc.Save(context.Background(), rMe, rOther); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 1 || sink.events[0].Type != domain.EventSave || sink.events[0].PostID != rOther ||
		sink.events[0].UserID == nil || *sink.events[0].UserID != rMe {
		t.Fatalf("events = %+v", sink.events)
	}
	store.inserted = false
	if err := svc.Save(context.Background(), rMe, rOther); err != nil || len(sink.events) != 1 {
		t.Fatalf("repeat save err=%v events=%d", err, len(sink.events))
	}
}

func TestSaveErrorEmitsNothing(t *testing.T) {
	sink := &captureSink{}
	svc := NewSaveService(&fakeSaveStore{err: domain.ErrPostNotFound}, &fakeSavedPager{}, sink, nil)
	if err := svc.Save(context.Background(), rMe, rOther); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("err = %v", err)
	}
	if err := svc.Unsave(context.Background(), rMe, rOther); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("unsave err = %v", err)
	}
	if len(sink.events) != 0 {
		t.Fatalf("events = %+v", sink.events)
	}
}

func TestListSavedClampsAndRejectsBadCursor(t *testing.T) {
	store, pager := &fakeSaveStore{}, &fakeSavedPager{}
	svc := NewSaveService(store, pager, nil, nil)
	page, err := svc.ListSaved(context.Background(), rMe, "", 0)
	if err != nil || page.NextCursor != "next" {
		t.Fatalf("page = %+v %v", page, err)
	}
	if store.listLimit != pager.limit+1 || pager.limit != clampFeedLimit(0) {
		t.Fatalf("limit store=%d pager=%d", store.listLimit, pager.limit)
	}
	if _, err := svc.ListSaved(context.Background(), rMe, "%%%", 10); !errors.Is(err, domain.ErrCursorInvalid) {
		t.Fatalf("bad cursor = %v", err)
	}
}
