//go:build integration

package repository

import (
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

// dmPhoto inserts a DM photo of the fixture user with the given status.
func (f *mediaFixture) dmPhoto(status string) string {
	f.t.Helper()
	var id string
	if err := f.db.QueryRow(f.ctx, `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	ct, src, size := "image/jpeg", "upload/2026/12/"+id+".jpg", mib
	if err := f.repo.CreateUpload(f.ctx, domain.MediaObject{
		ID: id, OwnerUserID: f.userID, Kind: domain.MediaKindDMPhoto, Status: status,
		SourceKey: &src, ContentType: &ct, DeclaredBytes: &size,
	}); err != nil {
		f.t.Fatalf("CreateUpload: %v", err)
	}
	if status == domain.MediaReady {
		if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET key_1080 = 'photo/a_1080.webp', key_320 = 'photo/a_320.webp',
			width = 1080, height = 720 WHERE id = $1::uuid`, id); err != nil {
			f.t.Fatal(err)
		}
	}
	return id
}

// referenceInDM attaches mediaID to a message of a fresh conversation between
// the fixture user and a second user.
func (f *mediaFixture) referenceInDM(mediaID string) {
	f.t.Helper()
	var other, conv string
	if err := f.db.QueryRow(f.ctx, `INSERT INTO users (name, email, status) VALUES ('DM Peer', $1, 'active') RETURNING id::text`,
		"dmpeer-"+mediaID+"@x.test").Scan(&other); err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _, _ = f.db.Exec(f.ctx, `DELETE FROM users WHERE id = $1::uuid`, other) })
	low, high := f.userID, other
	if low > high {
		low, high = high, low
	}
	if err := f.db.QueryRow(f.ctx, `INSERT INTO dm_conversations (user_low_id, user_high_id) VALUES ($1::uuid, $2::uuid) RETURNING id::text`,
		low, high).Scan(&conv); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.db.Exec(f.ctx, `INSERT INTO dm_messages (conversation_id, sender_user_id, media_id, client_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, gen_random_uuid())`, conv, f.userID, mediaID); err != nil {
		f.t.Fatal(err)
	}
}

