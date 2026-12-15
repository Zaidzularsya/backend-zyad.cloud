//go:build integration

package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

func (f *postFixture) countRows(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRow(f.ctx, query, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *postFixture) following(a, b string) bool {
	return f.countRows(`SELECT count(*) FROM social_follows WHERE follower_user_id = $1::uuid AND followee_user_id = $2::uuid`, a, b) == 1
}

func TestFollowIsIdempotentAndCounts(t *testing.T) {
	f := newPostFixture(t)
	a, b, c := f.user("active"), f.user("active"), f.user("active")
	r := NewRelationRepository(f.db)
	now := time.Now().UTC()
	for i := 0; i < 2; i++ {
		n, err := r.Follow(f.ctx, a, b, now)
		if err != nil || n != 1 {
			t.Fatalf("follow #%d = %d %v, want count 1", i, n, err)
		}
	}
	if n, err := r.Follow(f.ctx, c, b, now); err != nil || n != 2 {
		t.Fatalf("second follower = %d %v", n, err)
	}
	for i := 0; i < 2; i++ {
		if n, err := r.Unfollow(f.ctx, a, b); err != nil || n != 1 {
			t.Fatalf("unfollow #%d = %d %v", i, n, err)
		}
	}
}

func TestFollowRejectsInactiveUnknownAndBlockedTargets(t *testing.T) {
	f := newPostFixture(t)
	a, suspended, blocker := f.user("active"), f.user("suspended"), f.user("active")
	r := NewRelationRepository(f.db)
	now := time.Now().UTC()
	if _, err := r.Follow(f.ctx, a, suspended, now); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("suspended = %v", err)
	}
	if _, err := r.Follow(f.ctx, a, "99999999-9999-4999-8999-999999999999", now); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("unknown = %v", err)
	}
	// Target blocked me: still the same 404, no hint.
	if err := r.Block(f.ctx, blocker, a, now); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Follow(f.ctx, a, blocker, now); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("blocked by target = %v", err)
	}
	// I blocked target.
	if _, err := r.Follow(f.ctx, blocker, a, now); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("blocked by me = %v", err)
	}
}

func TestBlockRemovesFollowsBothWays(t *testing.T) {
	f := newPostFixture(t)
	a, b := f.user("active"), f.user("active")
	r := NewRelationRepository(f.db)
	now := time.Now().UTC()
	if _, err := r.Follow(f.ctx, a, b, now); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Follow(f.ctx, b, a, now); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // idempotent
		if err := r.Block(f.ctx, a, b, now); err != nil {
			t.Fatal(err)
		}
	}
	if f.following(a, b) || f.following(b, a) {
		t.Fatal("follows must be gone both ways after block")
	}
	if _, err := r.Follow(f.ctx, b, a, now); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("follow after block = %v", err)
	}
	if err := r.Unblock(f.ctx, a, b); err != nil {
		t.Fatal(err)
	}
	if err := r.Unblock(f.ctx, a, b); err != nil {
		t.Fatalf("unblock twice = %v", err)
	}
	if f.following(a, b) || f.following(b, a) {
		t.Fatal("unblock must not restore follows")
	}
	if _, err := r.Follow(f.ctx, b, a, now); err != nil {
		t.Fatalf("follow after unblock = %v", err)
	}
}

func TestBlockAndMuteUnknownTarget(t *testing.T) {
	f := newPostFixture(t)
	a := f.user("active")
	r := NewRelationRepository(f.db)
	ghost := "99999999-9999-4999-8999-999999999999"
	if err := r.Block(f.ctx, a, ghost, time.Now()); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("block ghost = %v", err)
	}
	if err := r.Mute(f.ctx, a, ghost, time.Now()); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("mute ghost = %v", err)
	}
}

