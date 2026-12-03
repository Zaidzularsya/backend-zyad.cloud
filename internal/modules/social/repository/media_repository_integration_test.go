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

const mib = int64(1 << 20)

type mediaFixture struct {
	t      *testing.T
	db     *database.Pool
	ctx    context.Context
	repo   *MediaRepository
	userID string
}

func newMediaFixture(t *testing.T) *mediaFixture {
	t.Helper()
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	f := &mediaFixture{t: t, db: db, ctx: ctx, repo: NewMediaRepository(db)}
	suffix := testutil.UniqueCode("media")
	if err := db.QueryRow(ctx, `
		INSERT INTO users (name, email, status) VALUES ('Media Test', $1, 'active') RETURNING id::text`,
		fmt.Sprintf("media-%s@x.test", suffix)).Scan(&f.userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_, _ = db.Exec(c, `DELETE FROM social_media_objects WHERE owner_user_id = $1::uuid`, f.userID)
		_, _ = db.Exec(c, `DELETE FROM social_posts WHERE author_user_id = $1::uuid`, f.userID)
		_, _ = db.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, f.userID)
	})
	return f
}

func (f *mediaFixture) post(status string) string {
	f.t.Helper()
	var id string
	if err := f.db.QueryRow(f.ctx, `
		INSERT INTO social_posts (author_user_id, body, status) VALUES ($1::uuid, 'x', $2) RETURNING id::text`,
		f.userID, status).Scan(&id); err != nil {
		f.t.Fatalf("insert post: %v", err)
	}
	return id
}

// media inserts an object through CreateUpload and attaches it to postID.
func (f *mediaFixture) media(status string, size int64, postID string, pos int) string {
	f.t.Helper()
	var id string
	if err := f.db.QueryRow(f.ctx, `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	ct, src := "image/jpeg", "upload/2026/11/"+id+".jpg"
	if err := f.repo.CreateUpload(f.ctx, domain.MediaObject{
		ID: id, OwnerUserID: f.userID, Status: status, SourceKey: &src, ContentType: &ct, DeclaredBytes: &size,
	}); err != nil {
		f.t.Fatalf("CreateUpload: %v", err)
	}
	if postID != "" {
		if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET post_id = $2::uuid, position = $3 WHERE id = $1::uuid`,
			id, postID, pos); err != nil {
			f.t.Fatalf("attach: %v", err)
		}
	}
	if status == domain.MediaProcessing {
		if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET attempts = 1 WHERE id = $1::uuid`, id); err != nil {
			f.t.Fatalf("set attempts: %v", err)
		}
	}
	return id
}

func (f *mediaFixture) get(id string) (status string, purge *time.Time) {
	f.t.Helper()
	if err := f.db.QueryRow(f.ctx, `SELECT status, purge_after FROM social_media_objects WHERE id = $1::uuid`, id).
		Scan(&status, &purge); err != nil {
		f.t.Fatal(err)
	}
	return
}

func TestMediaQuota(t *testing.T) {
	f := newMediaFixture(t)
	f.media(domain.MediaUploading, 3*mib, "", 0)
	f.media(domain.MediaQueued, 3*mib, "", 0)
	held := f.media(domain.MediaReady, 5*mib, "", 0)
	if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET purge_after = now() WHERE id = $1::uuid`, held); err != nil {
		t.Fatal(err)
	}
	gone := f.media(domain.MediaReady, 7*mib, "", 0)
	if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET status = 'deleted', deleted_at = now() WHERE id = $1::uuid`, gone); err != nil {
		t.Fatal(err)
	}

	// Quarantined media (purge_after NULL after the 000199 backfill) is excluded from the user
	// quota but still counts toward total capacity.
	quarantined := f.media(domain.MediaReady, 2*mib, "", 0)
	if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET quarantine_state = 'pending' WHERE id = $1::uuid`, quarantined); err != nil {
		t.Fatal(err)
	}

	got, err := f.repo.UserQuotaBytes(f.ctx, f.userID)
	if err != nil || got != 6*mib {
		t.Fatalf("UserQuotaBytes = %d, %v; want %d", got, err, 6*mib)
	}
	// Other tests' rows may exist in the shared DB, so assert on the delta.
	total, err := f.repo.TotalBytes(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	var mine int64
	if err := f.db.QueryRow(f.ctx, `SELECT SUM(size_bytes) FROM social_media_objects WHERE owner_user_id = $1::uuid AND status <> 'deleted'`, f.userID).Scan(&mine); err != nil || mine != 13*mib {
		t.Fatalf("fixture sum = %d, %v", mine, err)
	}
	if total < 13*mib {
		t.Fatalf("TotalBytes = %d, want >= %d (must include retained and quarantined objects)", total, 13*mib)
	}
}

