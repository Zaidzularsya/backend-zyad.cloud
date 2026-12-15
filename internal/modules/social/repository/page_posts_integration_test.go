//go:build integration

package repository

import (
	"errors"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/database/testutil"
)

// pageOrgFixture is one active organization with an active social page.
type pageOrgFixture struct {
	id    string
	codes []string
}

func (f *postFixture) pageOrg(codes ...string) pageOrgFixture {
	f.t.Helper()
	suffix := strings.ReplaceAll(testutil.UniqueCode("pp"), ".", "-")
	var orgID string
	if err := f.db.QueryRow(f.ctx, `INSERT INTO organizations (type, slug, name, status, data_placement)
		VALUES ('customer', $1, $1, 'active', 'shared') RETURNING id::text`, "pp-"+suffix).Scan(&orgID); err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() {
		_, _ = f.db.Exec(f.ctx, `DELETE FROM social_posts WHERE page_organization_id = $1::uuid`, orgID)
		_, _ = f.db.Exec(f.ctx, `DELETE FROM social_pages WHERE organization_id = $1::uuid`, orgID)
		_, _ = f.db.Exec(f.ctx, `DELETE FROM organizations WHERE id = $1::uuid`, orgID)
	})
	staff := f.user("active")
	if _, err := NewPageRepository(f.db).Upsert(f.ctx, orgID, staff,
		domain.PageSnapshot{DisplayName: "Page " + suffix, ServiceAreaCodes: codes}, time.Now().UTC()); err != nil {
		f.t.Fatal(err)
	}
	return pageOrgFixture{id: orgID, codes: codes}
}