func TestMuteUnmuteIdempotentAndListed(t *testing.T) {
	f := newPostFixture(t)
	a, b, c := f.user("active"), f.user("active"), f.user("active")
	r := NewRelationRepository(f.db)
	base := time.Now().UTC().Truncate(time.Microsecond)
	for i := 0; i < 2; i++ {
		if err := r.Mute(f.ctx, a, b, base); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Mute(f.ctx, a, c, base.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	items, err := r.ListMutes(f.ctx, a, nil, 10)
	if err != nil || len(items) != 2 || items[0].ID != c || items[1].ID != b {
		t.Fatalf("mutes = %+v %v", items, err)
	}
	page2, err := r.ListMutes(f.ctx, a, &domain.Cursor{At: items[0].At, ID: items[0].ID}, 10)
	if err != nil || len(page2) != 1 || page2[0].ID != b {
		t.Fatalf("mutes after cursor = %+v %v", page2, err)
	}
	for i := 0; i < 2; i++ {
		if err := r.Unmute(f.ctx, a, b); err != nil {
			t.Fatal(err)
		}
	}
	if items, _ = r.ListMutes(f.ctx, a, nil, 10); len(items) != 1 {
		t.Fatalf("mutes after unmute = %+v", items)
	}
}

func TestListBlocksIncludesUsersRegardlessOfStatus(t *testing.T) {
	f := newPostFixture(t)
	a, b := f.user("active"), f.user("suspended")
	r := NewRelationRepository(f.db)
	if err := r.Block(f.ctx, a, b, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	items, err := r.ListBlocks(f.ctx, a, nil, 10)
	if err != nil || len(items) != 1 || items[0].ID != b || items[0].FollowedByMe {
		t.Fatalf("blocks = %+v %v", items, err)
	}
}

func TestFollowersFilterBlockedAndMarkFollowedByMe(t *testing.T) {
	f := newPostFixture(t)
	target, viewer, friend, blockedByViewer, blocksViewer, inactive := f.user("active"), f.user("active"), f.user("active"),
		f.user("active"), f.user("active"), f.user("active")
	r := NewRelationRepository(f.db)
	now := time.Now().UTC()
	for _, fol := range []string{viewer, friend, blockedByViewer, blocksViewer, inactive} {
		if _, err := r.Follow(f.ctx, fol, target, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Follow(f.ctx, viewer, friend, now); err != nil {
		t.Fatal(err)
	}
	// Blocks come after the follows (Block would delete a follow with the target pair only).
	if err := r.Block(f.ctx, viewer, blockedByViewer, now); err != nil {
		t.Fatal(err)
	}
	if err := r.Block(f.ctx, blocksViewer, viewer, now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(f.ctx, `UPDATE users SET status = 'suspended' WHERE id = $1::uuid`, inactive); err != nil {
		t.Fatal(err)
	}

	items, err := r.ListFollowers(f.ctx, target, viewer, nil, 50)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]domain.UserSummary{}
	for _, it := range items {
		got[it.ID] = it
	}
	if len(got) != 2 || got[viewer].ID == "" || got[friend].ID == "" {
		t.Fatalf("followers = %+v, want only viewer and friend", items)
	}
	if got[viewer].FollowedByMe || !got[friend].FollowedByMe {
		t.Fatalf("followed_by_me = viewer:%v friend:%v", got[viewer].FollowedByMe, got[friend].FollowedByMe)
	}

	// Viewer follows target and friend (the block removed the follow of blockedByViewer).
	items, err = r.ListFollowing(f.ctx, viewer, viewer, nil, 50)
	if err != nil || len(items) != 2 || !items[0].FollowedByMe || !items[1].FollowedByMe {
		t.Fatalf("following = %+v %v", items, err)
	}
}

func TestRelationListsRejectInvisibleTarget(t *testing.T) {
	f := newPostFixture(t)
	viewer, target, suspended := f.user("active"), f.user("active"), f.user("suspended")
	r := NewRelationRepository(f.db)
	if err := r.Block(f.ctx, target, viewer, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ListFollowers(f.ctx, target, viewer, nil, 10); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("followers of blocking user = %v", err)
	}
	if _, err := r.ListFollowing(f.ctx, suspended, viewer, nil, 10); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("following of suspended = %v", err)
	}
}

func TestEventInsertStoresServerEventWithoutPostButDropsUnknownPost(t *testing.T) {
	f := newPostFixture(t)
	u := f.user("active")
	t.Cleanup(func() {
		_, _ = f.db.Exec(context.Background(), `DELETE FROM social_events WHERE user_id = $1::uuid`, u)
	})
	now := time.Now().UTC()
	err := NewEventRepository(f.db).Insert(f.ctx, []domain.Event{
		{UserID: &u, PostID: "", Type: domain.EventFollow, CreatedAt: now},
		{UserID: &u, PostID: "", Type: domain.EventHide, CreatedAt: now},
		{UserID: &u, PostID: "99999999-9999-4999-8999-999999999999", Type: "impression", Surface: "global", CreatedAt: now},
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := countEvents(t, f, u); n != 2 {
		t.Fatalf("rows = %d, want 2 (nil-post stored, unknown post dropped)", n)
	}
	if n := f.countRows(`SELECT count(*) FROM social_events WHERE user_id = $1::uuid AND post_id IS NULL`, u); n != 2 {
		t.Fatalf("nil-post rows = %d", n)
	}
}

func TestUnfollowHidesBlockedInactiveAndUnknownTargets(t *testing.T) {
	f := newPostFixture(t)
	a, b, c, suspended := f.user("active"), f.user("active"), f.user("active"), f.user("suspended")
	r := NewRelationRepository(f.db)
	now := time.Now().UTC()
	if err := r.Block(f.ctx, a, b, now); err != nil { // a blocked b
		t.Fatal(err)
	}
	if err := r.Block(f.ctx, c, a, now); err != nil { // c blocked a
		t.Fatal(err)
	}
	cases := map[string][2]string{
		"blocked by me":     {a, b},
		"blocked me":        {b, a},
		"blocked by target": {a, c},
		"target blocked":    {c, a},
		"suspended":         {a, suspended},
		"unknown":           {a, "99999999-9999-4999-8999-999999999999"},
	}
	for name, p := range cases {
		if n, err := r.Unfollow(f.ctx, p[0], p[1]); !errors.Is(err, domain.ErrSocialUserNotFound) {
			t.Errorf("%s: Unfollow = %d, %v; want ErrSocialUserNotFound", name, n, err)
		}
	}
}