func TestMediaClaimNext(t *testing.T) {
	f := newMediaFixture(t)
	now := time.Now().UTC()
	postID := f.post(domain.PostProcessing)
	id := f.media(domain.MediaQueued, mib, postID, 0)

	// Two concurrent workers: exactly one gets the object.
	var wg sync.WaitGroup
	var mu sync.Mutex
	claimed := 0
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, ok, err := f.repo.ClaimNext(f.ctx, now, 5*time.Minute)
			if err != nil {
				t.Errorf("ClaimNext: %v", err)
				return
			}
			if ok && m.ID == id {
				mu.Lock()
				claimed++
				mu.Unlock()
				if m.Status != domain.MediaProcessing || m.Attempts != 1 || m.LeaseUntil == nil {
					t.Errorf("claimed object = %+v", m)
				}
			}
		}()
	}
	wg.Wait()
	if claimed != 1 {
		t.Fatalf("claimed %d times, want 1", claimed)
	}

	// Live lease: not claimable. Expired lease: claimable again.
	if m, ok, _ := f.repo.ClaimNext(f.ctx, now.Add(time.Minute), time.Minute); ok && m.ID == id {
		t.Fatal("object with live lease was claimed")
	}
	m, ok, err := f.repo.ClaimNext(f.ctx, now.Add(10*time.Minute), time.Minute)
	if err != nil || !ok || m.ID != id || m.Attempts != 2 {
		t.Fatalf("expired lease reclaim = %+v ok=%v err=%v", m, ok, err)
	}

	// Backoff: next_attempt_at in the future blocks, then allows.
	at := now.Add(time.Hour)
	if err := f.repo.MarkRetry(f.ctx, id, 2, "boom", at); err != nil {
		t.Fatal(err)
	}
	if m, ok, _ := f.repo.ClaimNext(f.ctx, now.Add(30*time.Minute), time.Minute); ok && m.ID == id {
		t.Fatal("claimed before next_attempt_at")
	}
	if m, ok, _ := f.repo.ClaimNext(f.ctx, at.Add(time.Second), time.Minute); !ok || m.ID != id {
		t.Fatalf("not claimed after next_attempt_at: %+v ok=%v", m, ok)
	}

	// Soft-deleted post: skipped.
	delPost := f.post(domain.PostProcessing)
	delMedia := f.media(domain.MediaQueued, mib, delPost, 0)
	if _, err := f.db.Exec(f.ctx, `UPDATE social_posts SET deleted_at = now() WHERE id = $1::uuid`, delPost); err != nil {
		t.Fatal(err)
	}
	if m, ok, _ := f.repo.ClaimNext(f.ctx, now.Add(24*time.Hour), time.Minute); ok && m.ID == delMedia {
		t.Fatal("media of a deleted post was claimed")
	}
}

