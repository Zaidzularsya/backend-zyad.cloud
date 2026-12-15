//go:build integration

package repository

import (
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/database/testutil"
)

func (f *postFixture) setUsername(user, username string) {
	f.t.Helper()
	if _, err := f.db.Exec(f.ctx, `UPDATE users SET username = $2 WHERE id = $1::uuid`, user, username); err != nil {
		f.t.Fatalf("set username: %v", err)
	}
}

func (f *postFixture) setBio(user, bio string) {
	f.t.Helper()
	if _, err := f.db.Exec(f.ctx, `
		INSERT INTO user_profiles (user_id, bio) VALUES ($1::uuid, $2)
		ON CONFLICT (user_id) DO UPDATE SET bio = EXCLUDED.bio`, user, bio); err != nil {
		f.t.Fatalf("set bio: %v", err)
	}
}

func TestProfileLookupRules(t *testing.T) {
	f := newPostFixture(t)
	r := NewProfileRepository(f.db)
	viewer, target, suspended, blocker, blocked := f.user("active"), f.user("active"), f.user("suspended"), f.user("active"), f.user("active")
	name := "pf" + testutil.UniqueCode("u")
	f.setUsername(target, name)

	// Case-insensitive username lookup.
	for _, q := range []string{name, "PF" + name[2:], "Pf" + name[2:]} {
		id, err := r.ResolveUsername(f.ctx, q)
		if err != nil || id != target {
			t.Fatalf("ResolveUsername(%q) = %q %v", q, id, err)
		}
	}
	if _, err := r.ResolveUsername(f.ctx, name+"-none"); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("unknown username = %v", err)
	}

	if _, err := r.GetProfile(f.ctx, target, viewer); err != nil {
		t.Fatalf("visible profile: %v", err)
	}
	if _, err := r.GetProfile(f.ctx, suspended, viewer); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("suspended = %v", err)
	}
	if _, err := r.GetProfile(f.ctx, "99999999-9999-4999-8999-999999999999", viewer); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("unknown id = %v", err)
	}
	// Target blocks viewer, and viewer blocks target: both 404.
	f.block(blocker, viewer)
	if _, err := r.GetProfile(f.ctx, blocker, viewer); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("target blocked viewer = %v", err)
	}
	f.block(viewer, blocked)
	if _, err := r.GetProfile(f.ctx, blocked, viewer); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("viewer blocked target = %v", err)
	}
}

