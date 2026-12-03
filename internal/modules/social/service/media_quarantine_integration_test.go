//go:build integration

package service

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/repository"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/database/testutil"
)

type quarantineEnv struct {
	t      *testing.T
	db     *database.Pool
	ctx    context.Context
	media  *repository.MediaRepository
	userID string
}

func newQuarantineEnv(t *testing.T) *quarantineEnv {
	t.Helper()
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	e := &quarantineEnv{t: t, db: db, ctx: ctx, media: repository.NewMediaRepository(db)}
	if err := db.QueryRow(ctx, `INSERT INTO users (name, email, status) VALUES ('Quarantine Test', $1, 'active') RETURNING id::text`,
		fmt.Sprintf("qt-%s@x.test", testutil.UniqueCode("qt"))).Scan(&e.userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_, _ = db.Exec(c, `DELETE FROM social_media_objects WHERE owner_user_id = $1::uuid`, e.userID)
		_, _ = db.Exec(c, `DELETE FROM social_posts WHERE author_user_id = $1::uuid`, e.userID)
		_, _ = db.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, e.userID)
	})
	return e
}

func (e *quarantineEnv) post(status string, deleted bool) string {
	e.t.Helper()
	var id string
	if err := e.db.QueryRow(e.ctx, `
		INSERT INTO social_posts (author_user_id, body, status, deleted_at)
		VALUES ($1::uuid, 'x', $2, CASE WHEN $3 THEN now() END) RETURNING id::text`, e.userID, status, deleted).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// mediaWithKeys inserts a ready photo under postID whose keys are the derived
// ones, and puts both variants in objects.
func (e *quarantineEnv) mediaWithKeys(postID string, status string, objects *fakeObjects) (id, large, thumb string) {
	e.t.Helper()
	if err := e.db.QueryRow(e.ctx, `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	src := "upload/2026/11/" + id + ".jpg"
	ct, size := "image/jpeg", int64(1000)
	if err := e.media.CreateUpload(e.ctx, domain.MediaObject{ID: id, OwnerUserID: e.userID, SourceKey: &src, ContentType: &ct, DeclaredBytes: &size}); err != nil {
		e.t.Fatal(err)
	}
	large, thumb = "photo/2026/11/"+id+"_1080.webp", "photo/2026/11/"+id+"_320.webp"
	if _, err := e.db.Exec(e.ctx, `
		UPDATE social_media_objects SET post_id = $2::uuid, position = 0, status = $3, key_1080 = $4, key_320 = $5 WHERE id = $1::uuid`,
		id, postID, status, large, thumb); err != nil {
		e.t.Fatal(err)
	}
	objects.objects[large], objects.objects[thumb] = []byte("L"), []byte("T")
	return
}

func (e *quarantineEnv) state(id string) string {
	var s string
	if err := e.db.QueryRow(e.ctx, `SELECT quarantine_state FROM social_media_objects WHERE id = $1::uuid`, id).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	return s
}

// drain runs the quarantiner until the row reaches want (other rows of the shared DB may be due first).
func (e *quarantineEnv) drain(q *MediaQuarantiner, id, want string) {
	e.t.Helper()
	for i := 0; i < 300 && e.state(id) != want; i++ {
		handled, err := q.RunOnce(e.ctx)
		if err != nil {
			e.t.Fatal(err)
		}
		if !handled {
			break
		}
	}
	if got := e.state(id); got != want {
		e.t.Fatalf("state = %s, want %s", got, want)
	}
}

// Review Critical 1: a restore requested while a quarantine move is in flight
// must never leave a key without a copy, and the superseded worker must abort
// at its pre-delete token check.
func TestRestoreDuringInFlightMoveKeepsOneCopy(t *testing.T) {
	e := newQuarantineEnv(t)
	objects := newFakeObjects()
	postID := e.post(domain.PostPublished, true)
	id, large, thumb := e.mediaWithKeys(postID, domain.MediaReady, objects)
	now := time.Now().UTC()
	if err := e.media.RequestQuarantine(e.ctx, postID, now); err != nil {
		t.Fatal(err)
	}

	restored := false
	objects.onCopy = func(src, dst string) {
		if !restored && dst == QuarantineKey(large) { // worker A copied; now the moderator restores
			restored = true
			if err := e.media.RequestRestore(e.ctx, postID, time.Now().UTC()); err != nil {
				t.Errorf("RequestRestore: %v", err)
			}
		}
	}
	a := NewMediaQuarantiner(e.media, objects, time.Now, slog.New(&logRecorder{}))
	e.drain(a, id, domain.QuarantineRestorePending)
	for _, k := range []string{large, thumb} {
		if !has(objects, k) && !has(objects, QuarantineKey(k)) {
			t.Fatalf("key %s lost: no copy left", k)
		}
	}
	if !has(objects, large) || !has(objects, QuarantineKey(large)) {
		t.Fatal("superseded worker must abort before deleting the original")
	}

	// The restore job is not claimable while A's lease is live.
	for i := 0; i < 200; i++ {
		got, ok, err := e.media.ClaimQuarantineJob(e.ctx, now.Add(time.Minute), time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		if got.ID == id {
			t.Fatal("restore claimed during the original lease")
		}
	}

	// After the lease the restore completes; the originals are back, quarantine empty.
	later := NewMediaQuarantiner(e.media, objects, func() time.Time { return now.Add(10 * time.Minute) }, slog.New(&logRecorder{}))
	e.drain(later, id, domain.QuarantineNone)
	for _, k := range []string{large, thumb} {
		if !has(objects, k) || has(objects, QuarantineKey(k)) {
			t.Fatalf("key %s not restored (orig=%v q=%v)", k, has(objects, k), has(objects, QuarantineKey(k)))
		}
	}
}

// The janitor keeps cleaning abandoned uploads and failed-post media but never
// touches media of deleted posts.
func TestJanitorNoLongerPurgesDeletedPosts(t *testing.T) {
	e := newQuarantineEnv(t)
	objects := newFakeObjects()
	now := time.Now().UTC()

	deletedPost := e.post(domain.PostPublished, false)
	kept, keptLarge, keptThumb := e.mediaWithKeys(deletedPost, domain.MediaReady, objects)
	posts := repository.NewPostRepository(e.db)
	if err := posts.SoftDelete(e.ctx, deletedPost, e.userID, now); err != nil {
		t.Fatal(err)
	}

	failedPost := e.post(domain.PostFailed, false)
	failed, failedLarge, _ := e.mediaWithKeys(failedPost, domain.MediaReady, objects)
	if _, err := e.db.Exec(e.ctx, `UPDATE social_media_objects SET purge_after = $2 WHERE id = $1::uuid`, failed, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}

	stale, staleLarge, _ := e.mediaWithKeys(e.post(domain.PostPublished, false), domain.MediaUploading, objects)
	if _, err := e.db.Exec(e.ctx, `UPDATE social_media_objects SET post_id = NULL, position = NULL, created_at = now() - interval '30 hours' WHERE id = $1::uuid`, stale); err != nil {
		t.Fatal(err)
	}

	j := NewMediaJanitor(e.media, objects, time.Now, slog.New(&logRecorder{}))
	if err := j.RunOnce(e.ctx); err != nil {
		t.Fatal(err)
	}

	var status string
	var purge *time.Time
	if err := e.db.QueryRow(e.ctx, `SELECT status, purge_after FROM social_media_objects WHERE id = $1::uuid`, kept).Scan(&status, &purge); err != nil {
		t.Fatal(err)
	}
	if status != domain.MediaReady || purge != nil || e.state(kept) != domain.QuarantinePending {
		t.Fatalf("deleted post media: status=%s purge=%v state=%s; want ready/nil/pending", status, purge, e.state(kept))
	}
	if !has(objects, keptLarge) || !has(objects, keptThumb) {
		t.Fatal("janitor deleted objects of a deleted post")
	}
	for _, c := range []struct{ id, key, what string }{{failed, failedLarge, "failed-post media"}, {stale, staleLarge, "stale upload"}} {
		if err := e.db.QueryRow(e.ctx, `SELECT status FROM social_media_objects WHERE id = $1::uuid`, c.id).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status != domain.MediaDeleted || has(objects, c.key) {
			t.Fatalf("%s not purged: status=%s objectPresent=%v", c.what, status, has(objects, c.key))
		}
	}
}

// Fix round 1: a re-remove arriving while a restore worker is mid-move must
// leave a copy of every key and end quarantined with no public originals.
func TestReRemoveDuringInFlightRestoreEndsQuarantined(t *testing.T) {
	e := newQuarantineEnv(t)
	objects := newFakeObjects()
	postID := e.post(domain.PostPublished, true)
	id, large, thumb := e.mediaWithKeys(postID, domain.MediaReady, objects)
	now := time.Now().UTC()
	if err := e.media.RequestQuarantine(e.ctx, postID, now); err != nil {
		t.Fatal(err)
	}
	e.drain(NewMediaQuarantiner(e.media, objects, time.Now, slog.New(&logRecorder{})), id, domain.QuarantineQuarantined)
	if err := e.media.RequestRestore(e.ctx, postID, now); err != nil {
		t.Fatal(err)
	}

	removed := false
	objects.onCopy = func(src, dst string) {
		if !removed && dst == large { // restore worker copied quarantine -> original; now the moderator removes again
			removed = true
			if err := e.media.RequestQuarantine(e.ctx, postID, time.Now().UTC()); err != nil {
				t.Errorf("RequestQuarantine: %v", err)
			}
		}
	}
	a := NewMediaQuarantiner(e.media, objects, time.Now, slog.New(&logRecorder{}))
	e.drain(a, id, domain.QuarantinePending)
	for _, k := range []string{large, thumb} {
		if !has(objects, k) && !has(objects, QuarantineKey(k)) {
			t.Fatalf("key %s lost: no copy left", k)
		}
	}
	if !has(objects, QuarantineKey(large)) {
		t.Fatal("superseded restore worker deleted the quarantine copy")
	}

	objects.onCopy = nil
	later := NewMediaQuarantiner(e.media, objects, func() time.Time { return now.Add(10 * time.Minute) }, slog.New(&logRecorder{}))
	e.drain(later, id, domain.QuarantineQuarantined)
	for _, k := range []string{large, thumb} {
		if has(objects, k) || !has(objects, QuarantineKey(k)) {
			t.Fatalf("key %s not quarantined (orig=%v q=%v)", k, has(objects, k), has(objects, QuarantineKey(k)))
		}
	}
}
