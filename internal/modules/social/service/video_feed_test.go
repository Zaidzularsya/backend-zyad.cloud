package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"zyad.cloud/internal/modules/social/domain"
)

func (f *fakePostStore) ListReels(_ context.Context, _ string, after *domain.Cursor, limit int) ([]domain.PostView, error) {
	f.reelLimit, f.reelAfter = limit, after
	return f.reels, nil
}

func TestCreateUploadVideo(t *testing.T) {
	f := newFeedFixture()
	f.svc.limits.VideoEnabled = true
	ticket, err := f.svc.CreateUpload(context.Background(), feedUser, "video/mp4", 50<<20)
	if err != nil {
		t.Fatal(err)
	}
	if ticket.MediaID != feedMedia || len(f.media.uploads) != 1 {
		t.Fatalf("ticket=%+v uploads=%v", ticket, f.media.uploads)
	}
	if got := f.media.uploads[0].Kind; got != domain.MediaKindVideo {
		t.Fatalf("kind = %q, want video", got)
	}
	if f.pre.key != "upload/2026/11/"+feedMedia+".mp4" || f.pre.size != 50<<20 || f.pre.contentType != "video/mp4" {
		t.Fatalf("presign = %q %d %q", f.pre.key, f.pre.size, f.pre.contentType)
	}
}

func TestCreateUploadPhotoKeepsPhotoKind(t *testing.T) {
	f := newFeedFixture()
	if _, err := f.svc.CreateUpload(context.Background(), feedUser, "image/jpeg", 1<<20); err != nil {
		t.Fatal(err)
	}
	if got := f.media.uploads[0].Kind; got != domain.MediaKindPhoto {
		t.Fatalf("kind = %q, want photo", got)
	}
}

func TestCreateUploadVideoDisabled(t *testing.T) {
	f := newFeedFixture()
	_, err := f.svc.CreateUpload(context.Background(), feedUser, "video/mp4", 1<<20)
	if !errors.Is(err, domain.ErrUnsupportedMediaType) {
		t.Fatalf("err = %v, want ErrUnsupportedMediaType", err)
	}
	if len(f.media.uploads) != 0 {
		t.Fatal("no upload row when video is disabled")
	}
}

func TestCreateUploadVideoTooLarge(t *testing.T) {
	f := newFeedFixture()
	f.svc.limits.VideoEnabled = true
	if _, err := f.svc.CreateUpload(context.Background(), feedUser, "video/quicktime", domain.MaxVideoBytes+1); !errors.Is(err, domain.ErrVideoTooLarge) {
		t.Fatalf("err = %v, want ErrVideoTooLarge", err)
	}
}

func TestToDTOSplitsVideoFromPhotos(t *testing.T) {
	f := newFeedFixture()
	v := domain.PostView{Post: domain.Post{ID: feedPost, Status: domain.PostPublished}, Photos: []domain.PhotoView{{
		ID: feedMedia, Kind: domain.MediaKindVideo, Width: 720, Height: 1280, DurationMS: 20000,
		LargeKey: "video/2026/11/v.mp4", ThumbKey: "video/2026/11/v_poster.jpg",
	}}}
	dto := f.svc.toDTO(v, feedNow)
	if len(dto.Photos) != 0 {
		t.Fatalf("photos = %+v, want none", dto.Photos)
	}
	if dto.Video == nil {
		t.Fatal("video missing")
	}
	got := *dto.Video
	if got.ID != feedMedia || got.Width != 720 || got.Height != 1280 || got.DurationMS != 20000 ||
		!strings.Contains(got.URL, "v.mp4") || !strings.Contains(got.PosterURL, "v_poster.jpg") {
		t.Fatalf("video = %+v", got)
	}

	photo := domain.PostView{Post: domain.Post{ID: feedPost}, Photos: []domain.PhotoView{{ID: "p", Kind: domain.MediaKindPhoto, LargeKey: "l", ThumbKey: "t"}}}
	if dto := f.svc.toDTO(photo, feedNow); dto.Video != nil || len(dto.Photos) != 1 {
		t.Fatalf("photo post: video=%v photos=%d", dto.Video, len(dto.Photos))
	}
}

func TestReelsPagesThroughReelList(t *testing.T) {
	f := newFeedFixture()
	page, err := f.svc.Reels(context.Background(), feedUser, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if f.posts.reelLimit != defaultFeedLimit+1 || f.posts.reelAfter != nil || len(page.Items) != 0 {
		t.Fatalf("limit=%d after=%v items=%d", f.posts.reelLimit, f.posts.reelAfter, len(page.Items))
	}
	if _, err := f.svc.Reels(context.Background(), feedUser, "!!", 10); !errors.Is(err, domain.ErrCursorInvalid) {
		t.Fatalf("bad cursor err = %v", err)
	}
}

func TestCreateUploadForDMMakesDMPhoto(t *testing.T) {
	f := newFeedFixture()
	if _, err := f.svc.CreateUploadFor(context.Background(), feedUser, UploadPurposeDM, "image/png", 1<<20); err != nil {
		t.Fatal(err)
	}
	if got := f.media.uploads[0].Kind; got != domain.MediaKindDMPhoto {
		t.Fatalf("kind = %q, want dm_photo", got)
	}
}

func TestCreateUploadForDMRejectsVideo(t *testing.T) {
	f := newFeedFixture()
	f.svc.limits.VideoEnabled = true
	_, err := f.svc.CreateUploadFor(context.Background(), feedUser, UploadPurposeDM, "video/mp4", 1<<20)
	if !errors.Is(err, domain.ErrUnsupportedMediaType) || len(f.media.uploads) != 0 {
		t.Fatalf("err = %v uploads=%v, want ErrUnsupportedMediaType and no row", err, f.media.uploads)
	}
}

func TestCreateUploadForPurposes(t *testing.T) {
	f := newFeedFixture()
	if _, err := f.svc.CreateUploadFor(context.Background(), feedUser, "", "image/jpeg", 1<<20); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateUploadFor(context.Background(), feedUser, UploadPurposePost, "image/jpeg", 1<<20); err != nil {
		t.Fatal(err)
	}
	for _, u := range f.media.uploads {
		if u.Kind != domain.MediaKindPhoto {
			t.Fatalf("kind = %q, want photo", u.Kind)
		}
	}
	if _, err := f.svc.CreateUploadFor(context.Background(), feedUser, "avatar", "image/jpeg", 1<<20); !errors.Is(err, domain.ErrUploadPurposeInvalid) {
		t.Fatalf("err = %v, want ErrUploadPurposeInvalid", err)
	}
}