func TestDMPhotoQueueClaimAndReadyWithoutPost(t *testing.T) {
	f := newMediaFixture(t)
	id := f.dmPhoto(domain.MediaUploading)
	other := f.dmPhoto(domain.MediaUploading)

	// Only the owner can queue; a photo upload is not a DM photo.
	if _, err := f.repo.QueueDMPhoto(f.ctx, id, "99999999-9999-4999-8999-999999999999"); !errors.Is(err, domain.ErrMediaNotFound) {
		t.Fatalf("other owner = %v", err)
	}
	post := f.media(domain.MediaUploading, mib, "", 0)
	if _, err := f.repo.QueueDMPhoto(f.ctx, post, f.userID); !errors.Is(err, domain.ErrMediaNotFound) {
		t.Fatalf("post photo = %v", err)
	}
	for i := 0; i < 2; i++ {
		m, err := f.repo.QueueDMPhoto(f.ctx, id, f.userID)
		if err != nil || m.Status != domain.MediaQueued {
			t.Fatalf("queue #%d = %+v %v", i, m, err)
		}
	}

	// The photo processor claims queued DM photos although they have no post;
	// a DM photo still uploading is not claimed.
	now := time.Now().UTC().Add(time.Hour)
	claimedID := ""
	for {
		m, ok, err := f.repo.ClaimNext(f.ctx, now, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		if m.ID == other {
			t.Fatal("uploading DM photo was claimed")
		}
		if m.ID == id {
			claimedID = m.ID
			if published, err := f.repo.MarkReady(f.ctx, m.ID, m.Attempts, domain.ReadyMedia{
				LargeKey: "photo/l.webp", ThumbKey: "photo/t.webp", Width: 640, Height: 480, SizeBytes: 10,
			}); err != nil || published {
				t.Fatalf("MarkReady = %v %v", published, err)
			}
			break
		}
	}
	if claimedID != id {
		t.Fatal("queued DM photo was not claimed")
	}
	got, err := f.repo.DMPhotosByIDs(f.ctx, []string{id, post, other})
	if err != nil || len(got) != 2 {
		t.Fatalf("DMPhotosByIDs = %+v %v", got, err)
	}
	for _, m := range got {
		if m.ID == id && (m.Status != domain.MediaReady || m.Width == nil || *m.Width != 640) {
			t.Fatalf("ready DM photo = %+v", m)
		}
	}
}

func TestPostCannotAttachDMPhoto(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	var id string
	if err := f.db.QueryRow(f.ctx, `INSERT INTO social_media_objects (owner_user_id, kind, status) VALUES ($1::uuid, 'dm_photo', 'uploading') RETURNING id::text`,
		author).Scan(&id); err != nil {
		t.Fatal(err)
	}
	_, err := f.repo.Create(f.ctx, CreatePostInput{AuthorID: author, Body: "x", MediaIDs: []string{id}, Now: time.Now().UTC()})
	if !errors.Is(err, domain.ErrMediaInvalid) {
		t.Fatalf("Create with DM photo = %v, want ErrMediaInvalid", err)
	}
}

func TestJanitorSparesReferencedDMPhotos(t *testing.T) {
	f := newMediaFixture(t)
	unsent := f.dmPhoto(domain.MediaReady)
	sent := f.dmPhoto(domain.MediaReady)
	f.referenceInDM(sent)
	failedSent := f.dmPhoto(domain.MediaReady)
	f.referenceInDM(failedSent)
	if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET created_at = now() - interval '25 hours' WHERE id = ANY($1::uuid[])`,
		[]string{unsent, sent, failedSent}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(f.ctx, `UPDATE social_media_objects SET purge_after = now() - interval '1 hour' WHERE id = $1::uuid`, failedSent); err != nil {
		t.Fatal(err)
	}

	stale, err := f.repo.ListStaleUploads(f.ctx, time.Now().Add(-24*time.Hour), 1000)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, m := range stale {
		seen[m.ID] = true
	}
	if !seen[unsent] || seen[sent] || seen[failedSent] {
		t.Fatalf("stale unsent:%v sent:%v", seen[unsent], seen[sent])
	}
	purgeable, err := f.repo.ListPurgeable(f.ctx, time.Now(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range purgeable {
		if m.ID == failedSent || m.ID == sent {
			t.Fatalf("referenced DM photo listed for purge: %s", m.ID)
		}
	}
	if err := f.repo.MarkStaleDeleted(f.ctx, sent); !errors.Is(err, domain.ErrMediaStateChanged) {
		t.Fatalf("MarkStaleDeleted referenced = %v", err)
	}
	if err := f.repo.MarkPurged(f.ctx, failedSent, time.Now()); !errors.Is(err, domain.ErrMediaStateChanged) {
		t.Fatalf("MarkPurged referenced = %v", err)
	}
	if err := f.repo.MarkStaleDeleted(f.ctx, unsent); err != nil {
		t.Fatalf("MarkStaleDeleted unsent = %v", err)
	}
}

func TestIsBlockedEitherWay(t *testing.T) {
	f := newPostFixture(t)
	a, b, c := f.user("active"), f.user("active"), f.user("active")
	r := NewRelationRepository(f.db)
	if err := r.Block(f.ctx, b, a, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	for _, p := range [][2]string{{a, b}, {b, a}} {
		if blocked, err := r.IsBlockedEitherWay(f.ctx, p[0], p[1]); err != nil || !blocked {
			t.Fatalf("%v = %v %v", p, blocked, err)
		}
	}
	if blocked, err := r.IsBlockedEitherWay(f.ctx, a, c); err != nil || blocked {
		t.Fatalf("a,c = %v %v", blocked, err)
	}
}
