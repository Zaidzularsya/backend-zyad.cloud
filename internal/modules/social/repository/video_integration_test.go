//go:build integration

package repository

import (
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

// videoUpload creates an unattached video upload owned by owner.
func (f *postFixture) videoUpload(owner string) string {
	f.t.Helper()
	var id string
	if err := f.db.QueryRow(f.ctx, `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	ct, src, size := "video/mp4", "upload/2026/12/"+id+".mp4", int64(20<<20)
	if err := f.media.CreateUpload(f.ctx, domain.MediaObject{
		ID: id, OwnerUserID: owner, Kind: domain.MediaKindVideo, SourceKey: &src, ContentType: &ct, DeclaredBytes: &size,
	}); err != nil {
		f.t.Fatalf("CreateUpload video: %v", err)
	}
	return id
}

// readyVideo attaches a processed video of the given size and duration to postID.
func (f *postFixture) readyVideo(owner, postID string, w, h, ms int) string {
	f.t.Helper()
	var id string
	if err := f.db.QueryRow(f.ctx, `
		INSERT INTO social_media_objects (owner_user_id, kind, status, post_id, position, key_1080, key_320, width, height, duration_ms, size_bytes)
		VALUES ($1::uuid, 'video', 'ready', $2::uuid, 0, 'video/2026/12/v.mp4', 'video/2026/12/v_poster.jpg', $3, $4, $5, 1000)
		RETURNING id::text`, owner, postID, w, h, ms).Scan(&id); err != nil {
		f.t.Fatalf("insert ready video: %v", err)
	}
	return id
}

func TestCreatePostVideoMixRules(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	now := time.Now().UTC()

	_, err := f.repo.Create(f.ctx, CreatePostInput{AuthorID: author, Body: "x", MediaIDs: []string{f.videoUpload(author), f.upload(author)}, Now: now})
	if !errors.Is(err, domain.ErrMediaMixNotAllowed) {
		t.Fatalf("video + photo err = %v", err)
	}
	_, err = f.repo.Create(f.ctx, CreatePostInput{AuthorID: author, Body: "x", MediaIDs: []string{f.videoUpload(author), f.videoUpload(author)}, Now: now})
	if !errors.Is(err, domain.ErrMediaMixNotAllowed) {
		t.Fatalf("two videos err = %v", err)
	}
	video := f.videoUpload(author)
	p, err := f.repo.Create(f.ctx, CreatePostInput{AuthorID: author, Body: "x", MediaIDs: []string{video}, Now: now})
	if err != nil || p.Status != domain.PostProcessing {
		t.Fatalf("single video: %+v %v", p, err)
	}
	// The rejected attempts rolled back: their uploads are still unattached.
	var attached int
	if err := f.db.QueryRow(f.ctx, `SELECT count(*) FROM social_media_objects WHERE owner_user_id = $1::uuid AND post_id IS NOT NULL`, author).Scan(&attached); err != nil || attached != 1 {
		t.Fatalf("attached = %d err %v", attached, err)
	}
}

func TestEditPostCannotMixVideoAndPhotos(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	post := f.seed(author, time.Now().UTC())
	photo := f.attachedPhoto(author, post, 0)
	_, err := f.repo.Edit(f.ctx, EditPostInput{PostID: post, AuthorID: author, Body: "x", MediaIDs: []string{photo, f.videoUpload(author)}, Now: time.Now().UTC()})
	if !errors.Is(err, domain.ErrMediaMixNotAllowed) {
		t.Fatalf("err = %v", err)
	}
	// Replacing the photo by a video is allowed.
	if _, err := f.repo.Edit(f.ctx, EditPostInput{PostID: post, AuthorID: author, Body: "x", MediaIDs: []string{f.videoUpload(author)}, Now: time.Now().UTC()}); err != nil {
		t.Fatalf("swap to video: %v", err)
	}
}

func TestClaimNextKindKeepsPhotosAndVideosApart(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	video := f.videoUpload(author)
	if _, err := f.repo.Create(f.ctx, CreatePostInput{AuthorID: author, Body: "v", MediaIDs: []string{video}, Now: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	photo := f.upload(author)
	if _, err := f.repo.Create(f.ctx, CreatePostInput{AuthorID: author, Body: "p", MediaIDs: []string{photo}, Now: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(time.Second)
	m, ok, err := f.media.ClaimNext(f.ctx, now, time.Minute)
	if err != nil || !ok || m.ID != photo {
		t.Fatalf("photo claim = %v %v %v", m.ID, ok, err)
	}
	m, ok, err = f.media.ClaimNextKind(f.ctx, domain.MediaKindVideo, now, 15*time.Minute)
	if err != nil || !ok || m.ID != video || m.Kind != domain.MediaKindVideo {
		t.Fatalf("video claim = %+v %v %v", m, ok, err)
	}
	dur := 20000
	if _, err := f.media.MarkReady(f.ctx, video, m.Attempts, domain.ReadyMedia{LargeKey: "video/a.mp4", ThumbKey: "video/a_poster.jpg",
		Width: 720, Height: 1280, SizeBytes: 5000, DurationMS: &dur}); err != nil {
		t.Fatal(err)
	}
	var got *int
	if err := f.db.QueryRow(f.ctx, `SELECT duration_ms FROM social_media_objects WHERE id = $1::uuid`, video).Scan(&got); err != nil || got == nil || *got != 20000 {
		t.Fatalf("duration = %v err %v", got, err)
	}
}

func TestMarkFailedVideoUsesVideoReason(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	video := f.videoUpload(author)
	p, err := f.repo.Create(f.ctx, CreatePostInput{AuthorID: author, Body: "v", MediaIDs: []string{video}, Now: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	m, ok, err := f.media.ClaimNextKind(f.ctx, domain.MediaKindVideo, time.Now().UTC().Add(time.Second), time.Minute)
	if err != nil || !ok || m.ID != video {
		t.Fatalf("claim = %v %v %v", m.ID, ok, err)
	}
	if err := f.media.MarkFailed(f.ctx, video, m.Attempts, "duration out of range", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var status, reason string
	if err := f.db.QueryRow(f.ctx, `SELECT status, failure_reason FROM social_posts WHERE id = $1::uuid`, p.ID).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	if status != domain.PostFailed || reason != VideoFailureReason {
		t.Fatalf("status=%s reason=%q", status, reason)
	}
}

func TestListReelsOnlyVerticalShortVideos(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	viewer := f.user("active")
	base := time.Now().UTC().Add(-time.Hour)
	reel := f.seed(author, base.Add(3*time.Minute))
	f.readyVideo(author, reel, 720, 1280, 20000)
	wide := f.seed(author, base.Add(2*time.Minute))
	f.readyVideo(author, wide, 1280, 720, 20000)
	long := f.seed(author, base.Add(time.Minute))
	f.readyVideo(author, long, 720, 1280, 240000)
	photoPost := f.seed(author, base)
	f.attachedPhoto(author, photoPost, 0)

	views, err := f.repo.ListReels(f.ctx, viewer, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, v := range views {
		ids[v.ID] = true
	}
	if !ids[reel] || ids[wide] || ids[long] || ids[photoPost] {
		t.Fatalf("reels = %v (reel=%s)", ids, reel)
	}
	for _, v := range views {
		if v.ID == reel && (len(v.Photos) != 1 || v.Photos[0].Kind != domain.MediaKindVideo || v.Photos[0].DurationMS != 20000) {
			t.Fatalf("reel media = %+v", v.Photos)
		}
	}
}
