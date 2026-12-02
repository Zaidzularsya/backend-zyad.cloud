//go:build integration

package repository

import (
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

func (f *postFixture) setRegion(user, code string) {
	f.t.Helper()
	if _, err := f.db.Exec(f.ctx, `
		INSERT INTO user_profiles (user_id, region_code, region_source) VALUES ($1::uuid, $2, 'manual')
		ON CONFLICT (user_id) DO UPDATE SET region_code = EXCLUDED.region_code`, user, code); err != nil {
		f.t.Fatalf("set region: %v", err)
	}
}

func (f *postFixture) tagRegion(postID, code string) {
	f.t.Helper()
	if _, err := f.db.Exec(f.ctx, `INSERT INTO social_post_regions (post_id, region_code) VALUES ($1::uuid, $2)`, postID, code); err != nil {
		f.t.Fatalf("tag region: %v", err)
	}
}

func (f *postFixture) twoRegions() (string, string) {
	f.t.Helper()
	rows, err := f.db.Query(f.ctx, `SELECT code FROM regions ORDER BY code LIMIT 2`)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var codes []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			f.t.Fatal(err)
		}
		codes = append(codes, c)
	}
	if len(codes) < 2 {
		f.t.Skip("need two regions in the test DB")
	}
	return codes[0], codes[1]
}

func (f *postFixture) scopeIDs(viewer string, scope domain.FeedScope, after *domain.Cursor, limit int) ([]domain.PostView, error) {
	f.t.Helper()
	return f.repo.ListFeed(f.ctx, viewer, scope, after, limit)
}

func TestFollowingFeedKeysetStable(t *testing.T) {
	f := newPostFixture(t)
	a, b, c := f.user("active"), f.user("active"), f.user("active")
	rel := NewRelationRepository(f.db)
	if _, err := rel.Follow(f.ctx, a, b, time.Now()); err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Add(72 * time.Hour).Truncate(time.Second)
	// 15 posts by B + 3 by A, each followed one second later by a post of C.
	for i := 0; i < 18; i++ {
		author := b
		if i%6 == 5 {
			author = a
		}
		at := base.Add(time.Duration(i) * time.Minute)
		f.seed(author, at)
		f.seed(c, at.Add(time.Second))
	}

	seen := map[string]bool{}
	var cur *domain.Cursor
	for page, size := range []int{5, 5, 5, 3} {
		items, err := f.scopeIDs(a, domain.ScopeFollowing, cur, size)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != size {
			t.Fatalf("page %d size = %d; want %d", page, len(items), size)
		}
		for _, it := range items {
			if seen[it.ID] {
				t.Fatalf("duplicate %s on page %d", it.ID, page)
			}
			seen[it.ID] = true
			switch {
			case page <= 1 && it.Author.ID != a && it.Author.ID != b:
				t.Fatalf("page %d: post by unfollowed user %s", page, it.Author.ID)
			case cur != nil && !(it.PublishedAt.Before(cur.At) || (it.PublishedAt.Equal(cur.At) && it.ID < cur.ID)):
				t.Fatalf("page %d: post %s is not older than the cursor", page, it.ID)
			}
		}
		last := items[len(items)-1]
		cur = &domain.Cursor{At: *last.PublishedAt, ID: last.ID}
		if page == 1 {
			// Following C mid-pagination: only C posts older than the cursor may appear later.
			if _, err := rel.Follow(f.ctx, a, c, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestMuteOnlyFiltersFeeds(t *testing.T) {
	f := newPostFixture(t)
	a, b := f.user("active"), f.user("active")
	rc, _ := f.twoRegions()
	f.setRegion(a, rc)
	rel := NewRelationRepository(f.db)
	if _, err := rel.Follow(f.ctx, a, b, time.Now()); err != nil {
		t.Fatal(err)
	}
	pid := f.seed(b, time.Now().UTC().Add(96*time.Hour))
	f.tagRegion(pid, rc)

	has := func(scope domain.FeedScope) bool {
		items, err := f.scopeIDs(a, scope, nil, 50)
		if err != nil {
			t.Fatalf("%s: %v", scope, err)
		}
		for _, it := range items {
			if it.ID == pid {
				return true
			}
		}
		return false
	}
	for _, s := range []domain.FeedScope{domain.ScopeGlobal, domain.ScopeFollowing, domain.ScopeRegion} {
		if !has(s) {
			t.Fatalf("before mute: %s feed misses B's post", s)
		}
	}
	if err := rel.Mute(f.ctx, a, b, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, s := range []domain.FeedScope{domain.ScopeGlobal, domain.ScopeFollowing, domain.ScopeRegion} {
		if has(s) {
			t.Fatalf("after mute: %s feed still shows B's post", s)
		}
	}
	if _, err := f.repo.Get(f.ctx, pid, a); err != nil {
		t.Fatalf("Get after mute: %v", err)
	}
	items, err := f.repo.ListByAuthor(f.ctx, b, nil, 50)
	if err != nil || len(items) == 0 {
		t.Fatalf("ListByAuthor after mute = %d, %v", len(items), err)
	}
}

func TestRegionFeed(t *testing.T) {
	f := newPostFixture(t)
	r1, r2 := f.twoRegions()
	a, b, c, d := f.user("active"), f.user("active"), f.user("active"), f.user("active")
	f.setRegion(a, r1)
	f.setRegion(b, r1)
	f.setRegion(c, r2)
	at := time.Now().UTC().Add(120 * time.Hour)
	pa, pb, pc := f.seed(a, at), f.seed(b, at.Add(time.Minute)), f.seed(c, at.Add(2*time.Minute))
	f.tagRegion(pa, r1)
	f.tagRegion(pb, r1)
	f.tagRegion(pc, r2)
	untagged := f.seed(b, at.Add(3*time.Minute)) // no snapshot row -> not in any region feed

	items, err := f.scopeIDs(a, domain.ScopeRegion, nil, 500)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, it := range items {
		got[it.ID] = true
	}
	if !got[pa] || !got[pb] || got[pc] || got[untagged] {
		t.Fatalf("region feed: A=%v B=%v C=%v untagged=%v; want true true false false", got[pa], got[pb], got[pc], got[untagged])
	}
	if _, err := f.scopeIDs(d, domain.ScopeRegion, nil, 20); !errors.Is(err, domain.ErrRegionNotSet) {
		t.Fatalf("no region err = %v; want ErrRegionNotSet", err)
	}
}