func TestMediaMarkReadyPublishesLast(t *testing.T) {
	f := newMediaFixture(t)
	postID := f.post(domain.PostProcessing)
	a := f.media(domain.MediaProcessing, mib, postID, 0)
	b := f.media(domain.MediaProcessing, mib, postID, 1)
	res := domain.ReadyMedia{LargeKey: "photo/2026/11/a_1080.webp", ThumbKey: "photo/2026/11/a_320.webp", Width: 1080, Height: 720, SizeBytes: 90000}

	if published, err := f.repo.MarkReady(f.ctx, a, 1, res); err != nil || published {
		t.Fatalf("first MarkReady published=%v err=%v", published, err)
	}
	published, err := f.repo.MarkReady(f.ctx, b, 1, res)
	if err != nil || !published {
		t.Fatalf("last MarkReady published=%v err=%v", published, err)
	}
	var status string
	var publishedAt *time.Time
	var size int64
	if err := f.db.QueryRow(f.ctx, `SELECT status, published_at FROM social_posts WHERE id = $1::uuid`, postID).Scan(&status, &publishedAt); err != nil {
		t.Fatal(err)
	}
	if status != domain.PostPublished || publishedAt == nil {
		t.Fatalf("post status=%s published_at=%v", status, publishedAt)
	}
	if err := f.db.QueryRow(f.ctx, `SELECT size_bytes FROM social_media_objects WHERE id = $1::uuid`, a).Scan(&size); err != nil || size != 90000 {
		t.Fatalf("size_bytes = %d, %v", size, err)
	}

	// Deleted post is never published.
	delPost := f.post(domain.PostProcessing)
	m := f.media(domain.MediaProcessing, mib, delPost, 0)
	if _, err := f.db.Exec(f.ctx, `UPDATE social_posts SET deleted_at = now() WHERE id = $1::uuid`, delPost); err != nil {
		t.Fatal(err)
	}
	if published, err := f.repo.MarkReady(f.ctx, m, 1, res); err != nil || published {
		t.Fatalf("deleted post published=%v err=%v", published, err)
	}
}

func TestMediaMarkReadyConcurrentLastTwo(t *testing.T) {
	f := newMediaFixture(t)
	postID := f.post(domain.PostProcessing)
	ids := []string{f.media(domain.MediaProcessing, mib, postID, 0), f.media(domain.MediaProcessing, mib, postID, 1)}
	res := domain.ReadyMedia{LargeKey: "k1", ThumbKey: "k2", Width: 1, Height: 1, SizeBytes: 1}
	var wg sync.WaitGroup
	results := make([]bool, 2)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := f.repo.MarkReady(f.ctx, ids[i], 1, res)
			if err != nil {
				t.Errorf("MarkReady: %v", err)
			}
			results[i] = p
		}()
	}
	wg.Wait()
	if results[0] == results[1] {
		t.Fatalf("exactly one MarkReady must publish, got %v", results)
	}
}

func TestMediaMarkFailed(t *testing.T) {
	f := newMediaFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	postID := f.post(domain.PostProcessing)
	bad := f.media(domain.MediaProcessing, mib, postID, 0)
	sibling := f.media(domain.MediaReady, 2*mib, postID, 1)

	if err := f.repo.MarkFailed(f.ctx, bad, 1, "decode error", now); err != nil {
		t.Fatal(err)
	}
	var status string
	var reason *string
	if err := f.db.QueryRow(f.ctx, `SELECT status, failure_reason FROM social_posts WHERE id = $1::uuid`, postID).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	if status != domain.PostFailed || reason == nil || *reason != "Foto tidak bisa diproses" {
		t.Fatalf("post status=%s reason=%v", status, reason)
	}
	if s, _ := f.get(bad); s != domain.MediaFailed {
		t.Fatalf("media status = %s", s)
	}
	_, purge := f.get(sibling)
	if purge == nil || purge.Sub(now.Add(30*24*time.Hour)).Abs() > time.Second {
		t.Fatalf("sibling purge_after = %v, want ~now+30d", purge)
	}
	if q, _ := f.repo.UserQuotaBytes(f.ctx, f.userID); q != 0 {
		t.Fatalf("quota after failure = %d, want 0", q)
	}
	// Failed object is immediately purgeable; sibling is not yet.
	list, err := f.repo.ListPurgeable(f.ctx, now.Add(time.Minute), 1000)
	if err != nil {
		t.Fatal(err)
	}
	var sawBad, sawSibling bool
	for _, m := range list {
		sawBad = sawBad || m.ID == bad
		sawSibling = sawSibling || m.ID == sibling
	}
	if !sawBad || sawSibling {
		t.Fatalf("purgeable bad=%v sibling=%v", sawBad, sawSibling)
	}
}

