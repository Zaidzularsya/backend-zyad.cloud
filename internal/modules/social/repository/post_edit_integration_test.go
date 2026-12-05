//go:build integration

package repository

import (
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

// attachedPhoto attaches a processed photo to postID at pos.
func (f *postFixture) attachedPhoto(owner, postID string, pos int) string {
	f.t.Helper()
	var id string
	if err := f.db.QueryRow(f.ctx, `
		INSERT INTO social_media_objects (owner_user_id, kind, status, post_id, position, key_1080, key_320, width, height, size_bytes)
		VALUES ($1::uuid, 'photo', 'ready', $2::uuid, $3, 'p/a.webp', 'p/b.webp', 1080, 810, 1000) RETURNING id::text`,
		owner, postID, pos).Scan(&id); err != nil {
		f.t.Fatalf("insert ready photo: %v", err)
	}
	return id
}

func (f *postFixture) mediaState(id string) (position *int, status, quarantine string) {
	f.t.Helper()
	if err := f.db.QueryRow(f.ctx, `SELECT position, status, quarantine_state FROM social_media_objects WHERE id = $1::uuid`, id).
		Scan(&position, &status, &quarantine); err != nil {
		f.t.Fatalf("media state: %v", err)
	}
	return position, status, quarantine
}

func TestEditPostReplacesBodyAndMedia(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	post := f.seed(author, time.Now().UTC().Add(-time.Hour))
	keep := f.attachedPhoto(author, post, 0)
	drop := f.attachedPhoto(author, post, 1)
	added := f.upload(author)
	now := time.Now().UTC().Truncate(time.Microsecond)

	p, err := f.repo.Edit(f.ctx, EditPostInput{PostID: post, AuthorID: author, Body: "baru", MediaIDs: []string{added, keep}, Now: now})
	if err != nil {
		t.Fatalf("Edit: %v", err)
	}
	if p.Body != "baru" || p.Status != domain.PostPublished || p.EditedAt == nil || !p.EditedAt.Equal(now) {
		t.Fatalf("post = %+v", p)
	}
	if pos, status, _ := f.mediaState(added); pos == nil || *pos != 0 || status != domain.MediaQueued {
		t.Fatalf("added: pos %v status %s", pos, status)
	}
	if pos, _, q := f.mediaState(keep); pos == nil || *pos != 1 || q != "none" {
		t.Fatalf("kept: pos %v quarantine %s", pos, q)
	}
	if pos, _, q := f.mediaState(drop); pos != nil || q != "pending" {
		t.Fatalf("dropped: pos %v quarantine %s, want NULL/pending", pos, q)
	}
	revs, err := f.repo.ListRevisions(f.ctx, post)
	if err != nil || len(revs) != 1 {
		t.Fatalf("revisions = %v, err %v", revs, err)
	}
	if revs[0].Revision != 1 || revs[0].Body != "seed" || len(revs[0].MediaIDs) != 2 || revs[0].MediaIDs[0] != keep || revs[0].MediaIDs[1] != drop {
		t.Fatalf("revision = %+v", revs[0])
	}
	// The detail shows only the kept ready photo until the new one is processed.
	v, err := f.repo.Get(f.ctx, post, author)
	if err != nil || len(v.Photos) != 1 || v.Photos[0].ID != keep || v.EditedAt == nil {
		t.Fatalf("view photos = %+v edited %v err %v", v.Photos, v.EditedAt, err)
	}
}

func TestEditPostRules(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	other := f.user("active")
	post := f.seed(author, time.Now().UTC())
	now := time.Now().UTC()

	if _, err := f.repo.Edit(f.ctx, EditPostInput{PostID: post, AuthorID: other, Body: "x", MediaIDs: []string{}, Now: now}); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("other author err = %v", err)
	}
	foreign := f.upload(other)
	if _, err := f.repo.Edit(f.ctx, EditPostInput{PostID: post, AuthorID: author, Body: "x", MediaIDs: []string{foreign}, Now: now}); !errors.Is(err, domain.ErrMediaInvalid) {
		t.Fatalf("foreign media err = %v", err)
	}
	expired := errors.New("window")
	if _, err := f.repo.Edit(f.ctx, EditPostInput{PostID: post, AuthorID: author, Body: "x", MediaIDs: []string{}, Now: now,
		Allow: func(domain.Post) error { return expired }}); !errors.Is(err, expired) {
		t.Fatalf("allow err = %v", err)
	}
	var count int
	if err := f.db.QueryRow(f.ctx, `SELECT count(*) FROM social_post_revisions WHERE post_id = $1::uuid`, post).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed edits must leave no revision: %d %v", count, err)
	}
	if _, err := f.db.Exec(f.ctx, `UPDATE social_posts SET moderation_state = 'removed' WHERE id = $1::uuid`, post); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.Edit(f.ctx, EditPostInput{PostID: post, AuthorID: author, Body: "x", MediaIDs: []string{}, Now: now}); !errors.Is(err, domain.ErrPostNotEditable) {
		t.Fatalf("removed post err = %v", err)
	}
}

