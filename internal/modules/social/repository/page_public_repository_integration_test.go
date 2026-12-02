//go:build integration

package repository

import (
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

func (f *postFixture) addDomain(orgID, typ, host, status string) {
	f.t.Helper()
	if _, err := f.db.Exec(f.ctx, `
		INSERT INTO organization_domains (organization_id, type, canonical_host, status, verified_at)
		VALUES ($1::uuid, $2, $3, $4, now())`, orgID, typ, host, status); err != nil {
		f.t.Fatal(err)
	}
}

func (f *postFixture) followingHas(viewer, postID string) bool {
	f.t.Helper()
	items, err := f.repo.ListFeed(f.ctx, viewer, domain.ScopeFollowing, nil, 50)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, it := range items {
		if it.ID == postID {
			return true
		}
	}
	return false
}

func TestFollowPageIdempotentAndInactive(t *testing.T) {
	f := newPostFixture(t)
	org := f.pageOrg()
	repo := NewPagePublicRepository(f.db)
	a, b := f.user("active"), f.user("active")
	for i := 0; i < 2; i++ {
		n, err := repo.FollowPage(f.ctx, a, org.id, time.Now().UTC())
		if err != nil || n != 1 {
			t.Fatalf("follow #%d = %d, %v; want 1, nil", i, n, err)
		}
	}
	if n, err := repo.FollowPage(f.ctx, b, org.id, time.Now().UTC()); err != nil || n != 2 {
		t.Fatalf("second follower = %d, %v", n, err)
	}
	// An inactive follower account is not counted.
	if _, err := f.db.Exec(f.ctx, `UPDATE users SET status = 'suspended' WHERE id = $1::uuid`, b); err != nil {
		t.Fatal(err)
	}
	if n, err := repo.UnfollowPage(f.ctx, a, org.id); err != nil || n != 0 {
		t.Fatalf("unfollow = %d, %v; want 0 (suspended follower not counted)", n, err)
	}
	if n, err := repo.UnfollowPage(f.ctx, a, org.id); err != nil || n != 0 {
		t.Fatalf("unfollow again = %d, %v", n, err)
	}

	f.setPageStatus(org.id, "inactive")
	if _, err := repo.FollowPage(f.ctx, a, org.id, time.Now().UTC()); !errors.Is(err, domain.ErrPageNotFound) {
		t.Fatalf("follow inactive page err = %v, want ErrPageNotFound", err)
	}
	if _, err := repo.UnfollowPage(f.ctx, a, org.id); !errors.Is(err, domain.ErrPageNotFound) {
		t.Fatalf("unfollow inactive page err = %v, want ErrPageNotFound", err)
	}
	if _, err := repo.FollowPage(f.ctx, a, "00000000-0000-0000-0000-000000000000", time.Now().UTC()); !errors.Is(err, domain.ErrPageNotFound) {
		t.Fatalf("follow unknown page err = %v", err)
	}
}

func TestPageFollowerSeesPagePostsInFollowing(t *testing.T) {
	f := newPostFixture(t)
	org := f.pageOrg()
	repo := NewPagePublicRepository(f.db)
	staff, viewer := f.user("active"), f.user("active")
	post := f.pagePost(org, staff, "promo").ID
	if f.followingHas(viewer, post) {
		t.Fatal("page post must not be in Following before following the page")
	}
	if _, err := repo.FollowPage(f.ctx, viewer, org.id, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if !f.followingHas(viewer, post) {
		t.Fatal("page post must be in Following after following the page")
	}
	if _, err := repo.UnfollowPage(f.ctx, viewer, org.id); err != nil {
		t.Fatal(err)
	}
	if f.followingHas(viewer, post) {
		t.Fatal("page post must leave Following after unfollowing")
	}
}

func TestGetPublicPageLandingURL(t *testing.T) {
	f := newPostFixture(t)
	org := f.pageOrg()
	repo := NewPagePublicRepository(f.db)
	viewer := f.user("active")
	get := func() domain.PublicPage {
		t.Helper()
		p, err := repo.GetPublicPage(f.ctx, org.id, viewer)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := get(); p.LandingURL != nil || p.OrganizationID != org.id || p.Name == "" || p.FollowedByMe {
		t.Fatalf("page without domains = %+v", p)
	}
	f.addDomain(org.id, "subdomain", org.id[:8]+"-sub.zyad.test", "pending")
	if p := get(); p.LandingURL != nil {
		t.Fatalf("pending domain must not be used: %v", *p.LandingURL)
	}
	f.addDomain(org.id, "subdomain", org.id[:8]+"-act.zyad.test", "active")
	if p := get(); p.LandingURL == nil || *p.LandingURL != "https://"+org.id[:8]+"-act.zyad.test" {
		t.Fatalf("active subdomain landing = %v", p.LandingURL)
	}
	customHost := org.id[:8] + "-custom.example.test"
	f.addDomain(org.id, "custom", customHost, "active")
	// Custom TLS is never provisioned automatically: ssl_status stays pending.
	if _, err := f.db.Exec(f.ctx, `UPDATE organization_domains SET ssl_status = 'pending' WHERE canonical_host = $1`, customHost); err != nil {
		t.Fatal(err)
	}
	if p := get(); p.LandingURL == nil || *p.LandingURL != "https://"+org.id[:8]+"-act.zyad.test" {
		t.Fatalf("custom domain without active TLS must lose to the subdomain: %v", p.LandingURL)
	}
	if _, err := f.db.Exec(f.ctx, `UPDATE organization_domains SET ssl_status = 'active' WHERE canonical_host = $1`, customHost); err != nil {
		t.Fatal(err)
	}
	if p := get(); p.LandingURL == nil || *p.LandingURL != "https://"+customHost {
		t.Fatalf("active custom with active TLS must win: %v", p.LandingURL)
	}
	if _, err := repo.FollowPage(f.ctx, viewer, org.id, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if p := get(); !p.FollowedByMe || p.FollowerCount != 1 {
		t.Fatalf("after follow = %+v", p)
	}
}

func TestListPagePostsKeysetAndFilters(t *testing.T) {
	f := newPostFixture(t)
	org := f.pageOrg()
	repo := NewPagePublicRepository(f.db)
	staff, other, viewer := f.user("active"), f.user("active"), f.user("active")
	var ids []string
	for i := 0; i < 5; i++ {
		ids = append(ids, f.pagePost(org, staff, "p").ID)
	}
	byOther := f.pagePost(org, other, "dari staf lain").ID
	f.seed(staff, time.Now()) // personal post of the same staff: not on the page

	var got []string
	var after *domain.Cursor
	for {
		views, err := repo.ListPagePosts(f.ctx, org.id, viewer, after, 3)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range views {
			if v.Page == nil || v.Page.OrganizationID != org.id {
				t.Fatalf("post %s must carry the page badge", v.ID)
			}
			got = append(got, v.ID)
		}
		if len(views) < 3 {
			break
		}
		last := views[len(views)-1]
		after = &domain.Cursor{At: *last.PublishedAt, ID: last.ID}
	}
	if len(got) != 6 {
		t.Fatalf("listed %d posts, want 6: %v", len(got), got)
	}
	seen := map[string]bool{}
	for _, id := range got {
		if seen[id] {
			t.Fatalf("duplicate %s across pages", id)
		}
		seen[id] = true
	}
	for _, id := range append(ids, byOther) {
		if !seen[id] {
			t.Fatalf("missing post %s", id)
		}
	}
	if p, err := repo.GetPublicPage(f.ctx, org.id, viewer); err != nil || p.PostCount != 6 {
		t.Fatalf("post_count = %d, %v; want 6", p.PostCount, err)
	}

	// Block of one staff author hides only that staff's page posts for the blocker.
	f.block(viewer, other)
	views, err := repo.ListPagePosts(f.ctx, org.id, viewer, nil, 50)
	if err != nil || len(views) != 5 {
		t.Fatalf("after block listed %d, %v; want 5", len(views), err)
	}
	// Mutes are not applied.
	if _, err := f.db.Exec(f.ctx, `INSERT INTO social_mutes (muter_user_id, muted_user_id) VALUES ($1::uuid, $2::uuid)`, viewer, staff); err != nil {
		t.Fatal(err)
	}
	if views, err := repo.ListPagePosts(f.ctx, org.id, viewer, nil, 50); err != nil || len(views) != 5 {
		t.Fatalf("muted staff must still be listed: %d, %v", len(views), err)
	}

	f.setPageStatus(org.id, "inactive")
	if _, err := repo.ListPagePosts(f.ctx, org.id, viewer, nil, 50); !errors.Is(err, domain.ErrPageNotFound) {
		t.Fatalf("inactive ListPagePosts err = %v", err)
	}
	if _, err := repo.GetPublicPage(f.ctx, org.id, viewer); !errors.Is(err, domain.ErrPageNotFound) {
		t.Fatalf("inactive GetPublicPage err = %v", err)
	}
}