func (f *postFixture) regionCodes(n int) []string {
	f.t.Helper()
	rows, err := f.db.Query(f.ctx, `SELECT code FROM regions ORDER BY code LIMIT $1`, n)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

func (f *postFixture) pagePost(org pageOrgFixture, staff, body string) domain.Post {
	f.t.Helper()
	orgID := org.id
	p, err := f.repo.Create(f.ctx, CreatePostInput{AuthorID: staff, Body: body, Now: time.Now().UTC(),
		PageOrganizationID: &orgID, RegionCodes: org.codes})
	if err != nil {
		f.t.Fatalf("create page post: %v", err)
	}
	return p
}

func (f *postFixture) setPageStatus(orgID, status string) {
	f.t.Helper()
	if _, err := f.db.Exec(f.ctx, `UPDATE social_pages SET status = $2 WHERE organization_id = $1::uuid`, orgID, status); err != nil {
		f.t.Fatal(err)
	}
}

func (f *postFixture) regionFeedHas(viewer, postID string) bool {
	f.t.Helper()
	items, err := f.repo.ListFeed(f.ctx, viewer, domain.ScopeRegion, nil, 50)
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

func TestCreatePagePostRegionsFromAreaNotProfile(t *testing.T) {
	f := newPostFixture(t)
	codes := f.regionCodes(2)
	if len(codes) < 2 {
		t.Skip("need 2 regions")
	}
	org := f.pageOrg(codes...)
	staff := f.user("active") // no profile region

	p := f.pagePost(org, staff, "halo")
	if p.PageOrganizationID == nil || *p.PageOrganizationID != org.id {
		t.Fatalf("post = %+v", p)
	}
	var n int
	if err := f.db.QueryRow(f.ctx, `SELECT count(*) FROM social_post_regions WHERE post_id = $1::uuid`, p.ID).Scan(&n); err != nil || n != 2 {
		t.Fatalf("regions = %d, %v; want 2", n, err)
	}

	// A staff profile region must be ignored for page posts.
	if _, err := f.db.Exec(f.ctx, `INSERT INTO user_profiles (user_id, region_code, region_source) VALUES ($1::uuid, $2, 'manual')`, staff, codes[0]); err != nil {
		t.Fatal(err)
	}
	empty := f.pageOrg()
	p2 := f.pagePost(empty, staff, "tanpa area")
	if err := f.db.QueryRow(f.ctx, `SELECT count(*) FROM social_post_regions WHERE post_id = $1::uuid`, p2.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("empty Area Layanan regions = %d, %v; want 0", n, err)
	}

	v, err := f.repo.Get(f.ctx, p.ID, f.user("active"))
	if err != nil || v.Page == nil || v.Page.OrganizationID != org.id || !strings.HasPrefix(v.Page.Name, "Page ") {
		t.Fatalf("Get page badge = %+v, %v", v.Page, err)
	}
	personal := f.seed(staff, time.Now())
	if v, err := f.repo.Get(f.ctx, personal, staff); err != nil || v.Page != nil {
		t.Fatalf("personal post page = %+v, %v; want nil", v.Page, err)
	}
}

func TestPagePostCrossTenant(t *testing.T) {
	f := newPostFixture(t)
	orgA, orgB := f.pageOrg(), f.pageOrg()
	staffA, staffB := f.user("active"), f.user("active")
	postB := f.pagePost(orgB, staffB, "milik B")

	// Even a manager of A, and even the author id, cannot delete B's post from A's context.
	for _, actor := range []string{staffA, staffB} {
		if err := f.repo.SoftDeletePagePost(f.ctx, postB.ID, orgA.id, actor, true, time.Now().UTC()); !errors.Is(err, domain.ErrPostNotFound) {
			t.Fatalf("cross-tenant delete by %s = %v; want ErrPostNotFound", actor, err)
		}
	}
	var deleted *time.Time
	if err := f.db.QueryRow(f.ctx, `SELECT deleted_at FROM social_posts WHERE id = $1::uuid`, postB.ID).Scan(&deleted); err != nil || deleted != nil {
		t.Fatalf("B's post deleted_at = %v, %v; want intact", deleted, err)
	}
}

func TestPagePostDeleteRules(t *testing.T) {
	f := newPostFixture(t)
	org := f.pageOrg()
	author, other, owner := f.user("active"), f.user("active"), f.user("active")
	now := time.Now().UTC()

	// Author deletes without manage (social.post may have been revoked).
	own := f.pagePost(org, author, "milik penulis")
	if err := f.repo.SoftDeletePagePost(f.ctx, own.ID, org.id, author, false, now); err != nil {
		t.Fatalf("author delete: %v", err)
	}
	// Another staff without manage: not found, post intact.
	p := f.pagePost(org, author, "milik penulis 2")
	if err := f.repo.SoftDeletePagePost(f.ctx, p.ID, org.id, other, false, now); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("other staff delete = %v; want ErrPostNotFound", err)
	}
	if _, err := f.repo.Get(f.ctx, p.ID, other); err != nil {
		t.Fatalf("post must remain visible: %v", err)
	}
	// Manager deletes anyone's post.
	if err := f.repo.SoftDeletePagePost(f.ctx, p.ID, org.id, owner, true, now); err != nil {
		t.Fatalf("manager delete: %v", err)
	}
	// Deleting twice and personal posts through the page endpoint are not found.
	if err := f.repo.SoftDeletePagePost(f.ctx, p.ID, org.id, owner, true, now); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("second delete = %v", err)
	}
	personal := f.seed(author, now)
	if err := f.repo.SoftDeletePagePost(f.ctx, personal, org.id, author, true, now); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("personal post via page delete = %v; want ErrPostNotFound", err)
	}
}

