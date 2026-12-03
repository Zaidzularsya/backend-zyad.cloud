//go:build integration

package repository

import (
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

// sharePost seeds a published post with counters and (optionally) one ready photo.
func (f *postFixture) sharePost(author string, publishedAt time.Time, likes, comments int, withPhoto bool) string {
	f.t.Helper()
	var id string
	if err := f.db.QueryRow(f.ctx, `
		INSERT INTO social_posts (author_user_id, body, status, published_at, created_at, like_count, comment_count)
		VALUES ($1::uuid, 'share', 'published', $2, $2, $3, $4) RETURNING id::text`,
		author, publishedAt, likes, comments).Scan(&id); err != nil {
		f.t.Fatalf("seed share post: %v", err)
	}
	if withPhoto {
		f.readyPhoto(author, id)
	}
	return id
}

func (f *postFixture) readyPhoto(owner, postID string) {
	f.t.Helper()
	if _, err := f.db.Exec(f.ctx, `
		INSERT INTO social_media_objects (owner_user_id, kind, status, key_1080, key_320, width, height, post_id, position)
		VALUES ($1::uuid, 'photo', 'ready', 'p/a_1080.webp', 'p/a_320.webp', 10, 5, $2::uuid, 0)`, owner, postID); err != nil {
		f.t.Fatalf("seed photo: %v", err)
	}
}

// only keeps the fixture's own posts so rows left by other tests cannot interfere.
func only(views []domain.PostView, ids ...string) []string {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	out := []string{}
	for _, v := range views {
		if want[v.ID] {
			out = append(out, v.ID)
		}
	}
	return out
}

func equalIDs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestShareRepository_ListTrending(t *testing.T) {
	f := newPostFixture(t)
	repo := NewShareRepository(f.db)
	now := time.Now().UTC()
	author, suspended := f.user("active"), f.user("active")
	f.suspend(suspended, nil)

	a := f.sharePost(author, now.Add(-2*time.Hour), 2, 0, true)    // score 2
	b := f.sharePost(author, now.Add(-3*time.Hour), 0, 2, true)    // score 4
	c := f.sharePost(author, now.Add(-8*24*time.Hour), 5, 0, true) // too old
	d := f.sharePost(author, now.Add(-1*time.Hour), 9, 9, false)   // no photo
	e := f.sharePost(author, now.Add(-1*time.Hour), 9, 9, true)
	f.setPostModeration(e, "hidden_pending_review")
	g1 := f.sharePost(suspended, now.Add(-1*time.Hour), 9, 9, true)
	org := f.pageOrg()
	pageAuthor := f.user("active")
	g := f.pagePost(org, pageAuthor, "tenant")
	if _, err := f.db.Exec(f.ctx, `UPDATE social_posts SET like_count = 9 WHERE id = $1::uuid`, g.ID); err != nil {
		t.Fatal(err)
	}
	f.readyPhoto(pageAuthor, g.ID)
	f.setPageStatus(org.id, "inactive")
	// A post whose only photo is quarantined must not count as having a photo.
	h := f.sharePost(author, now.Add(-1*time.Hour), 9, 9, true)
	if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET quarantine_state = 'pending' WHERE post_id = $1::uuid`, h); err != nil {
		t.Fatal(err)
	}
	all := []string{a, b, c, d, e, g1, g.ID, h}

	// Large limit + filter: the shared test DB may hold other tests' posts.
	got, err := repo.ListTrending(f.ctx, "", now.Add(-7*24*time.Hour), 500)
	if err != nil {
		t.Fatal(err)
	}
	if ids := only(got, all...); !equalIDs(ids, []string{b, a}) {
		t.Fatalf("trending = %v, want [B A] = %v", ids, []string{b, a})
	}
	if len(got[0].Photos) == 0 {
		t.Fatal("trending views must carry photos")
	}

	got, err = repo.ListTrending(f.ctx, b, now.Add(-7*24*time.Hour), 500)
	if err != nil {
		t.Fatal(err)
	}
	if ids := only(got, all...); !equalIDs(ids, []string{a}) {
		t.Fatalf("trending excluding B = %v, want [A]", ids)
	}

	recent, err := repo.ListRecentWithPhotos(f.ctx, []string{b, a}, 500)
	if err != nil {
		t.Fatal(err)
	}
	if ids := only(recent, all...); !equalIDs(ids, []string{c}) {
		t.Fatalf("recent = %v, want [C]", ids)
	}
}

func TestShareRepository_ResolvePageSlug(t *testing.T) {
	f := newPostFixture(t)
	repo := NewShareRepository(f.db)
	org := f.pageOrg()
	slug := "Toko-" + org.id // mixed case on purpose
	if _, err := f.db.Exec(f.ctx, `UPDATE organizations SET slug = lower($2) WHERE id = $1::uuid`, org.id, slug); err != nil {
		t.Fatal(err)
	}
	got, err := repo.ResolvePageSlug(f.ctx, slug)
	if err != nil || got != org.id {
		t.Fatalf("ResolvePageSlug(%q) = %q, %v; want %q", slug, got, err, org.id)
	}
	f.setPageStatus(org.id, "inactive")
	if _, err := repo.ResolvePageSlug(f.ctx, slug); !errors.Is(err, domain.ErrPageNotFound) {
		t.Fatalf("inactive page err = %v, want ErrPageNotFound", err)
	}
	if _, err := repo.ResolvePageSlug(f.ctx, "tidak-ada-"+org.id); !errors.Is(err, domain.ErrPageNotFound) {
		t.Fatalf("unknown slug err = %v, want ErrPageNotFound", err)
	}
}

func TestPagePublicRepository_GetPublicPage_Slug(t *testing.T) {
	f := newPostFixture(t)
	org := f.pageOrg()
	if _, err := f.db.Exec(f.ctx, `UPDATE organizations SET slug = 'toko-budi-'||left(id::text, 8) WHERE id = $1::uuid`, org.id); err != nil {
		t.Fatal(err)
	}
	var want string
	if err := f.db.QueryRow(f.ctx, `SELECT slug FROM organizations WHERE id = $1::uuid`, org.id).Scan(&want); err != nil {
		t.Fatal(err)
	}
	p, err := NewPagePublicRepository(f.db).GetPublicPage(f.ctx, org.id, domain.AnonymousViewerID)
	if err != nil {
		t.Fatal(err)
	}
	if p.Slug != want {
		t.Fatalf("Slug = %q, want %q", p.Slug, want)
	}
}
