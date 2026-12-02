//go:build integration

package repository

import (
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

func (f *mediaFixture) qstate(id string) (state string, attempts int, next *time.Time, status string, purge *time.Time) {
	f.t.Helper()
	if err := f.db.QueryRow(f.ctx, `
		SELECT quarantine_state, quarantine_attempts, quarantine_next_at, status, purge_after
		FROM social_media_objects WHERE id = $1::uuid`, id).Scan(&state, &attempts, &next, &status, &purge); err != nil {
		f.t.Fatal(err)
	}
	return
}

// claimMine claims jobs until it finds id (the shared DB may hold other due rows).
func (f *mediaFixture) claimMine(id string, now time.Time) domain.MediaObject {
	f.t.Helper()
	for i := 0; i < 200; i++ {
		m, ok, err := f.repo.ClaimQuarantineJob(f.ctx, now, time.Minute)
		if err != nil {
			f.t.Fatal(err)
		}
		if !ok {
			break
		}
		if m.ID == id {
			return m
		}
	}
	f.t.Fatalf("job %s never claimed", id)
	return domain.MediaObject{}
}

func TestQuarantineLifecycle(t *testing.T) {
	f := newMediaFixture(t)
	now := time.Now().UTC()
	postID := f.post(domain.PostPublished)
	id := f.media(domain.MediaReady, mib, postID, 0)
	other := f.media(domain.MediaReady, mib, f.post(domain.PostPublished), 0)

	if err := f.repo.RequestQuarantine(f.ctx, postID, now); err != nil {
		t.Fatal(err)
	}
	if st, _, next, _, purge := f.qstate(id); st != domain.QuarantinePending || next == nil || purge != nil {
		t.Fatalf("after request: %s next=%v purge=%v", st, next, purge)
	}
	if st, _, _, _, _ := f.qstate(other); st != domain.QuarantineNone {
		t.Fatalf("other post media touched: %s", st)
	}
	// Idempotent: a second request changes nothing.
	if err := f.repo.RequestQuarantine(f.ctx, postID, now); err != nil {
		t.Fatal(err)
	}

	m := f.claimMine(id, now)
	tok := m.QuarantineToken
	if m.QuarantineState != domain.QuarantinePending || m.QuarantineAttempts != 1 {
		t.Fatalf("claimed %+v", m)
	}
	// Leased: not claimable again until the lease passes.
	for i := 0; i < 200; i++ {
		again, ok, err := f.repo.ClaimQuarantineJob(f.ctx, now, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		if again.ID == id {
			t.Fatal("leased job claimed twice")
		}
	}
	if err := f.repo.MarkQuarantineRetry(f.ctx, id, tok, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if st, _, next, _, _ := f.qstate(id); st != domain.QuarantinePending || !next.After(now.Add(59*time.Minute)) {
		t.Fatalf("after retry: %s next=%v", st, next)
	}
	if err := f.repo.MarkQuarantined(f.ctx, id, tok, now); err != nil {
		t.Fatal(err)
	}
	if st, att, next, _, _ := f.qstate(id); st != domain.QuarantineQuarantined || att != 0 || next != nil {
		t.Fatalf("after mark: %s attempts=%d next=%v", st, att, next)
	}

	// Restore and back.
	if err := f.repo.RequestRestore(f.ctx, postID, now); err != nil {
		t.Fatal(err)
	}
	if st, _, _, _, _ := f.qstate(id); st != domain.QuarantineRestorePending {
		t.Fatalf("restore state %s", st)
	}
	tok = f.claimMine(id, now).QuarantineToken
	if err := f.repo.MarkRestored(f.ctx, id, tok); err != nil {
		t.Fatal(err)
	}
	if st, _, _, status, _ := f.qstate(id); st != domain.QuarantineNone || status != domain.MediaReady {
		t.Fatalf("after restore: %s %s", st, status)
	}

	// Purge only from quarantined.
	if err := f.repo.RequestPurge(f.ctx, postID, now); err != nil {
		t.Fatal(err)
	}
	if st, _, _, _, _ := f.qstate(id); st != domain.QuarantineNone {
		t.Fatalf("purge must not apply to live media, got %s", st)
	}
	_ = f.repo.RequestQuarantine(f.ctx, postID, now)
	tok = f.claimMine(id, now).QuarantineToken
	_ = f.repo.MarkQuarantined(f.ctx, id, tok, now)
	if err := f.repo.RequestPurge(f.ctx, postID, now); err != nil {
		t.Fatal(err)
	}
	tok = f.claimMine(id, now).QuarantineToken
	if err := f.repo.MarkPurgedQuarantine(f.ctx, id, tok, now); err != nil {
		t.Fatal(err)
	}
	if st, _, next, status, _ := f.qstate(id); st != domain.QuarantinePurged || status != domain.MediaDeleted || next != nil {
		t.Fatalf("after purge: %s %s next=%v", st, status, next)
	}
	if err := f.repo.MarkQuarantined(f.ctx, id, tok, now); !errors.Is(err, domain.ErrMediaStateChanged) {
		t.Fatalf("MarkQuarantined on purged = %v, want ErrMediaStateChanged", err)
	}
}

func TestQuarantineRetryDelayDoesNotRescheduleMovedRow(t *testing.T) {
	f := newMediaFixture(t)
	now := time.Now().UTC()
	postID := f.post(domain.PostPublished)
	id := f.media(domain.MediaReady, mib, postID, 0)
	_ = f.repo.RequestQuarantine(f.ctx, postID, now)
	tok := f.claimMine(id, now).QuarantineToken
	_ = f.repo.MarkQuarantined(f.ctx, id, tok, now)
	if err := f.repo.MarkQuarantineRetry(f.ctx, id, tok, now.Add(time.Hour)); !errors.Is(err, domain.ErrMediaStateChanged) {
		t.Fatalf("retry on quarantined = %v, want ErrMediaStateChanged", err)
	}
}

// The janitor only purges media of failed posts; quarantined media never.
func TestListPurgeableSkipsQuarantine(t *testing.T) {
	f := newMediaFixture(t)
	now := time.Now().UTC()
	postID := f.post(domain.PostPublished)
	held := f.media(domain.MediaReady, mib, postID, 0)
	failed := f.media(domain.MediaReady, mib, f.post(domain.PostFailed), 0)
	for _, id := range []string{held, failed} {
		if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET purge_after = $2 WHERE id = $1::uuid`, id, now.Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET quarantine_state = 'quarantined' WHERE id = $1::uuid`, held); err != nil {
		t.Fatal(err)
	}
	list, err := f.repo.ListPurgeable(f.ctx, now, 5000)
	if err != nil {
		t.Fatal(err)
	}
	var gotHeld, gotFailed bool
	for _, m := range list {
		gotHeld = gotHeld || m.ID == held
		gotFailed = gotFailed || m.ID == failed
	}
	if gotHeld || !gotFailed {
		t.Fatalf("held listed=%v failed listed=%v; want false/true", gotHeld, gotFailed)
	}
	if err := f.repo.MarkPurged(f.ctx, held, now); !errors.Is(err, domain.ErrMediaStateChanged) {
		t.Fatalf("MarkPurged(quarantined) = %v, want ErrMediaStateChanged", err)
	}
}

// A photo finishing conversion after its post was deleted must not leave
// public variants: the row goes back to pending so the worker moves them.
func TestMarkReadyAfterQuarantineRequeuesMove(t *testing.T) {
	f := newMediaFixture(t)
	now := time.Now().UTC()
	postID := f.post(domain.PostProcessing)
	id := f.media(domain.MediaQueued, mib, postID, 0)
	m1, ok, err := f.repo.ClaimNext(f.ctx, now, time.Minute)
	for ok && err == nil && m1.ID != id {
		m1, ok, err = f.repo.ClaimNext(f.ctx, now, time.Minute)
	}
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if _, err := f.db.Exec(f.ctx, `UPDATE social_posts SET deleted_at = now() WHERE id = $1::uuid`, postID); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.RequestQuarantine(f.ctx, postID, now); err != nil {
		t.Fatal(err)
	}
	// Mover A claimed the row, then the processor commits its result.
	a := f.claimMine(id, now)
	if _, err := f.repo.MarkReady(f.ctx, id, m1.Attempts, domain.ReadyMedia{LargeKey: "photo/x_1080.webp", ThumbKey: "photo/x_320.webp", Width: 1, Height: 1, SizeBytes: 1}); err != nil {
		t.Fatal(err)
	}
	// A live lease is not shortened by the reset, so B cannot claim yet...
	for i := 0; i < 200; i++ {
		got, ok, err := f.repo.ClaimQuarantineJob(f.ctx, now, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		if got.ID == id {
			t.Fatal("row claimed during A's lease")
		}
	}
	// ...and once the lease passes B claims it with a new token (ABA: attempts alone would repeat).
	b := f.claimMine(id, now.Add(2*time.Minute))
	if b.QuarantineToken == a.QuarantineToken {
		t.Fatalf("token reused: %d", b.QuarantineToken)
	}
	// Stale mover A must fail; B's token works.
	if err := f.repo.MarkQuarantined(f.ctx, id, a.QuarantineToken, now); !errors.Is(err, domain.ErrMediaStateChanged) {
		t.Fatalf("stale MarkQuarantined = %v, want ErrMediaStateChanged", err)
	}
	if err := f.repo.MarkQuarantineRetry(f.ctx, id, a.QuarantineToken, now); !errors.Is(err, domain.ErrMediaStateChanged) {
		t.Fatalf("stale MarkQuarantineRetry = %v", err)
	}
	if held, _ := f.repo.QuarantineHeld(f.ctx, id, domain.QuarantinePending, a.QuarantineToken); held {
		t.Fatal("stale token reported as held")
	}
	if held, _ := f.repo.QuarantineHeld(f.ctx, id, domain.QuarantinePending, b.QuarantineToken); !held {
		t.Fatal("current token not held")
	}
	if err := f.repo.MarkQuarantined(f.ctx, id, b.QuarantineToken, now); err != nil {
		t.Fatal(err)
	}
}

// Review focus 2: while media is quarantined (any non-none state) the post
// views carry no photo, so no signed URL can be issued for it.
func TestQuarantinedMediaHasNoPhotoInPostViews(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	now := time.Now().UTC()
	postID := f.seed(author, now)
	mediaID := f.upload(author)
	if _, err := f.db.Exec(f.ctx, `
		UPDATE social_media_objects SET post_id = $2::uuid, position = 0, status = 'ready',
		  key_1080 = 'photo/q_1080.webp', key_320 = 'photo/q_320.webp', width = 1, height = 1 WHERE id = $1::uuid`, mediaID, postID); err != nil {
		t.Fatal(err)
	}
	v, err := f.repo.Get(f.ctx, postID, author)
	if err != nil || len(v.Photos) != 1 {
		t.Fatalf("before: photos=%d err=%v", len(v.Photos), err)
	}
	for _, state := range []string{"pending", "quarantined", "restore_pending", "purge_pending"} {
		if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET quarantine_state = $2 WHERE id = $1::uuid`, mediaID, state); err != nil {
			t.Fatal(err)
		}
		if v, err := f.repo.Get(f.ctx, postID, author); err != nil || len(v.Photos) != 0 {
			t.Fatalf("state %s: photos=%d err=%v; want none", state, len(v.Photos), err)
		}
	}
	if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET quarantine_state = 'none' WHERE id = $1::uuid`, mediaID); err != nil {
		t.Fatal(err)
	}
	if v, _ := f.repo.Get(f.ctx, postID, author); len(v.Photos) != 1 {
		t.Fatal("restored media must show again")
	}
}

// Fix round 1: remove -> restore -> remove again while the restore is unfinished
// must turn the media back to pending and invalidate the in-flight restore claim.
func TestRequestQuarantineTurnsAroundPendingRestore(t *testing.T) {
	f := newMediaFixture(t)
	now := time.Now().UTC()
	postID := f.post(domain.PostPublished)
	id := f.media(domain.MediaReady, mib, postID, 0)
	if err := f.repo.RequestQuarantine(f.ctx, postID, now); err != nil {
		t.Fatal(err)
	}
	tok := f.claimMine(id, now).QuarantineToken
	if err := f.repo.MarkQuarantined(f.ctx, id, tok, now); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.RequestRestore(f.ctx, postID, now); err != nil {
		t.Fatal(err)
	}
	restoreTok := f.claimMine(id, now).QuarantineToken // worker leases the restore
	_, _, leased, _, _ := f.qstate(id)

	if err := f.repo.RequestQuarantine(f.ctx, postID, now); err != nil {
		t.Fatal(err)
	}
	st, att, next, _, purge := f.qstate(id)
	if st != domain.QuarantinePending || att != 0 || purge != nil || next == nil || next.Before(*leased) {
		t.Fatalf("after re-remove: %s attempts=%d next=%v (lease %v) purge=%v", st, att, next, leased, purge)
	}
	var cur int64
	if err := f.db.QueryRow(f.ctx, `SELECT quarantine_token FROM social_media_objects WHERE id = $1::uuid`, id).Scan(&cur); err != nil {
		t.Fatal(err)
	}
	if cur <= restoreTok {
		t.Fatalf("token %d not bumped past restore claim %d", cur, restoreTok)
	}
	if err := f.repo.MarkRestored(f.ctx, id, restoreTok); !errors.Is(err, domain.ErrMediaStateChanged) {
		t.Fatalf("stale MarkRestored = %v, want ErrMediaStateChanged", err)
	}
	if held, err := f.repo.QuarantineHeld(f.ctx, id, domain.QuarantineRestorePending, restoreTok); err != nil || held {
		t.Fatalf("stale restore claim still held: %v %v", held, err)
	}
	// Other states are untouched: a quarantined row is not re-queued.
	tok = f.claimMine(id, now.Add(time.Hour)).QuarantineToken
	if err := f.repo.MarkQuarantined(f.ctx, id, tok, now); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.RequestQuarantine(f.ctx, postID, now); err != nil {
		t.Fatal(err)
	}
	if st, _, _, _, _ := f.qstate(id); st != domain.QuarantineQuarantined {
		t.Fatalf("quarantined row changed to %s", st)
	}
}
