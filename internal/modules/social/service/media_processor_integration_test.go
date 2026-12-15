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
	"zyad.cloud/internal/platform/database/testutil"
)

// TestProcessorSkipsDeletedPost: the author deletes the post while its photo
// is being converted. The result is stored, but the post is never published
// and stays out of the feed.
func TestProcessorSkipsDeletedPost(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	var userID, mediaID string
	if err := db.QueryRow(ctx, `
		INSERT INTO users (name, email, status) VALUES ('Processor Test', $1, 'active') RETURNING id::text`,
		fmt.Sprintf("proc-%s@x.test", testutil.UniqueCode("proc"))).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_, _ = db.Exec(c, `DELETE FROM social_media_objects WHERE owner_user_id = $1::uuid`, userID)
		_, _ = db.Exec(c, `DELETE FROM social_posts WHERE author_user_id = $1::uuid`, userID)
		_, _ = db.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, userID)
	})
	if err := db.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&mediaID); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	src, _, _ := domain.MediaKeys(mediaID, now, "png")
	ct, size := "image/png", int64(343)
	media := repository.NewMediaRepository(db)
	posts := repository.NewPostRepository(db)
	if err := media.CreateUpload(ctx, domain.MediaObject{
		ID: mediaID, OwnerUserID: userID, SourceKey: &src, ContentType: &ct, DeclaredBytes: &size,
	}); err != nil {
		t.Fatal(err)
	}
	post, err := posts.Create(ctx, repository.CreatePostInput{AuthorID: userID, Body: "x", MediaIDs: []string{mediaID}, Now: now})
	if err != nil {
		t.Fatal(err)
	}

	objects := newFakeObjects()
	objects.objects[src] = testdataBytes(t, "small_200x100.png")
	conv := &fakeConverter{}
	conv.onConvert = func() {
		if conv.calls == 1 {
			if err := posts.SoftDelete(ctx, post.ID, userID, time.Now().UTC()); err != nil {
				t.Errorf("SoftDelete: %v", err)
			}
		}
	}
	p := NewMediaProcessor(media, objects, conv, func() time.Time { return time.Now().UTC() }, slog.New(&logRecorder{}))

	// The shared test DB may hold older queued rows; their sources are absent
	// from the fake storage, so they are only pushed back with a retry.
	var mine bool
	for i := 0; i < 50 && !mine; i++ {
		processed, err := p.RunOnce(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !processed {
			break
		}
		var status string
		if err := db.QueryRow(ctx, `SELECT status FROM social_media_objects WHERE id = $1::uuid`, mediaID).Scan(&status); err != nil {
			t.Fatal(err)
		}
		mine = status != domain.MediaQueued && status != domain.MediaProcessing
	}
	if !mine {
		t.Fatal("processor never reached the test media")
	}

	var mediaStatus, postStatus string
	var deleted, purge bool
	if err := db.QueryRow(ctx, `
		SELECT m.status, p.status, p.deleted_at IS NOT NULL, m.quarantine_state = 'pending' AND m.purge_after IS NULL
		FROM social_media_objects m JOIN social_posts p ON p.id = m.post_id WHERE m.id = $1::uuid`, mediaID).
		Scan(&mediaStatus, &postStatus, &deleted, &purge); err != nil {
		t.Fatal(err)
	}
	if mediaStatus != domain.MediaReady || postStatus != domain.PostProcessing || !deleted || !purge {
		t.Fatalf("media=%s post=%s deleted=%v purge=%v; want ready/processing/deleted/quarantine pending, no purge date",
			mediaStatus, postStatus, deleted, purge)
	}
	feed, err := posts.ListFeed(ctx, userID, domain.ScopeGlobal, nil, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range feed {
		if v.ID == post.ID {
			t.Fatal("deleted post appears in the feed")
		}
	}
}
