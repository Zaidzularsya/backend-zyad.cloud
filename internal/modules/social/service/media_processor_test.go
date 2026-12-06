package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/storage"
)

const pMedia = "44444444-4444-4444-8444-444444444444"

var pSource = "upload/2026/11/" + pMedia + ".jpg"

// --- fakes ---------------------------------------------------------------

type readyCall struct {
	id      string
	attempt int
	res     domain.ReadyMedia
}

type retryCall struct {
	id, msg string
	attempt int
	at      time.Time
}

type failCall struct {
	id, msg string
	attempt int
}

type fakeQueue struct {
	claimKinds []string
	leases     []time.Duration
	items      []domain.MediaObject
	claimErr   error
	readyErr   error
	retryErr   error
	failErr    error
	published  bool
	ready      []readyCall
	retries    []retryCall
	fails      []failCall
}

func (q *fakeQueue) ClaimNextKind(_ context.Context, kind string, _ time.Time, lease time.Duration) (domain.MediaObject, bool, error) {
	q.claimKinds = append(q.claimKinds, kind)
	q.leases = append(q.leases, lease)
	if q.claimErr != nil {
		return domain.MediaObject{}, false, q.claimErr
	}
	if len(q.items) == 0 {
		return domain.MediaObject{}, false, nil
	}
	m := q.items[0]
	q.items = q.items[1:]
	return m, true, nil
}

func (q *fakeQueue) MarkReady(_ context.Context, id string, attempt int, res domain.ReadyMedia) (bool, error) {
	q.ready = append(q.ready, readyCall{id: id, attempt: attempt, res: res})
	return q.published, q.readyErr
}

func (q *fakeQueue) MarkRetry(_ context.Context, id string, attempt int, msg string, at time.Time) error {
	q.retries = append(q.retries, retryCall{id: id, attempt: attempt, msg: msg, at: at})
	return q.retryErr
}

func (q *fakeQueue) MarkFailed(_ context.Context, id string, attempt int, msg string, _ time.Time) error {
	q.fails = append(q.fails, failCall{id: id, attempt: attempt, msg: msg})
	return q.failErr
}

type putCall struct {
	key, contentType string
	size             int64
	body             []byte
}

type fakeObjects struct {
	mu        sync.Mutex
	objects   map[string][]byte
	openErr   error
	deleteErr error
	copyErr   error
	// onCopy runs after a successful Copy (lock released) to interleave other actors.
	onCopy  func(src, dst string)
	puts    []putCall
	deleted []string
}

func newFakeObjects() *fakeObjects { return &fakeObjects{objects: map[string][]byte{}} }

func (s *fakeObjects) Open(_ context.Context, key string) (io.ReadCloser, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.openErr != nil {
		return nil, "", s.openErr
	}
	b, ok := s.objects[key]
	if !ok {
		return nil, "", storage.ErrObjectNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), "image/jpeg", nil
}

func (s *fakeObjects) Put(_ context.Context, key string, r io.Reader, contentType string, size int64) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.puts = append(s.puts, putCall{key: key, contentType: contentType, size: size, body: b})
	s.objects[key] = b
	return nil
}

func (s *fakeObjects) Copy(_ context.Context, srcKey, dstKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.copyErr != nil {
		return s.copyErr
	}
	b, ok := s.objects[srcKey]
	if !ok {
		return storage.ErrObjectNotFound
	}
	s.objects[dstKey] = append([]byte(nil), b...)
	if hook := s.onCopy; hook != nil {
		s.mu.Unlock()
		hook(srcKey, dstKey)
		s.mu.Lock()
	}
	return nil
}

func (s *fakeObjects) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleteErr != nil {
		return s.deleteErr
	}
	if _, ok := s.objects[key]; !ok {
		return storage.ErrObjectNotFound
	}
	delete(s.objects, key)
	s.deleted = append(s.deleted, key)
	return nil
}

type fakeConverter struct {
	calls int
	err   error
	// onConvert runs before the result is produced (e.g. to delete the post).
	onConvert func()
}

func (c *fakeConverter) Convert(_ context.Context, srcPath, outDir string) (ConvertedImage, error) {
	c.calls++
	if c.onConvert != nil {
		c.onConvert()
	}
	if c.err != nil {
		return ConvertedImage{}, c.err
	}
	if _, err := os.Stat(srcPath); err != nil {
		return ConvertedImage{}, fmt.Errorf("source not staged: %w", err)
	}
	large, thumb := filepath.Join(outDir, "large.webp"), filepath.Join(outDir, "thumb.webp")
	if err := os.WriteFile(large, []byte("RIFF\x00\x00\x00\x00WEBPlarge"), 0o600); err != nil {
		return ConvertedImage{}, err
	}
	if err := os.WriteFile(thumb, []byte("RIFF\x00\x00\x00\x00WEBPt"), 0o600); err != nil {
		return ConvertedImage{}, err
	}
	return ConvertedImage{LargePath: large, ThumbPath: thumb, Width: 810, Height: 1080}, nil
}

