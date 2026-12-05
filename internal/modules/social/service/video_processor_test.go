package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

const vMedia = "55555555-5555-4555-8555-555555555555"

var vSource = "upload/2026/11/" + vMedia + ".mp4"

type fakeTranscoder struct {
	calls int
	err   error
}

func (c *fakeTranscoder) Transcode(_ context.Context, srcPath, outDir string) (TranscodedVideo, error) {
	c.calls++
	if c.err != nil {
		return TranscodedVideo{}, c.err
	}
	if _, err := os.Stat(srcPath); err != nil {
		return TranscodedVideo{}, fmt.Errorf("source not staged: %w", err)
	}
	video, poster := filepath.Join(outDir, "video.mp4"), filepath.Join(outDir, "poster.jpg")
	if err := os.WriteFile(video, []byte("\x00\x00\x00\x18ftypisomvideo-bytes"), 0o600); err != nil {
		return TranscodedVideo{}, err
	}
	if err := os.WriteFile(poster, []byte("\xFF\xD8\xFFposter"), 0o600); err != nil {
		return TranscodedVideo{}, err
	}
	return TranscodedVideo{VideoPath: video, PosterPath: poster, Width: 720, Height: 1280, DurationMS: 20000}, nil
}

func videoFixture(t *testing.T, body []byte) (*MediaProcessor, *fakeQueue, *fakeObjects, *fakeTranscoder) {
	t.Helper()
	post := feedPost
	src := vSource
	q := &fakeQueue{published: true, items: []domain.MediaObject{{
		ID: vMedia, Kind: domain.MediaKindVideo, Status: domain.MediaProcessing, SourceKey: &src, PostID: &post, Attempts: 1,
		CreatedAt: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC),
	}}}
	objs := newFakeObjects()
	objs.objects[vSource] = body
	tr := &fakeTranscoder{}
	p := NewVideoProcessor(q, objs, tr, func() time.Time { return feedNow }, nil)
	return p, q, objs, tr
}

func TestVideoProcessorClaimsVideosOnLongLease(t *testing.T) {
	p, q, _, _ := videoFixture(t, []byte("\x00\x00\x00\x20ftypisom...."))
	if _, err := p.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(q.claimKinds) != 1 || q.claimKinds[0] != domain.MediaKindVideo || q.leases[0] != videoLease {
		t.Fatalf("claims = %v leases = %v", q.claimKinds, q.leases)
	}
	photo := NewMediaProcessor(&fakeQueue{}, newFakeObjects(), &fakeConverter{}, time.Now, nil)
	pq := photo.queue.(*fakeQueue)
	if _, err := photo.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if pq.claimKinds[0] != domain.MediaKindPhoto || pq.leases[0] != mediaLease {
		t.Fatalf("photo claims = %v leases = %v", pq.claimKinds, pq.leases)
	}
}

func TestVideoProcessorStoresMP4AndPoster(t *testing.T) {
	p, q, objs, tr := videoFixture(t, []byte("\x00\x00\x00\x20ftypisom...."))
	processed, err := p.RunOnce(context.Background())
	if err != nil || !processed || tr.calls != 1 {
		t.Fatalf("processed=%v err=%v calls=%d", processed, err, tr.calls)
	}
	if len(q.ready) != 1 {
		t.Fatalf("ready = %+v fails=%+v retries=%+v", q.ready, q.fails, q.retries)
	}
	res := q.ready[0].res
	wantVideo, wantPoster := "video/2026/11/"+vMedia+".mp4", "video/2026/11/"+vMedia+"_poster.jpg"
	if res.LargeKey != wantVideo || res.ThumbKey != wantPoster || res.Width != 720 || res.Height != 1280 {
		t.Fatalf("res = %+v", res)
	}
	if res.DurationMS == nil || *res.DurationMS != 20000 {
		t.Fatalf("duration = %v", res.DurationMS)
	}
	types := map[string]string{}
	var total int64
	for _, put := range objs.puts {
		types[put.key] = put.contentType
		total += put.size
	}
	if types[wantVideo] != "video/mp4" || types[wantPoster] != "image/jpeg" {
		t.Fatalf("puts = %v", types)
	}
	if res.SizeBytes != total {
		t.Fatalf("size = %d, want %d", res.SizeBytes, total)
	}
	if _, ok := objs.objects[vSource]; ok {
		t.Fatal("source must be deleted after success")
	}
}

func TestVideoProcessorRejectsNonVideoSource(t *testing.T) {
	p, q, _, tr := videoFixture(t, []byte("\xFF\xD8\xFF\xE0 a jpeg"))
	if _, err := p.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if tr.calls != 0 || len(q.fails) != 1 || len(q.retries) != 0 {
		t.Fatalf("calls=%d fails=%v retries=%v", tr.calls, q.fails, q.retries)
	}
}

func TestVideoProcessorRejectedVideoFailsWithoutRetry(t *testing.T) {
	p, q, _, tr := videoFixture(t, []byte("\x00\x00\x00\x20ftypisom...."))
	tr.err = fmt.Errorf("%w: duration 400000 ms", ErrVideoRejected)
	if _, err := p.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(q.fails) != 1 || len(q.retries) != 0 {
		t.Fatalf("fails=%v retries=%v", q.fails, q.retries)
	}
}

func TestVideoProcessorMissingFfmpegRetries(t *testing.T) {
	p, q, _, tr := videoFixture(t, []byte("\x00\x00\x00\x20ftypisom...."))
	tr.err = fmt.Errorf("%w: ffmpeg not found", ErrConverterUnavailable)
	if _, err := p.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(q.retries) != 1 || len(q.fails) != 0 {
		t.Fatalf("fails=%v retries=%v", q.fails, q.retries)
	}
}

func TestDerivativeKeysByKind(t *testing.T) {
	src := vSource
	large, thumb := derivativeKeys(domain.MediaObject{ID: vMedia, Kind: domain.MediaKindVideo, SourceKey: &src})
	if large != "video/2026/11/"+vMedia+".mp4" || thumb != "video/2026/11/"+vMedia+"_poster.jpg" {
		t.Fatalf("%s %s", large, thumb)
	}
	photoSrc := pSource
	large, _ = derivativeKeys(domain.MediaObject{ID: pMedia, Kind: domain.MediaKindPhoto, SourceKey: &photoSrc})
	if large != "photo/2026/11/"+pMedia+"_1080.webp" {
		t.Fatalf("photo key %s", large)
	}
	_ = errors.New
}