func TestProfileCountsAndFlags(t *testing.T) {
	f := newPostFixture(t)
	r := NewProfileRepository(f.db)
	rel := NewRelationRepository(f.db)
	me, target, third, ghost := f.user("active"), f.user("active"), f.user("active"), f.user("active")
	f.setBio(target, "halo")
	now := time.Now().UTC()

	for _, u := range []string{me, third, ghost} {
		if _, err := rel.Follow(f.ctx, u, target, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := rel.Follow(f.ctx, target, me, now); err != nil {
		t.Fatal(err)
	}
	// A suspended follower is not counted.
	if _, err := f.db.Exec(f.ctx, `UPDATE users SET status = 'suspended' WHERE id = $1::uuid`, ghost); err != nil {
		t.Fatal(err)
	}
	f.seed(target, now)
	f.seed(target, now.Add(-time.Minute))
	if _, err := f.db.Exec(f.ctx, `INSERT INTO social_posts (author_user_id, body, status) VALUES ($1::uuid, 'p', 'processing')`, target); err != nil {
		t.Fatal(err)
	}
	deleted := f.seed(target, now.Add(-time.Hour))
	if _, err := f.db.Exec(f.ctx, `UPDATE social_posts SET deleted_at = now() WHERE id = $1::uuid`, deleted); err != nil {
		t.Fatal(err)
	}

	p, err := r.GetProfile(f.ctx, target, me)
	if err != nil {
		t.Fatal(err)
	}
	if p.FollowerCount != 2 || p.FollowingCount != 1 || p.PostCount != 2 {
		t.Fatalf("counts = %d/%d/%d, want 2 followers (ghost inactive), 1 following, 2 posts", p.FollowerCount, p.FollowingCount, p.PostCount)
	}
	if !p.FollowedByMe || !p.FollowsMe || p.IsMe || p.MutedByMe {
		t.Fatalf("flags = %+v", p)
	}
	if p.Bio == nil || *p.Bio != "halo" || p.RegionCode != nil {
		t.Fatalf("bio/region = %v %v", p.Bio, p.RegionCode)
	}

	// Unfollow updates the count; Follow's response uses the same definition.
	if n, err := rel.Unfollow(f.ctx, me, target); err != nil || n != 1 {
		t.Fatalf("unfollow count = %d %v, want 1 (third only, ghost inactive)", n, err)
	}
	p, _ = r.GetProfile(f.ctx, target, me)
	if p.FollowerCount != 1 || p.FollowedByMe {
		t.Fatalf("after unfollow = %+v", p)
	}
	if err := rel.Mute(f.ctx, me, target, now); err != nil {
		t.Fatal(err)
	}
	if p, _ = r.GetProfile(f.ctx, target, me); !p.MutedByMe {
		t.Fatal("muted_by_me false")
	}

	self, err := r.GetProfile(f.ctx, me, me)
	if err != nil || !self.IsMe || self.FollowedByMe || self.FollowsMe {
		t.Fatalf("self = %+v %v", self, err)
	}
}

func TestProfileRegionCode(t *testing.T) {
	f := newPostFixture(t)
	r := NewProfileRepository(f.db)
	viewer, target := f.user("active"), f.user("active")
	code, _ := f.twoRegions()
	f.setRegion(target, code)
	p, err := r.GetProfile(f.ctx, target, viewer)
	if err != nil || p.RegionCode == nil || *p.RegionCode != code {
		t.Fatalf("region = %v %v", p.RegionCode, err)
	}
}

func TestListUserPostsVisibilityBlockAndNoMute(t *testing.T) {
	f := newPostFixture(t)
	r := NewProfileRepository(f.db)
	rel := NewRelationRepository(f.db)
	viewer, author, blocker := f.user("active"), f.user("active"), f.user("active")
	now := time.Now().UTC()
	p1 := f.seed(author, now)
	p2 := f.seed(author, now.Add(-time.Minute))
	p3 := f.seed(author, now.Add(-2*time.Minute))
	if _, err := f.db.Exec(f.ctx, `INSERT INTO social_posts (author_user_id, body, status) VALUES ($1::uuid, 'x', 'failed')`, author); err != nil {
		t.Fatal(err)
	}
	gone := f.seed(author, now.Add(-time.Hour))
	if _, err := f.db.Exec(f.ctx, `UPDATE social_posts SET deleted_at = now() WHERE id = $1::uuid`, gone); err != nil {
		t.Fatal(err)
	}

	// Muting the author must NOT hide the profile list.
	if err := rel.Mute(f.ctx, viewer, author, now); err != nil {
		t.Fatal(err)
	}
	ids := func(views []domain.PostView) []string {
		out := []string{}
		for _, v := range views {
			out = append(out, v.ID)
		}
		return out
	}
	views, err := r.ListUserPosts(f.ctx, author, viewer, nil, 2)
	if err != nil || len(views) != 2 || views[0].ID != p1 || views[1].ID != p2 {
		t.Fatalf("page 1 = %v %v", ids(views), err)
	}
	last := views[1]
	views, err = r.ListUserPosts(f.ctx, author, viewer, &domain.Cursor{At: *last.PublishedAt, ID: last.ID}, 5)
	if err != nil || len(views) != 1 || views[0].ID != p3 {
		t.Fatalf("page 2 = %v %v", ids(views), err)
	}

	// Block either way -> 404.
	f.block(viewer, author)
	if _, err := r.ListUserPosts(f.ctx, author, viewer, nil, 5); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("viewer blocked = %v", err)
	}
	f.block(blocker, viewer)
	if _, err := r.ListUserPosts(f.ctx, blocker, viewer, nil, 5); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("author blocked viewer = %v", err)
	}
	if _, err := r.ListUserPosts(f.ctx, "99999999-9999-4999-8999-999999999999", viewer, nil, 5); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("unknown = %v", err)
	}
}
