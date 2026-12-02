package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

const (
	rMe    = "11111111-1111-4111-8111-111111111111"
	rOther = "22222222-2222-4222-8222-222222222222"
)

type fakeRelationStore struct {
	calls     []string
	err       error
	count     int
	listLimit int
	users     []domain.UserSummary
}

func (f *fakeRelationStore) rec(op string) error { f.calls = append(f.calls, op); return f.err }

func (f *fakeRelationStore) Follow(context.Context, string, string, time.Time) (int, error) {
	return f.count, f.rec("follow")
}
func (f *fakeRelationStore) Unfollow(context.Context, string, string) (int, error) {
	return f.count, f.rec("unfollow")
}
func (f *fakeRelationStore) Block(context.Context, string, string, time.Time) error {
	return f.rec("block")
}
func (f *fakeRelationStore) Unblock(context.Context, string, string) error { return f.rec("unblock") }
func (f *fakeRelationStore) Mute(context.Context, string, string, time.Time) error {
	return f.rec("mute")
}
func (f *fakeRelationStore) Unmute(context.Context, string, string) error { return f.rec("unmute") }
func (f *fakeRelationStore) ListBlocks(_ context.Context, _ string, _ *domain.Cursor, limit int) ([]domain.UserSummary, error) {
	f.listLimit = limit
	return f.users, f.err
}
func (f *fakeRelationStore) ListMutes(_ context.Context, _ string, _ *domain.Cursor, limit int) ([]domain.UserSummary, error) {
	f.listLimit = limit
	return f.users, f.err
}
func (f *fakeRelationStore) ListFollowers(_ context.Context, _, _ string, _ *domain.Cursor, limit int) ([]domain.UserSummary, error) {
	f.listLimit = limit
	return f.users, f.err
}
func (f *fakeRelationStore) ListFollowing(_ context.Context, _, _ string, _ *domain.Cursor, limit int) ([]domain.UserSummary, error) {
	f.listLimit = limit
	return f.users, f.err
}

func TestRelationSelfTargetsRejectedBeforeStore(t *testing.T) {
	store := &fakeRelationStore{}
	svc := NewRelationService(store, nil, nil)
	ctx := context.Background()
	if _, err := svc.Follow(ctx, rMe, rMe); !errors.Is(err, domain.ErrCannotFollowSelf) {
		t.Fatalf("follow self = %v", err)
	}
	if err := svc.Block(ctx, rMe, rMe); !errors.Is(err, domain.ErrCannotTargetSelf) {
		t.Fatalf("block self = %v", err)
	}
	if err := svc.Mute(ctx, rMe, rMe); !errors.Is(err, domain.ErrCannotTargetSelf) {
		t.Fatalf("mute self = %v", err)
	}
	if len(store.calls) != 0 {
		t.Fatalf("store reached: %v", store.calls)
	}
}

func TestFollowAndMuteEmitServerEventsOnlyOnSuccess(t *testing.T) {
	store, sink := &fakeRelationStore{count: 5}, &recordingSink{}
	svc := NewRelationService(store, sink, func() time.Time { return time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC) })
	ctx := context.Background()

	res, err := svc.Follow(ctx, rMe, rOther)
	if err != nil || !res.Following || res.FollowerCount != 5 {
		t.Fatalf("follow = %+v %v", res, err)
	}
	if err := svc.Mute(ctx, rMe, rOther); err != nil {
		t.Fatal(err)
	}
	if err := svc.Block(ctx, rMe, rOther); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 2 {
		t.Fatalf("events = %+v, want follow + hide only", sink.events)
	}
	if e := sink.events[0]; e.Type != domain.EventFollow || e.PostID != "" || e.UserID == nil || *e.UserID != rMe {
		t.Fatalf("follow event = %+v", e)
	}
	if e := sink.events[1]; e.Type != domain.EventHide || e.PostID != "" {
		t.Fatalf("mute event = %+v", e)
	}

	sink.events = nil
	store.err = domain.ErrSocialUserNotFound
	if _, err := svc.Follow(ctx, rMe, rOther); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("follow err = %v", err)
	}
	if err := svc.Mute(ctx, rMe, rOther); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("mute err = %v", err)
	}
	if len(sink.events) != 0 {
		t.Fatalf("events on failure: %+v", sink.events)
	}
}

func TestUnfollowReturnsCountWithoutEvent(t *testing.T) {
	store, sink := &fakeRelationStore{count: 2}, &recordingSink{}
	svc := NewRelationService(store, sink, nil)
	res, err := svc.Unfollow(context.Background(), rMe, rOther)
	if err != nil || res.Following || res.FollowerCount != 2 || len(sink.events) != 0 {
		t.Fatalf("unfollow = %+v %v events=%v", res, err, sink.events)
	}
}

func TestRelationListPagingFetchesOneExtraAndEncodesCursor(t *testing.T) {
	at := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	users := make([]domain.UserSummary, 0, 21)
	for i := 0; i < 21; i++ {
		users = append(users, domain.UserSummary{ID: rOther, Name: "x", At: at.Add(-time.Duration(i) * time.Minute)})
	}
	store := &fakeRelationStore{users: users}
	svc := NewRelationService(store, nil, nil)
	page, err := svc.ListFollowers(context.Background(), rMe, rOther, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if store.listLimit != 21 || len(page.Items) != 20 || page.NextCursor == "" {
		t.Fatalf("limit=%d items=%d next=%q", store.listLimit, len(page.Items), page.NextCursor)
	}
	c, err := domain.DecodeCursor(page.NextCursor)
	if err != nil || c.ID != rOther || !c.At.Equal(users[19].At) {
		t.Fatalf("cursor = %+v %v", c, err)
	}
	if _, err := svc.ListBlocks(context.Background(), rMe, "garbage", 10); !errors.Is(err, domain.ErrCursorInvalid) {
		t.Fatalf("bad cursor = %v", err)
	}
}

func TestUnfollowPropagatesUserNotFound(t *testing.T) {
	store := &fakeRelationStore{err: domain.ErrSocialUserNotFound, count: 5}
	svc := NewRelationService(store, &recordingSink{}, nil)
	res, err := svc.Unfollow(context.Background(), rMe, rOther)
	if !errors.Is(err, domain.ErrSocialUserNotFound) || res.FollowerCount != 0 {
		t.Fatalf("unfollow = %+v %v", res, err)
	}
}
