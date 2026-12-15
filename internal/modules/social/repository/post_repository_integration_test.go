//go:build integration

package repository

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/database/testutil"
)

type postFixture struct {
	t     *testing.T
	db    *database.Pool
	ctx   context.Context
	repo  *PostRepository
	media *MediaRepository
	users []string
}

func newPostFixture(t *testing.T) *postFixture {
	t.Helper()
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	f := &postFixture{t: t, db: db, ctx: ctx, repo: NewPostRepository(db), media: NewMediaRepository(db)}
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), 15*time.Second)
		defer cc()
		_, _ = db.Exec(c, `DELETE FROM social_media_objects WHERE owner_user_id = ANY($1::uuid[])`, f.users)
		_, _ = db.Exec(c, `DELETE FROM social_posts WHERE author_user_id = ANY($1::uuid[])`, f.users)
		_, _ = db.Exec(c, `DELETE FROM users WHERE id = ANY($1::uuid[])`, f.users)
	})
	return f
}

func (f *postFixture) user(status string) string {
	f.t.Helper()
	var id string
	if err := f.db.QueryRow(f.ctx, `
		INSERT INTO users (name, email, status) VALUES ('Post Test', $1, $2) RETURNING id::text`,
		fmt.Sprintf("post-%s@x.test", testutil.UniqueCode("post")), status).Scan(&id); err != nil {
		f.t.Fatalf("insert user: %v", err)
	}
	f.users = append(f.users, id)
	return id
}