type logRecorder struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *logRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (h *logRecorder) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r)
	return nil
}
func (h *logRecorder) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *logRecorder) WithGroup(string) slog.Handler      { return h }

func (h *logRecorder) count(level slog.Level) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, r := range h.records {
		if r.Level == level {
			n++
		}
	}
	return n
}

// --- helpers -------------------------------------------------------------

func queuedMedia(attempts int) domain.MediaObject {
	src := pSource
	ct := "image/jpeg"
	declared := int64(1 << 20)
	post := "55555555-5555-4555-8555-555555555555"
	return domain.MediaObject{ID: pMedia, Status: domain.MediaProcessing, SourceKey: &src, ContentType: &ct,
		DeclaredBytes: &declared, PostID: &post, Attempts: attempts,
		CreatedAt: time.Date(2026, 11, 30, 2, 0, 0, 0, time.UTC)}
}

func testdataBytes(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type processorRig struct {
	queue   *fakeQueue
	objects *fakeObjects
	conv    *fakeConverter
	logs    *logRecorder
	now     time.Time
	p       *MediaProcessor
}

func newProcessorRig(t *testing.T, m domain.MediaObject, source []byte) *processorRig {
	t.Helper()
	r := &processorRig{
		queue:   &fakeQueue{items: []domain.MediaObject{m}},
		objects: newFakeObjects(),
		conv:    &fakeConverter{},
		logs:    &logRecorder{},
		now:     fixedNow(),
	}
	if source != nil {
		r.objects.objects[pSource] = source
	}
	r.p = NewMediaProcessor(r.queue, r.objects, r.conv, func() time.Time { return r.now }, slog.New(r.logs))
	return r
}

func (r *processorRig) runOnce(t *testing.T) {
	t.Helper()
	processed, err := r.p.RunOnce(context.Background())
	if err != nil || !processed {
		t.Fatalf("RunOnce = (%v, %v), want (true, nil)", processed, err)
	}
}

// --- tests ---------------------------------------------------------------

func TestProcessorIdleQueue(t *testing.T) {
	p := NewMediaProcessor(&fakeQueue{}, newFakeObjects(), &fakeConverter{}, fixedNow, slog.New(&logRecorder{}))
	processed, err := p.RunOnce(context.Background())
	if err != nil || processed {
		t.Fatalf("RunOnce on empty queue = (%v, %v), want (false, nil)", processed, err)
	}
}

func TestProcessorClaimErrorIsReturned(t *testing.T) {
	boom := errors.New("db down")
	p := NewMediaProcessor(&fakeQueue{claimErr: boom}, newFakeObjects(), &fakeConverter{}, fixedNow, slog.New(&logRecorder{}))
	if _, err := p.RunOnce(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want claim error", err)
	}
}

func TestProcessorSuccessPublishesDerivatives(t *testing.T) {
	r := newProcessorRig(t, queuedMedia(1), testdataBytes(t, "landscape_orient6_gps.jpg"))
	r.queue.published = true
	r.runOnce(t)

	if len(r.queue.ready) != 1 || len(r.queue.retries) != 0 || len(r.queue.fails) != 0 {
		t.Fatalf("ready=%v retries=%v fails=%v", r.queue.ready, r.queue.retries, r.queue.fails)
	}
	got := r.queue.ready[0]
	wantLarge := "photo/2026/11/" + pMedia + "_1080.webp"
	wantThumb := "photo/2026/11/" + pMedia + "_320.webp"
	if got.id != pMedia || got.attempt != 1 || got.res.LargeKey != wantLarge || got.res.ThumbKey != wantThumb ||
		got.res.Width != 810 || got.res.Height != 1080 {
		t.Fatalf("MarkReady = %+v", got)
	}
	if len(r.objects.puts) != 2 {
		t.Fatalf("puts = %d, want 2", len(r.objects.puts))
	}
	var total int64
	for _, put := range r.objects.puts {
		if put.contentType != "image/webp" || put.size != int64(len(put.body)) {
			t.Fatalf("put %s: type=%s size=%d len=%d", put.key, put.contentType, put.size, len(put.body))
		}
		if put.key != wantLarge && put.key != wantThumb {
			t.Fatalf("unexpected put key %s", put.key)
		}
		total += put.size
	}
	if got.res.SizeBytes != total {
		t.Fatalf("SizeBytes = %d, want sum of derivatives %d", got.res.SizeBytes, total)
	}
	if _, ok := r.objects.objects[pSource]; ok {
		t.Fatal("source object not deleted after success")
	}
}

// Photo keys follow the source key's year/month, not the claim time, so a
// photo uploaded on the last day of a month keeps one prefix.
func TestProcessorKeysFollowSourceMonth(t *testing.T) {
	m := queuedMedia(1)
	src := "upload/2026/10/" + pMedia + ".png"
	m.SourceKey = &src
	r := newProcessorRig(t, m, nil)
	r.objects.objects[src] = testdataBytes(t, "small_200x100.png")
	r.runOnce(t)
	if len(r.queue.ready) != 1 || r.queue.ready[0].res.LargeKey != "photo/2026/10/"+pMedia+"_1080.webp" {
		t.Fatalf("ready = %+v", r.queue.ready)
	}
}

func TestProcessorRejectsOversizeAndNonImage(t *testing.T) {
	t.Run("oversize", func(t *testing.T) {
		// Declared 1 MiB, actual 11 MiB with a JPEG signature.
		big := make([]byte, 11<<20)
		copy(big, []byte{0xFF, 0xD8, 0xFF, 0xE0})
		r := newProcessorRig(t, queuedMedia(1), big)
		r.runOnce(t)
		if r.conv.calls != 0 {
			t.Fatal("converter called for oversize object")
		}
		if len(r.queue.fails) != 1 || len(r.queue.retries) != 0 || len(r.queue.ready) != 0 {
			t.Fatalf("fails=%v retries=%v ready=%v", r.queue.fails, r.queue.retries, r.queue.ready)
		}
		if _, ok := r.objects.objects[pSource]; ok {
			t.Fatal("source not deleted after permanent failure")
		}
	})
	t.Run("html", func(t *testing.T) {
		r := newProcessorRig(t, queuedMedia(1), testdataBytes(t, "fake.jpg"))
		r.runOnce(t)
		if r.conv.calls != 0 {
			t.Fatal("converter called for non-image")
		}
		if len(r.queue.fails) != 1 || len(r.queue.retries) != 0 {
			t.Fatalf("fails=%v retries=%v", r.queue.fails, r.queue.retries)
		}
	})
	t.Run("empty", func(t *testing.T) {
		r := newProcessorRig(t, queuedMedia(1), []byte{})
		r.runOnce(t)
		if r.conv.calls != 0 || len(r.queue.fails) != 1 {
			t.Fatalf("calls=%d fails=%v", r.conv.calls, r.queue.fails)
		}
	})
}

func TestProcessorMissingSourceRetriesThenFails(t *testing.T) {
	r := newProcessorRig(t, queuedMedia(1), nil)
	r.runOnce(t)
	if len(r.queue.retries) != 1 || len(r.queue.fails) != 0 {
		t.Fatalf("attempt 1: retries=%v fails=%v", r.queue.retries, r.queue.fails)
	}
	if got := r.queue.retries[0]; got.attempt != 1 || !got.at.Equal(r.now.Add(30*time.Second)) {
		t.Fatalf("retry = %+v", got)
	}

	r = newProcessorRig(t, queuedMedia(4), nil)
	r.runOnce(t)
	if len(r.queue.fails) != 1 || len(r.queue.retries) != 0 || r.queue.fails[0].attempt != 4 {
		t.Fatalf("attempt 4: retries=%v fails=%v", r.queue.retries, r.queue.fails)
	}
}

func TestProcessorConverterErrorBackoff(t *testing.T) {
	want := map[int]time.Duration{1: 30 * time.Second, 2: 2 * time.Minute, 3: 10 * time.Minute}
	for attempt, delay := range want {
		r := newProcessorRig(t, queuedMedia(attempt), testdataBytes(t, "small_200x100.png"))
		r.conv.err = errors.New("vips crashed")
		r.runOnce(t)
		if len(r.queue.retries) != 1 || len(r.queue.fails) != 0 {
			t.Fatalf("attempt %d: retries=%v fails=%v", attempt, r.queue.retries, r.queue.fails)
		}
		if got := r.queue.retries[0]; !got.at.Equal(r.now.Add(delay)) || got.attempt != attempt {
			t.Fatalf("attempt %d: retry = %+v, want delay %s", attempt, got, delay)
		}
		if _, ok := r.objects.objects[pSource]; !ok {
			t.Fatalf("attempt %d: source deleted before final failure", attempt)
		}
		if len(r.objects.puts) != 0 {
			t.Fatalf("attempt %d: derivatives uploaded despite error", attempt)
		}
	}

	r := newProcessorRig(t, queuedMedia(4), testdataBytes(t, "small_200x100.png"))
	r.conv.err = errors.New("vips crashed")
	r.runOnce(t)
	if len(r.queue.fails) != 1 || len(r.queue.retries) != 0 {
		t.Fatalf("attempt 4: retries=%v fails=%v", r.queue.retries, r.queue.fails)
	}
	if _, ok := r.objects.objects[pSource]; ok {
		t.Fatal("source not deleted after final failure")
	}
}

func TestProcessorRejectedImageFailsImmediately(t *testing.T) {
	r := newProcessorRig(t, queuedMedia(1), testdataBytes(t, "small_200x100.png"))
	r.conv.err = fmt.Errorf("%w: 56000000 pixels", ErrImageRejected)
	r.runOnce(t)
	if len(r.queue.fails) != 1 || len(r.queue.retries) != 0 {
		t.Fatalf("retries=%v fails=%v", r.queue.retries, r.queue.fails)
	}
}

// A row reclaimed many times after lease expiry (worker crash loop) must not be
// processed again.
func TestProcessorFailsRowOverAttemptCap(t *testing.T) {
	r := newProcessorRig(t, queuedMedia(5), testdataBytes(t, "small_200x100.png"))
	r.runOnce(t)
	if r.conv.calls != 0 || len(r.queue.fails) != 1 || r.queue.fails[0].attempt != 5 {
		t.Fatalf("calls=%d fails=%v", r.conv.calls, r.queue.fails)
	}
}

func TestProcessorDropsResultOnLeaseLost(t *testing.T) {
	t.Run("ready", func(t *testing.T) {
		r := newProcessorRig(t, queuedMedia(1), testdataBytes(t, "small_200x100.png"))
		r.queue.readyErr = domain.ErrLeaseLost
		r.runOnce(t)
		if len(r.queue.retries) != 0 || len(r.queue.fails) != 0 {
			t.Fatalf("retries=%v fails=%v after lease lost", r.queue.retries, r.queue.fails)
		}
		if _, ok := r.objects.objects[pSource]; !ok {
			t.Fatal("source deleted although the lease belongs to another worker")
		}
		if n := r.logs.count(slog.LevelError) + r.logs.count(slog.LevelWarn); n != 0 {
			t.Fatalf("lease lost logged at warn/error (%d records)", n)
		}
	})
	t.Run("retry", func(t *testing.T) {
		r := newProcessorRig(t, queuedMedia(1), nil)
		r.queue.retryErr = domain.ErrLeaseLost
		r.runOnce(t)
		if n := r.logs.count(slog.LevelError); n != 0 {
			t.Fatalf("lease lost logged as error (%d records)", n)
		}
	})
	t.Run("failed", func(t *testing.T) {
		r := newProcessorRig(t, queuedMedia(1), testdataBytes(t, "fake.jpg"))
		r.queue.failErr = domain.ErrLeaseLost
		r.runOnce(t)
		if _, ok := r.objects.objects[pSource]; !ok {
			t.Fatal("source deleted although the lease was lost")
		}
	})
}

func TestProcessorMarkErrorIsReturned(t *testing.T) {
	boom := errors.New("db down")
	r := newProcessorRig(t, queuedMedia(1), testdataBytes(t, "small_200x100.png"))
	r.queue.readyErr = boom
	if _, err := r.p.RunOnce(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want MarkReady error", err)
	}
}

func TestProcessorMissingConverterRetriesWithRateLimitedLog(t *testing.T) {
	r := newProcessorRig(t, queuedMedia(1), testdataBytes(t, "small_200x100.png"))
	r.conv.err = fmt.Errorf("%w: exec: not found", ErrConverterUnavailable)
	r.queue.items = []domain.MediaObject{queuedMedia(1), queuedMedia(1), queuedMedia(1)}
	r.runOnce(t)
	r.now = r.now.Add(20 * time.Second)
	r.runOnce(t)
	if len(r.queue.retries) != 2 || len(r.queue.fails) != 0 {
		t.Fatalf("retries=%v fails=%v", r.queue.retries, r.queue.fails)
	}
	if n := r.logs.count(slog.LevelError); n != 1 {
		t.Fatalf("error logs within a minute = %d, want 1", n)
	}
	r.now = r.now.Add(time.Minute)
	r.runOnce(t)
	if n := r.logs.count(slog.LevelError); n != 2 {
		t.Fatalf("error logs after a minute = %d, want 2", n)
	}
}

func TestProcessorErrorMessageIsBounded(t *testing.T) {
	r := newProcessorRig(t, queuedMedia(1), testdataBytes(t, "small_200x100.png"))
	r.conv.err = errors.New(strings.Repeat("x", 5000))
	r.runOnce(t)
	if len(r.queue.retries) != 1 || len(r.queue.retries[0].msg) > 500 {
		t.Fatalf("retry message length = %d", len(r.queue.retries[0].msg))
	}
}

// --- janitor -------------------------------------------------------------

type fakeJanitorStore struct {
	stale, purgeable []domain.MediaObject
	deleted          []string
	staleCutoff      time.Time
}

func (s *fakeJanitorStore) ListStaleUploads(_ context.Context, olderThan time.Time, limit int) ([]domain.MediaObject, error) {
	s.staleCutoff = olderThan
	return take(&s.stale, limit), nil
}

func (s *fakeJanitorStore) ListPurgeable(_ context.Context, _ time.Time, limit int) ([]domain.MediaObject, error) {
	return take(&s.purgeable, limit), nil
}

func (s *fakeJanitorStore) MarkStaleDeleted(_ context.Context, id string) error {
	s.deleted = append(s.deleted, id)
	return nil
}

func (s *fakeJanitorStore) MarkPurged(_ context.Context, id string, _ time.Time) error {
	s.deleted = append(s.deleted, id)
	return nil
}

func take(list *[]domain.MediaObject, limit int) []domain.MediaObject {
	n := min(limit, len(*list))
	out := (*list)[:n]
	*list = (*list)[n:]
	return out
}

func janitorMedia(id string, month string) domain.MediaObject {
	src := "upload/2026/" + month + "/" + id + ".jpg"
	return domain.MediaObject{ID: id, SourceKey: &src}
}

func TestJanitorDeletesStaleAndPurgeable(t *testing.T) {
	staleID := "66666666-6666-4666-8666-666666666666"
	purgeID := "77777777-7777-4777-8777-777777777777"
	store := &fakeJanitorStore{
		stale:     []domain.MediaObject{janitorMedia(staleID, "10")},
		purgeable: []domain.MediaObject{janitorMedia(purgeID, "09")},
	}
	objects := newFakeObjects()
	objects.objects["upload/2026/10/"+staleID+".jpg"] = []byte("x")
	objects.objects["photo/2026/09/"+purgeID+"_1080.webp"] = []byte("x")
	objects.objects["photo/2026/09/"+purgeID+"_320.webp"] = []byte("x")
	// purge's source already gone: not-found must not block MarkDeleted.

	j := NewMediaJanitor(store, objects, fixedNow, slog.New(&logRecorder{}))
	if err := j.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !store.staleCutoff.Equal(fixedNow().Add(-24 * time.Hour)) {
		t.Fatalf("stale cutoff = %s", store.staleCutoff)
	}
	if strings.Join(store.deleted, ",") != staleID+","+purgeID {
		t.Fatalf("MarkDeleted = %v", store.deleted)
	}
	if len(objects.objects) != 0 {
		t.Fatalf("objects left = %v", objects.objects)
	}
}

func TestJanitorKeepsRowWhenStorageFails(t *testing.T) {
	id := "66666666-6666-4666-8666-666666666666"
	store := &fakeJanitorStore{stale: []domain.MediaObject{janitorMedia(id, "10")}}
	objects := newFakeObjects()
	objects.deleteErr = errors.New("media host unreachable")
	j := NewMediaJanitor(store, objects, fixedNow, slog.New(&logRecorder{}))
	if err := j.RunOnce(context.Background()); err == nil {
		t.Fatal("RunOnce = nil, want storage error")
	}
	if len(store.deleted) != 0 {
		t.Fatalf("row marked deleted although its object may remain: %v", store.deleted)
	}
}

func TestJanitorDrainsInBatches(t *testing.T) {
	store := &fakeJanitorStore{}
	for i := 0; i < 250; i++ {
		store.purgeable = append(store.purgeable, janitorMedia(fmt.Sprintf("88888888-8888-4888-8888-%012d", i), "09"))
	}
	j := NewMediaJanitor(store, newFakeObjects(), fixedNow, slog.New(&logRecorder{}))
	if err := j.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.deleted) != 250 {
		t.Fatalf("deleted = %d, want 250", len(store.deleted))
	}
}