func TestMediaStaleUploads(t *testing.T) {
	f := newMediaFixture(t)
	old := f.media(domain.MediaUploading, mib, "", 0)
	fresh := f.media(domain.MediaUploading, mib, "", 0)
	attached := f.media(domain.MediaUploading, mib, f.post(domain.PostProcessing), 0)
	for _, id := range []string{old, attached} {
		if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET created_at = now() - interval '25 hours' WHERE id = $1::uuid`, id); err != nil {
			t.Fatal(err)
		}
	}
	list, err := f.repo.ListStaleUploads(f.ctx, time.Now().Add(-24*time.Hour), 1000)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, m := range list {
		seen[m.ID] = true
	}
	if !seen[old] || seen[fresh] || seen[attached] {
		t.Fatalf("stale = old:%v fresh:%v attached:%v", seen[old], seen[fresh], seen[attached])
	}
	if err := f.repo.MarkStaleDeleted(f.ctx, old); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.get(old); s != domain.MediaDeleted {
		t.Fatalf("status = %s", s)
	}
}

// The janitor lists a stale upload, then PostRepository.Create attaches it
// while the janitor is busy with remote calls: the conditional update must not
// force the row to deleted.
func TestMediaMarkStaleDeletedLosesRaceToAttach(t *testing.T) {
	f := newMediaFixture(t)
	id := f.media(domain.MediaUploading, mib, "", 0)
	if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET created_at = now() - interval '25 hours' WHERE id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	list, err := f.repo.ListStaleUploads(f.ctx, time.Now().Add(-24*time.Hour), 1000)
	if err != nil {
		t.Fatal(err)
	}
	listed := false
	for _, m := range list {
		listed = listed || m.ID == id
	}
	if !listed {
		t.Fatal("upload not listed as stale")
	}
	// Create's effect: post processing + media queued under it.
	postID := f.post(domain.PostProcessing)
	if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET status = 'queued', post_id = $2::uuid WHERE id = $1::uuid`, id, postID); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.MarkStaleDeleted(f.ctx, id); !errors.Is(err, domain.ErrMediaStateChanged) {
		t.Fatalf("MarkStaleDeleted = %v, want ErrMediaStateChanged", err)
	}
	var status, got string
	if err := f.db.QueryRow(f.ctx, `SELECT status, post_id::text FROM social_media_objects WHERE id = $1::uuid`, id).Scan(&status, &got); err != nil {
		t.Fatal(err)
	}
	if status != domain.MediaQueued || got != postID {
		t.Fatalf("row = %s/%s, want queued under %s", status, got, postID)
	}
}