// Deactivating the page (or its organization) hides its posts on every read
// path; reactivating brings them back. Personal posts are unaffected.
func TestPagePostsFollowPageStatus(t *testing.T) {
	f := newPostFixture(t)
	codes := f.regionCodes(1)
	if len(codes) < 1 {
		t.Skip("need a region")
	}
	org := f.pageOrg(codes...)
	inter, saves, profiles := newInteractionRepo(f), NewSaveRepository(f.db), NewProfileRepository(f.db)
	staff, viewer := f.user("active"), f.user("active")
	if _, err := f.db.Exec(f.ctx, `INSERT INTO user_profiles (user_id, region_code, region_source) VALUES ($1::uuid, $2, 'manual')`, viewer, codes[0]); err != nil {
		t.Fatal(err)
	}
	pages := NewPagePublicRepository(f.db)
	if _, err := pages.FollowPage(f.ctx, viewer, org.id, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	post := f.pagePost(org, staff, "pengumuman").ID
	personal := f.seed(staff, time.Now())
	if _, err := inter.Like(f.ctx, post, viewer, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := saves.Save(f.ctx, viewer, post, time.Now()); err != nil {
		t.Fatal(err)
	}
	comment := f.comment(inter, post, viewer, nil, "komentar")

	visible := func(label string, want bool) {
		t.Helper()
		// The author's profile counts the page post only while the page is active
		// (the personal post is always counted).
		prof, err := profiles.GetProfile(f.ctx, staff, viewer)
		if err != nil {
			t.Fatal(err)
		}
		wantCount := 1
		if want {
			wantCount = 2
		}
		if prof.PostCount != wantCount {
			t.Errorf("%s: profile post_count = %d, want %d", label, prof.PostCount, wantCount)
		}
		_, getErr := f.repo.Get(f.ctx, post, viewer)
		_, authorGetErr := f.repo.Get(f.ctx, post, staff)
		_, likeErr := inter.Like(f.ctx, post, f.user("active"), time.Now())
		_, listErr := inter.ListComments(f.ctx, post, viewer, nil, 10)
		_, commentErr := inter.GetComment(f.ctx, comment.ID, viewer)
		saved, err := saves.ListSaved(f.ctx, viewer, nil, 10)
		if err != nil {
			t.Fatal(err)
		}
		inSaved := false
		for _, v := range saved {
			inSaved = inSaved || v.ID == post
		}
		userPosts, err := profiles.ListUserPosts(f.ctx, staff, viewer, nil, 10)
		if err != nil {
			t.Fatal(err)
		}
		inProfile, personalInProfile := false, false
		for _, v := range userPosts {
			inProfile = inProfile || v.ID == post
			personalInProfile = personalInProfile || v.ID == personal
		}
		mine, err := f.repo.ListByAuthor(f.ctx, staff, nil, 10)
		if err != nil {
			t.Fatal(err)
		}
		inMine := false
		for _, v := range mine {
			inMine = inMine || v.ID == post
		}
		// A page follower's Following tab and the public page follow the same rule.
		_, pageErr := pages.GetPublicPage(f.ctx, org.id, viewer)
		pagePosts, pagePostsErr := pages.ListPagePosts(f.ctx, org.id, viewer, nil, 10)
		inPagePosts := false
		for _, v := range pagePosts {
			inPagePosts = inPagePosts || v.ID == post
		}
		pageUp := pageErr == nil && pagePostsErr == nil
		if pageUp != want {
			t.Errorf("%s: public page up = %v (%v, %v), want %v", label, pageUp, pageErr, pagePostsErr, want)
		}
		got := map[string]bool{
			"following": f.followingHas(viewer, post), "pagePosts": inPagePosts,
			"global": f.feedHas(viewer, post), "region": f.regionFeedHas(viewer, post),
			"get": getErr == nil, "get(author)": authorGetErr == nil, "like": likeErr == nil, "comments": listErr == nil,
			"getComment": commentErr == nil, "saved": inSaved, "profile": inProfile, "mine": inMine,
		}
		for path, ok := range got {
			if ok != want {
				t.Errorf("%s: %s visible = %v, want %v", label, path, ok, want)
			}
		}
		if !f.feedHas(viewer, personal) || !personalInProfile {
			t.Errorf("%s: personal post must stay visible", label)
		}
		if ok, err := f.repo.IsVisible(f.ctx, post); err != nil || ok != want {
			t.Errorf("%s: IsVisible = %v, %v; want %v", label, ok, err, want)
		}
	}

	visible("active", true)
	f.setPageStatus(org.id, "inactive")
	visible("page inactive", false)
	f.setPageStatus(org.id, "active")
	visible("page reactivated", true)
	if _, err := f.db.Exec(f.ctx, `UPDATE organizations SET status = 'suspended' WHERE id = $1::uuid`, org.id); err != nil {
		t.Fatal(err)
	}
	visible("organization suspended", false)
	if _, err := f.db.Exec(f.ctx, `UPDATE organizations SET status = 'active' WHERE id = $1::uuid`, org.id); err != nil {
		t.Fatal(err)
	}
	visible("organization active again", true)
}

// A page post by a staff member the viewer blocked stays hidden for that viewer.
func TestPagePostRespectsBlockOfStaffAuthor(t *testing.T) {
	f := newPostFixture(t)
	org := f.pageOrg()
	staff, viewer := f.user("active"), f.user("active")
	post := f.pagePost(org, staff, "x").ID
	if !f.feedHas(viewer, post) {
		t.Fatal("page post must be visible before the block")
	}
	f.block(viewer, staff)
	if f.feedHas(viewer, post) {
		t.Fatal("blocked staff author's page post must be hidden")
	}
}