func TestEditPostSecondEditNumbersRevisions(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	post := f.seed(author, time.Now().UTC())
	for i, body := range []string{"satu", "dua"} {
		if _, err := f.repo.Edit(f.ctx, EditPostInput{PostID: post, AuthorID: author, Body: body, MediaIDs: []string{}, Now: time.Now().UTC()}); err != nil {
			t.Fatalf("edit %d: %v", i, err)
		}
	}
	revs, err := f.repo.ListRevisions(f.ctx, post)
	if err != nil || len(revs) != 2 || revs[0].Body != "seed" || revs[1].Body != "satu" || revs[1].Revision != 2 {
		t.Fatalf("revisions = %+v err %v", revs, err)
	}
}

func TestMarkFailedOnEditedPublishedPostKeepsPost(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	post := f.seed(author, time.Now().UTC())
	live := f.attachedPhoto(author, post, 0)
	added := f.upload(author)
	if _, err := f.repo.Edit(f.ctx, EditPostInput{PostID: post, AuthorID: author, Body: "x", MediaIDs: []string{live, added}, Now: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	m, ok, err := f.media.ClaimNext(f.ctx, time.Now().UTC(), time.Minute)
	if err != nil || !ok || m.ID != added {
		t.Fatalf("claim = %v %v %v", m.ID, ok, err)
	}
	if err := f.media.MarkFailed(f.ctx, added, m.Attempts, "corrupt", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var status string
	var livePurge *time.Time
	if err := f.db.QueryRow(f.ctx, `SELECT p.status, m.purge_after FROM social_posts p JOIN social_media_objects m ON m.id = $2::uuid WHERE p.id = $1::uuid`,
		post, live).Scan(&status, &livePurge); err != nil {
		t.Fatal(err)
	}
	if status != domain.PostPublished || livePurge != nil {
		t.Fatalf("post status %s, live photo purge_after %v; want published / nil", status, livePurge)
	}
}

func TestRestoreSkipsMediaDroppedByEdit(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	post := f.seed(author, time.Now().UTC())
	keep := f.attachedPhoto(author, post, 0)
	drop := f.attachedPhoto(author, post, 1)
	now := time.Now().UTC()
	if _, err := f.repo.Edit(f.ctx, EditPostInput{PostID: post, AuthorID: author, Body: "x", MediaIDs: []string{keep}, Now: now}); err != nil {
		t.Fatal(err)
	}
	if err := requestQuarantine(f.ctx, f.db, post, now); err != nil {
		t.Fatal(err)
	}
	if err := requestRestore(f.ctx, f.db, post, now); err != nil {
		t.Fatal(err)
	}
	if _, _, q := f.mediaState(keep); q != "restore_pending" {
		t.Fatalf("kept photo quarantine = %s, want restore_pending", q)
	}
	if _, _, q := f.mediaState(drop); q != "pending" {
		t.Fatalf("dropped photo quarantine = %s, want pending", q)
	}
}

func TestPlatformSettingsEditWindowAudited(t *testing.T) {
	f := newPostFixture(t)
	actor := f.user("active")
	repo := NewPlatformSettingsRepository(f.db)
	before, err := repo.Get(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.db.Exec(f.ctx, `UPDATE social_platform_settings SET post_edit_window_minutes = $1, updated_by = NULL`, before.PostEditWindowMinutes)
		_, _ = f.db.Exec(f.ctx, `DELETE FROM audit_logs WHERE actor_user_id = $1::uuid`, actor)
	})
	s, err := repo.SetEditWindow(f.ctx, 15, actor, time.Now().UTC())
	if err != nil || s.PostEditWindowMinutes != 15 || s.UpdatedBy == nil || *s.UpdatedBy != actor {
		t.Fatalf("set = %+v err %v", s, err)
	}
	got, err := repo.Get(f.ctx)
	if err != nil || got.PostEditWindowMinutes != 15 {
		t.Fatalf("get = %+v err %v", got, err)
	}
	var to int
	if err := f.db.QueryRow(f.ctx, `SELECT (metadata->>'to')::int FROM audit_logs WHERE actor_user_id = $1::uuid AND event = $2`,
		actor, domain.AuditPlatformSettingsChanged).Scan(&to); err != nil || to != 15 {
		t.Fatalf("audit to = %d err %v", to, err)
	}
	if _, err := f.db.Exec(f.ctx, `UPDATE social_platform_settings SET post_edit_window_minutes = -1`); err == nil {
		t.Fatal("negative window must violate the check constraint")
	}
}
