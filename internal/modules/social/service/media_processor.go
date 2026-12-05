package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/storage"
)

const (
	mediaLease = 5 * time.Minute
	// videoLease covers one transcode (ffmpegTimeout) plus staging and upload.
	videoLease = 15 * time.Minute
	// maxMediaAttempts: 1 initial + 3 retries (spec §6.3). A claimed row above
	// it was reclaimed after expired leases (crash loop) and is failed outright.
	maxMediaAttempts     = 4
	maxMediaErrorLen     = 500
	converterLogInterval = time.Minute
	mediaJanitorBatch    = 100
	// mediaJanitorMaxBatches bounds one run; the rest waits for the next tick.
	mediaJanitorMaxBatches = 50
	staleUploadAge         = 24 * time.Hour
)

// MediaQueue is the worker side of the media repository (repository.MediaRepository).
type MediaQueue interface {
	ClaimNextKind(ctx context.Context, kind string, now time.Time, lease time.Duration) (domain.MediaObject, bool, error)
	MarkReady(ctx context.Context, id string, attempt int, res domain.ReadyMedia) (bool, error)
	MarkRetry(ctx context.Context, id string, attempt int, errMsg string, at time.Time) error
	MarkFailed(ctx context.Context, id string, attempt int, errMsg string, now time.Time) error
}

// MediaObjectStorage is the social bucket (storage.S3Provider).
type MediaObjectStorage interface {
	Open(ctx context.Context, key string) (io.ReadCloser, string, error)
	Put(ctx context.Context, key string, content io.Reader, contentType string, size int64) error
	Copy(ctx context.Context, srcKey, dstKey string) error
	Delete(ctx context.Context, key string) error
}

// processingError carries whether a failure may succeed on a later attempt.
type processingError struct {
	msg       string
	permanent bool
	cause     error
}

func (e *processingError) Error() string { return e.msg }
func (e *processingError) Unwrap() error { return e.cause }

func permanentErr(msg string) error { return &processingError{msg: msg, permanent: true} }

// MediaProcessor converts one queued photo per RunOnce (spec §6.3).
type MediaProcessor struct {
	queue     MediaQueue
	objects   MediaObjectStorage
	converter ImageConverter
	// kind is the media kind this processor claims; videos use transcoder.
	kind       string
	lease      time.Duration
	transcoder VideoTranscoder
	clock      func() time.Time
	log        *slog.Logger

	mu               sync.Mutex
	lastConverterLog time.Time
}

func NewMediaProcessor(queue MediaQueue, objects MediaObjectStorage, converter ImageConverter, clock func() time.Time, log *slog.Logger) *MediaProcessor {
	if log == nil {
		log = slog.Default()
	}
	return &MediaProcessor{queue: queue, objects: objects, converter: converter, clock: clock, log: log,
		kind: domain.MediaKindPhoto, lease: mediaLease}
}

// NewVideoProcessor converts one queued video per RunOnce. It runs apart from
// the photo processor (own goroutine, longer lease) so a transcode of several
// minutes never holds photos back.
func NewVideoProcessor(queue MediaQueue, objects MediaObjectStorage, transcoder VideoTranscoder, clock func() time.Time, log *slog.Logger) *MediaProcessor {
	if log == nil {
		log = slog.Default()
	}
	return &MediaProcessor{queue: queue, objects: objects, transcoder: transcoder, clock: clock, log: log,
		kind: domain.MediaKindVideo, lease: videoLease}
}

// RunOnce claims and handles one object. processed=false means the queue had
// nothing due. err is reserved for database failures; a photo that fails to
// process is recorded on its row (retry or failed) and is not an error here.
func (p *MediaProcessor) RunOnce(ctx context.Context) (bool, error) {
	m, ok, err := p.queue.ClaimNextKind(ctx, p.kind, p.clock().UTC(), p.lease)
	if err != nil || !ok {
		return false, err
	}
	if m.Attempts > maxMediaAttempts {
		return true, p.fail(ctx, m, "too many processing attempts")
	}
	res, err := p.process(ctx, m)
	if err != nil {
		if ctx.Err() != nil {
			// Shutdown mid-job: leave the row to lease expiry instead of charging a retry.
			return true, ctx.Err()
		}
		return true, p.handleFailure(ctx, m, err)
	}
	published, err := p.queue.MarkReady(ctx, m.ID, m.Attempts, res)
	if errors.Is(err, domain.ErrLeaseLost) {
		// Another worker owns the row now and writes the same keys; leave its source alone.
		p.log.Debug("social media lease lost, result dropped", "media_id", m.ID, "attempt", m.Attempts)
		return true, nil
	}
	if err != nil {
		return true, err
	}
	p.deleteSource(ctx, m)
	if published {
		p.log.Info("social post published", "post_id", deref(m.PostID))
	}
	return true, nil
}