func TestMediaMarkPurged(t *testing.T) {
	f := newMediaFixture(t)
	now := time.Now().UTC()
	due := f.media(domain.MediaReady, mib, "", 0)
	notDue := f.media(domain.MediaReady, mib, "", 0)
	noRetention := f.media(domain.MediaReady, mib, "", 0)
	for id, d := range map[string]time.Duration{due: -time.Minute, notDue: time.Hour} {
		if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET purge_after = $2 WHERE id = $1::uuid`, id, now.Add(d)); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.repo.MarkPurged(f.ctx, due, now); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.get(due); s != domain.MediaDeleted {
		t.Fatalf("due status = %s", s)
	}
	for _, id := range []string{notDue, noRetention} {
		if err := f.repo.MarkPurged(f.ctx, id, now); !errors.Is(err, domain.ErrMediaStateChanged) {
			t.Fatalf("MarkPurged(%s) = %v, want ErrMediaStateChanged", id, err)
		}
		if s, _ := f.get(id); s == domain.MediaDeleted {
			t.Fatalf("%s wrongly deleted", id)
		}
	}
}

func TestMediaLeaseFencing(t *testing.T) {
	f := newMediaFixture(t)
	now := time.Now().UTC()
	postID := f.post(domain.PostProcessing)
	id := f.media(domain.MediaQueued, mib, postID, 0)
	res := domain.ReadyMedia{LargeKey: "k1", ThumbKey: "k2", Width: 1, Height: 1, SizeBytes: 1}

	m1, ok, err := f.repo.ClaimNext(f.ctx, now, time.Minute)
	if err != nil || !ok || m1.ID != id {
		t.Fatalf("first claim = %+v ok=%v err=%v", m1, ok, err)
	}
	m2, ok, err := f.repo.ClaimNext(f.ctx, now.Add(10*time.Minute), time.Minute)
	if err != nil || !ok || m2.ID != id || m2.Attempts == m1.Attempts {
		t.Fatalf("reclaim = %+v ok=%v err=%v", m2, ok, err)
	}

	// Stale worker (first attempt) must not touch the object or its post.
	if err := f.repo.MarkFailed(f.ctx, id, m1.Attempts, "late", now); !errors.Is(err, domain.ErrLeaseLost) {
		t.Fatalf("stale MarkFailed err = %v, want ErrLeaseLost", err)
	}
	if s, purge := f.get(id); s != domain.MediaProcessing || purge != nil {
		t.Fatalf("after stale fail status=%s purge=%v", s, purge)
	}
	var postStatus string
	if err := f.db.QueryRow(f.ctx, `SELECT status FROM social_posts WHERE id = $1::uuid`, postID).Scan(&postStatus); err != nil || postStatus != domain.PostProcessing {
		t.Fatalf("post status after stale fail = %s, %v", postStatus, err)
	}

	published, err := f.repo.MarkReady(f.ctx, id, m2.Attempts, res)
	if err != nil || !published {
		t.Fatalf("current MarkReady published=%v err=%v", published, err)
	}
	if err := f.repo.MarkRetry(f.ctx, id, m1.Attempts, "late", now); !errors.Is(err, domain.ErrLeaseLost) {
		t.Fatalf("late MarkRetry err = %v", err)
	}
	if _, err := f.repo.MarkReady(f.ctx, id, m1.Attempts, res); !errors.Is(err, domain.ErrLeaseLost) {
		t.Fatalf("late MarkReady err = %v", err)
	}
	if s, _ := f.get(id); s != domain.MediaReady {
		t.Fatalf("final status = %s, want ready", s)
	}
}

// Media of a deleted or removed post must never be janitor-purged, even when an
// old binary left a stale purge_after on it.
func TestMediaPurgeSkipsDeletedAndRemovedPosts(t *testing.T) {
	f := newMediaFixture(t)
	now := time.Now().UTC()
	live := f.post(domain.PostPublished)
	deleted := f.post(domain.PostPublished)
	removed := f.post(domain.PostPublished)
	if _, err := f.db.Exec(f.ctx, `UPDATE social_posts SET deleted_at = now() WHERE id = $1::uuid`, deleted); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(f.ctx, `UPDATE social_posts SET moderation_state = 'removed' WHERE id = $1::uuid`, removed); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{
		"live":    f.media(domain.MediaReady, mib, live, 0),
		"deleted": f.media(domain.MediaReady, mib, deleted, 0),
		"removed": f.media(domain.MediaReady, mib, removed, 0),
	}
	for _, id := range ids {
		if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET purge_after = $2 WHERE id = $1::uuid`, id, now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	list, err := f.repo.ListPurgeable(f.ctx, now, 1000)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, m := range list {
		seen[m.ID] = true
	}
	if !seen[ids["live"]] || seen[ids["deleted"]] || seen[ids["removed"]] {
		t.Fatalf("listed live=%v deleted=%v removed=%v", seen[ids["live"]], seen[ids["deleted"]], seen[ids["removed"]])
	}
	for _, k := range []string{"deleted", "removed"} {
		if err := f.repo.MarkPurged(f.ctx, ids[k], now); !errors.Is(err, domain.ErrMediaStateChanged) {
			t.Fatalf("MarkPurged(%s) = %v, want ErrMediaStateChanged", k, err)
		}
		if s, _ := f.get(ids[k]); s == domain.MediaDeleted {
			t.Fatalf("%s media wrongly deleted", k)
		}
	}
}