func (f *postFixture) upload(owner string) string {
	f.t.Helper()
	var id string
	if err := f.db.QueryRow(f.ctx, `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	ct, src, size := "image/jpeg", "upload/2026/11/"+id+".jpg", int64(1000)
	if err := f.media.CreateUpload(f.ctx, domain.MediaObject{
		ID: id, OwnerUserID: owner, SourceKey: &src, ContentType: &ct, DeclaredBytes: &size,
	}); err != nil {
		f.t.Fatalf("CreateUpload: %v", err)
	}
	return id
}

// seed inserts a published post at a fixed published_at (bypasses Create).
func (f *postFixture) seed(author string, at time.Time) string {
	f.t.Helper()
	var id string
	if err := f.db.QueryRow(f.ctx, `
		INSERT INTO social_posts (author_user_id, body, status, published_at, created_at)
		VALUES ($1::uuid, 'seed', 'published', $2, $2) RETURNING id::text`, author, at).Scan(&id); err != nil {
		f.t.Fatalf("seed post: %v", err)
	}
	return id
}

func TestCreatePostMediaAttachedOnce(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	other := f.user("active")
	shared := f.upload(author)

	var wg sync.WaitGroup
	errs := make([]error, 2)
	posts := make([]domain.Post, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			posts[i], errs[i] = f.repo.Create(f.ctx, CreatePostInput{
				AuthorID: author, Body: "hi", MediaIDs: []string{shared}, Now: time.Now(),
			})
		}(i)
	}
	wg.Wait()
	var ok, invalid, winner = 0, 0, -1
	for i, err := range errs {
		switch {
		case err == nil:
			ok++
			winner = i
		case errors.Is(err, domain.ErrMediaInvalid):
			invalid++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if ok != 1 || invalid != 1 {
		t.Fatalf("ok=%d invalid=%d; want 1/1", ok, invalid)
	}
	if posts[winner].Status != domain.PostProcessing {
		t.Fatalf("status = %s; want processing", posts[winner].Status)
	}
	var postID, status string
	if err := f.db.QueryRow(f.ctx, `SELECT post_id::text, status FROM social_media_objects WHERE id = $1::uuid`, shared).
		Scan(&postID, &status); err != nil || postID != posts[winner].ID || status != domain.MediaQueued {
		t.Fatalf("media post=%s status=%s err=%v; want %s/queued", postID, status, err, posts[winner].ID)
	}
	var orphan int
	if err := f.db.QueryRow(f.ctx, `SELECT count(*) FROM social_posts WHERE author_user_id = $1::uuid`, author).Scan(&orphan); err != nil || orphan != 1 {
		t.Fatalf("posts by author = %d, %v; want 1 (loser rolled back)", orphan, err)
	}

	foreign := f.upload(other)
	if _, err := f.repo.Create(f.ctx, CreatePostInput{AuthorID: author, Body: "x", MediaIDs: []string{foreign}, Now: time.Now()}); !errors.Is(err, domain.ErrMediaInvalid) {
		t.Fatalf("foreign media err = %v; want ErrMediaInvalid", err)
	}
}

func TestCreatePostTextOnlyAndRegionSnapshot(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	var region string
	if err := f.db.QueryRow(f.ctx, `SELECT code FROM regions LIMIT 1`).Scan(&region); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(f.ctx, `INSERT INTO user_profiles (user_id, region_code, region_source) VALUES ($1::uuid, $2, 'manual')`, author, region); err != nil {
		t.Fatal(err)
	}
	p, err := f.repo.Create(f.ctx, CreatePostInput{AuthorID: author, Body: "teks", Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != domain.PostPublished || p.PublishedAt == nil {
		t.Fatalf("text-only post = %+v; want published with published_at", p)
	}
	var got string
	if err := f.db.QueryRow(f.ctx, `SELECT region_code FROM social_post_regions WHERE post_id = $1::uuid`, p.ID).Scan(&got); err != nil || got != region {
		t.Fatalf("region snapshot = %q, %v; want %q", got, err, region)
	}

	// No profile region -> no snapshot row.
	noRegion := f.user("active")
	p2, err := f.repo.Create(f.ctx, CreatePostInput{AuthorID: noRegion, Body: "x", Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.db.QueryRow(f.ctx, `SELECT count(*) FROM social_post_regions WHERE post_id = $1::uuid`, p2.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("regions = %d, %v; want 0", n, err)
	}
}

func TestListFeedKeysetStable(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	viewer := f.user("active")
	// Far-future window so leftovers from other tests never interleave.
	base := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	var ids []string // newest first expected order is computed from DB
	for i := 0; i < 25; i++ {
		at := base.Add(time.Duration(i/5) * time.Minute) // 5 groups of 5 identical published_at
		ids = append(ids, f.seed(author, at))
	}
	mine := map[string]bool{}
	for _, id := range ids {
		mine[id] = true
	}
	var want []string
	rows, err := f.db.Query(f.ctx, `SELECT id::text FROM social_posts WHERE author_user_id = $1::uuid ORDER BY published_at DESC, id DESC`, author)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		want = append(want, id)
	}
	rows.Close()

	var got []string
	var cur *domain.Cursor
	deleted := ""
	for page := 0; page < 3; page++ {
		limit := 10
		items, err := f.repo.ListFeed(f.ctx, viewer, domain.ScopeGlobal, cur, limit)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			if !mine[it.ID] {
				t.Fatalf("foreign post %s leaked into the future window", it.ID)
			}
			got = append(got, it.ID)
		}
		last := items[len(items)-1]
		cur = &domain.Cursor{At: *last.PublishedAt, ID: last.ID}
		if page == 0 {
			// Mutate between pages: a newer post appears, an older unseen one is deleted.
			f.seed(author, base.Add(time.Hour))
			deleted = want[15]
			if err := f.repo.SoftDelete(f.ctx, deleted, author, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
	}
	// 10 + 10 + (5 - 1 deleted) from the original set, no dupes, no new post.
	seen := map[string]bool{}
	for _, id := range got {
		if seen[id] {
			t.Fatalf("duplicate id %s", id)
		}
		seen[id] = true
		if id == deleted {
			t.Fatalf("deleted post %s still listed", id)
		}
	}
	var expect []string
	for _, id := range want {
		if id != deleted {
			expect = append(expect, id)
		}
	}
	if len(got) != len(expect) {
		t.Fatalf("got %d ids; want %d", len(got), len(expect))
	}
	for i := range expect {
		if got[i] != expect[i] {
			t.Fatalf("order mismatch at %d: %s vs %s", i, got[i], expect[i])
		}
	}
}

func TestVisibilityRules(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	viewer := f.user("active")
	suspended := f.user("suspended")

	m := f.upload(author)
	proc, err := f.repo.Create(f.ctx, CreatePostInput{AuthorID: author, Body: "p", MediaIDs: []string{m}, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := f.repo.IsVisible(f.ctx, proc.ID); v {
		t.Fatal("processing post must not be visible")
	}
	if _, err := f.repo.Get(f.ctx, proc.ID, author); err != nil {
		t.Fatalf("author Get processing: %v", err)
	}
	if _, err := f.repo.Get(f.ctx, proc.ID, viewer); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("other Get processing err = %v; want ErrPostNotFound", err)
	}

	pub, err := f.repo.Create(f.ctx, CreatePostInput{AuthorID: author, Body: "pub", Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	susp, err := f.repo.Create(f.ctx, CreatePostInput{AuthorID: suspended, Body: "s", Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	inFeed := func(id string) bool {
		items, err := f.repo.ListFeed(f.ctx, viewer, domain.ScopeGlobal, nil, 50)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			if it.ID == id {
				return true
			}
		}
		return false
	}
	if !inFeed(pub.ID) || inFeed(proc.ID) || inFeed(susp.ID) {
		t.Fatalf("feed visibility wrong: pub=%v proc=%v susp=%v", inFeed(pub.ID), inFeed(proc.ID), inFeed(susp.ID))
	}
	if v, _ := f.repo.IsVisible(f.ctx, susp.ID); v {
		t.Fatal("suspended author's post must not be visible")
	}
	if _, err := f.repo.Get(f.ctx, susp.ID, viewer); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("Get suspended err = %v", err)
	}

	// Photos: only ready media, ordered; liked_by_me / is_mine.
	if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET status='ready', key_1080='photo/a_1080.webp', key_320='photo/a_320.webp', width=10, height=5 WHERE id=$1::uuid`, m); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(f.ctx, `UPDATE social_posts SET status='published', published_at=now() WHERE id=$1::uuid`, proc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(f.ctx, `INSERT INTO social_post_likes (post_id, user_id) VALUES ($1::uuid, $2::uuid)`, proc.ID, viewer); err != nil {
		t.Fatal(err)
	}
	v, err := f.repo.Get(f.ctx, proc.ID, viewer)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Photos) != 1 || v.Photos[0].LargeKey != "photo/a_1080.webp" || !v.LikedByMe || v.IsMine || v.Author.ID != author {
		t.Fatalf("view = %+v", v)
	}

	// SoftDelete.
	if err := f.repo.SoftDelete(f.ctx, pub.ID, viewer, time.Now()); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("non-author SoftDelete err = %v; want ErrPostNotFound", err)
	}
	if err := f.repo.SoftDelete(f.ctx, proc.ID, author, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Deleted posts no longer get a purge date: the media is queued for quarantine instead.
	var purge *time.Time
	var qstate string
	if err := f.db.QueryRow(f.ctx, `SELECT purge_after, quarantine_state FROM social_media_objects WHERE id=$1::uuid`, m).Scan(&purge, &qstate); err != nil || purge != nil || qstate != domain.QuarantinePending {
		t.Fatalf("purge_after = %v, state = %q, %v; want NULL/pending", purge, qstate, err)
	}
	if v, _ := f.repo.IsVisible(f.ctx, proc.ID); v {
		t.Fatal("deleted post visible")
	}
	if _, err := f.repo.Get(f.ctx, proc.ID, author); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("Get deleted err = %v", err)
	}

	// ListByAuthor: all statuses except deleted, newest created first.
	list, err := f.repo.ListByAuthor(f.ctx, author, nil, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != pub.ID {
		t.Fatalf("ListByAuthor = %d items; want only %s", len(list), pub.ID)
	}
}