func (p *MediaProcessor) process(ctx context.Context, m domain.MediaObject) (domain.ReadyMedia, error) {
	if m.SourceKey == nil || *m.SourceKey == "" {
		return domain.ReadyMedia{}, permanentErr("source key missing")
	}
	largeKey, thumbKey := derivativeKeys(m)

	dir, err := os.MkdirTemp("", "social-media-*")
	if err != nil {
		return domain.ReadyMedia{}, fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(dir)

	srcPath := filepath.Join(dir, "source")
	if err := p.stageSource(ctx, *m.SourceKey, srcPath); err != nil {
		return domain.ReadyMedia{}, err
	}
	out := filepath.Join(dir, "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		return domain.ReadyMedia{}, fmt.Errorf("create output dir: %w", err)
	}
	if p.kind == domain.MediaKindVideo {
		return p.processVideo(ctx, srcPath, out, largeKey, thumbKey)
	}
	img, err := p.converter.Convert(ctx, srcPath, out)
	if err != nil {
		if errors.Is(err, ErrImageRejected) {
			return domain.ReadyMedia{}, &processingError{msg: err.Error(), permanent: true, cause: err}
		}
		return domain.ReadyMedia{}, err
	}
	largeSize, err := p.upload(ctx, largeKey, img.LargePath, "image/webp")
	if err != nil {
		return domain.ReadyMedia{}, err
	}
	thumbSize, err := p.upload(ctx, thumbKey, img.ThumbPath, "image/webp")
	if err != nil {
		return domain.ReadyMedia{}, err
	}
	return domain.ReadyMedia{LargeKey: largeKey, ThumbKey: thumbKey, Width: img.Width, Height: img.Height,
		SizeBytes: largeSize + thumbSize}, nil
}

// processVideo transcodes a staged video and stores the MP4 under videoKey and
// the JPEG poster under posterKey.
func (p *MediaProcessor) processVideo(ctx context.Context, srcPath, out, videoKey, posterKey string) (domain.ReadyMedia, error) {
	v, err := p.transcoder.Transcode(ctx, srcPath, out)
	if err != nil {
		if errors.Is(err, ErrVideoRejected) {
			return domain.ReadyMedia{}, &processingError{msg: err.Error(), permanent: true, cause: err}
		}
		return domain.ReadyMedia{}, err
	}
	videoSize, err := p.upload(ctx, videoKey, v.VideoPath, "video/mp4")
	if err != nil {
		return domain.ReadyMedia{}, err
	}
	posterSize, err := p.upload(ctx, posterKey, v.PosterPath, "image/jpeg")
	if err != nil {
		return domain.ReadyMedia{}, err
	}
	duration := v.DurationMS
	return domain.ReadyMedia{LargeKey: videoKey, ThumbKey: posterKey, Width: v.Width, Height: v.Height,
		SizeBytes: videoSize + posterSize, DurationMS: &duration}, nil
}

// stageSource copies the source object to a temp file, reading at most one
// byte past the kind's limit so the real size is checked, not the declared
// one, and checks the content signature.
func (p *MediaProcessor) stageSource(ctx context.Context, key, path string) error {
	limit, limitText := int64(domain.MaxPhotoBytes), "10 MiB"
	if p.kind == domain.MediaKindVideo {
		limit, limitText = domain.MaxVideoBytes, "300 MiB"
	}
	body, _, err := p.objects.Open(ctx, key)
	if errors.Is(err, storage.ErrObjectNotFound) {
		// The client may still be uploading on the first attempt; retry.
		return &processingError{msg: "source object not found", cause: err}
	}
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer body.Close()

	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create staging file: %w", err)
	}
	n, err := io.Copy(f, io.LimitReader(body, limit+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("download source: %w", err)
	}
	if n == 0 {
		return permanentErr("source object empty")
	}
	if n > limit {
		return permanentErr("source object larger than " + limitText)
	}
	head, err := readHead(path, 16)
	if err != nil {
		return err
	}
	if p.kind == domain.MediaKindVideo {
		if !domain.SniffVideo(head) {
			return permanentErr("source is not an MP4 or MOV video")
		}
		return nil
	}
	if _, ok := domain.SniffImage(head); !ok {
		return permanentErr("source is not a JPEG, PNG or WebP image")
	}
	return nil
}

func readHead(path string, n int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open staging file: %w", err)
	}
	defer f.Close()
	head := make([]byte, n)
	read, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, fmt.Errorf("read staging file: %w", err)
	}
	return head[:read], nil
}

func (p *MediaProcessor) upload(ctx context.Context, key, path, contentType string) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("open converted file: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, fmt.Errorf("stat converted file: %w", err)
	}
	if err := p.objects.Put(ctx, key, f, contentType, st.Size()); err != nil {
		return 0, fmt.Errorf("upload %s: %w", filepath.Base(key), err)
	}
	return st.Size(), nil
}

// handleFailure records the failure: retry with backoff while attempts remain
// and the cause is transient, otherwise fail the media (and its post).
func (p *MediaProcessor) handleFailure(ctx context.Context, m domain.MediaObject, cause error) error {
	var pe *processingError
	permanent := errors.As(cause, &pe) && pe.permanent
	if errors.Is(cause, ErrConverterUnavailable) {
		p.logConverterUnavailable(cause)
	}
	if !permanent {
		if delay, ok := domain.RetryDelay(m.Attempts); ok && m.Attempts < maxMediaAttempts {
			err := p.queue.MarkRetry(ctx, m.ID, m.Attempts, boundedMessage(cause), p.clock().UTC().Add(delay))
			if errors.Is(err, domain.ErrLeaseLost) {
				p.log.Debug("social media lease lost before retry", "media_id", m.ID, "attempt", m.Attempts)
				return nil
			}
			if err == nil {
				p.log.Info("social media processing retry", "media_id", m.ID, "attempt", m.Attempts, "delay", delay.String())
			}
			return err
		}
	}
	return p.fail(ctx, m, boundedMessage(cause))
}

func (p *MediaProcessor) fail(ctx context.Context, m domain.MediaObject, msg string) error {
	err := p.queue.MarkFailed(ctx, m.ID, m.Attempts, msg, p.clock().UTC())
	if errors.Is(err, domain.ErrLeaseLost) {
		p.log.Debug("social media lease lost before fail", "media_id", m.ID, "attempt", m.Attempts)
		return nil
	}
	if err != nil {
		return err
	}
	p.log.Warn("social media processing failed", "media_id", m.ID, "attempt", m.Attempts, "reason", msg)
	p.deleteSource(ctx, m)
	return nil
}

// deleteSource is best effort: a leftover source only costs space (the
// derivatives are already stored or the media failed).
func (p *MediaProcessor) deleteSource(ctx context.Context, m domain.MediaObject) {
	if m.SourceKey == nil || *m.SourceKey == "" {
		return
	}
	if err := p.objects.Delete(ctx, *m.SourceKey); err != nil && !errors.Is(err, storage.ErrObjectNotFound) {
		p.log.Warn("social media source delete failed", "media_id", m.ID, "error", err)
	}
}

// logConverterUnavailable logs at most once per converterLogInterval so a
// missing binary does not flood the log every 5 s.
func (p *MediaProcessor) logConverterUnavailable(err error) {
	now := p.clock()
	p.mu.Lock()
	due := p.lastConverterLog.IsZero() || now.Sub(p.lastConverterLog) >= converterLogInterval
	if due {
		p.lastConverterLog = now
	}
	p.mu.Unlock()
	if due {
		p.log.Error("social media converter unavailable; media stays queued", "error", err)
	}
}

func boundedMessage(err error) string {
	msg := err.Error()
	if len(msg) > maxMediaErrorLen {
		msg = msg[:maxMediaErrorLen]
	}
	return msg
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

var sourceKeyMonth = regexp.MustCompile(`^upload/(\d{4})/(\d{2})/`)

// derivativeKeys derives the output keys (photo: 1080/320 WebP; video: MP4 and
// poster) from the source key's year/month so a source and its derivatives
// always share a prefix; falls back to created_at.
func derivativeKeys(m domain.MediaObject) (large, thumb string) {
	at := m.CreatedAt
	if m.SourceKey != nil {
		if g := sourceKeyMonth.FindStringSubmatch(*m.SourceKey); g != nil {
			if t, err := time.Parse("2006/01", g[1]+"/"+g[2]); err == nil {
				at = t
			}
		}
	}
	if m.Kind == domain.MediaKindVideo {
		return domain.VideoKeys(m.ID, at)
	}
	_, large, thumb = domain.MediaKeys(m.ID, at, "")
	return large, thumb
}

// MediaJanitorStore is the cleanup side of the media repository.
type MediaJanitorStore interface {
	ListStaleUploads(ctx context.Context, olderThan time.Time, limit int) ([]domain.MediaObject, error)
	ListPurgeable(ctx context.Context, now time.Time, limit int) ([]domain.MediaObject, error)
	MarkStaleDeleted(ctx context.Context, id string) error
	MarkPurged(ctx context.Context, id string, now time.Time) error
}

// MediaJanitor removes bucket objects of abandoned uploads (> 24 h, never
// posted) and of media whose retention ended, then marks the rows deleted.
type MediaJanitor struct {
	store   MediaJanitorStore
	objects MediaObjectStorage
	clock   func() time.Time
	log     *slog.Logger
}

func NewMediaJanitor(store MediaJanitorStore, objects MediaObjectStorage, clock func() time.Time, log *slog.Logger) *MediaJanitor {
	if log == nil {
		log = slog.Default()
	}
	return &MediaJanitor{store: store, objects: objects, clock: clock, log: log}
}

func (j *MediaJanitor) RunOnce(ctx context.Context) error {
	now := j.clock().UTC()
	stale := func(ctx context.Context, limit int) ([]domain.MediaObject, error) {
		return j.store.ListStaleUploads(ctx, now.Add(-staleUploadAge), limit)
	}
	purgeable := func(ctx context.Context, limit int) ([]domain.MediaObject, error) {
		return j.store.ListPurgeable(ctx, now, limit)
	}
	markStale := func(ctx context.Context, m domain.MediaObject) error { return j.store.MarkStaleDeleted(ctx, m.ID) }
	markPurged := func(ctx context.Context, m domain.MediaObject) error { return j.store.MarkPurged(ctx, m.ID, now) }
	return errors.Join(j.drain(ctx, "stale", stale, markStale), j.drain(ctx, "purge", purgeable, markPurged))
}

// drain processes batches until a short batch. It stops at the first batch with
// a failure, since the same rows would be listed again.
func (j *MediaJanitor) drain(ctx context.Context, kind string, list func(context.Context, int) ([]domain.MediaObject, error), mark func(context.Context, domain.MediaObject) error) error {
	removed := 0
	defer func() {
		if removed > 0 {
			j.log.Info("social media janitor", "kind", kind, "removed", removed)
		}
	}()
	for i := 0; i < mediaJanitorMaxBatches; i++ {
		batch, err := list(ctx, mediaJanitorBatch)
		if err != nil {
			return fmt.Errorf("list %s media: %w", kind, err)
		}
		var errs []error
		for _, m := range batch {
			err := j.remove(ctx, m, mark)
			if errors.Is(err, domain.ErrMediaStateChanged) {
				// Attached to a post (or otherwise revived) while we were
				// talking to the media host; the worker handles the row.
				j.log.Info("social media janitor skipped changed row", "kind", kind, "media_id", m.ID)
				continue
			}
			if err != nil {
				errs = append(errs, err)
				continue
			}
			removed++
		}
		if len(errs) > 0 {
			return errors.Join(errs...)
		}
		if len(batch) < mediaJanitorBatch {
			return nil
		}
	}
	return nil
}

// remove deletes the source and both derivative keys (derived, so a result a
// stale worker wrote is also covered). Missing objects are fine; any other
// storage error keeps the row for the next run.
func (j *MediaJanitor) remove(ctx context.Context, m domain.MediaObject, mark func(context.Context, domain.MediaObject) error) error {
	keys := []string{}
	if m.SourceKey != nil && *m.SourceKey != "" {
		keys = append(keys, *m.SourceKey)
	}
	large, thumb := derivativeKeys(m)
	keys = append(keys, large, thumb)
	if m.Key1080 != nil && *m.Key1080 != large {
		keys = append(keys, *m.Key1080)
	}
	if m.Key320 != nil && *m.Key320 != thumb {
		keys = append(keys, *m.Key320)
	}
	for _, k := range keys {
		if err := j.objects.Delete(ctx, k); err != nil && !errors.Is(err, storage.ErrObjectNotFound) {
			return fmt.Errorf("delete media %s object: %w", m.ID, err)
		}
	}
	// Conditional update after the object deletes: if the row was attached to a
	// post meanwhile it keeps its status, the worker finds the source missing,
	// retries and fails the post normally. Marking first would leak objects on
	// a crash or storage error since a deleted row is never listed again.
	return mark(ctx, m)
}
