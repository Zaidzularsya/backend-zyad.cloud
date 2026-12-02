package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/storage"
)

// quarantineLease is how long a claimed job stays invisible to other workers.
const quarantineLease = 5 * time.Minute

// Timeouts are well below the lease so a superseded worker has finished or
// aborted before another claimer can start (S3Config has no timeout setting,
// so these are constants): quarantineJobTimeout bounds the whole job and
// quarantineCallTimeout each storage call.
const (
	quarantineJobTimeout  = 4 * time.Minute
	quarantineCallTimeout = 60 * time.Second
)

// errQuarantineSuperseded: the row no longer holds this job's state/token, so
// the worker stops without deleting anything or marking progress.
var errQuarantineSuperseded = errors.New("quarantine job superseded")

// QuarantineKey is where the object stored at key lives while quarantined. The
// prefix is denied on the media host and never put in an API response.
func QuarantineKey(key string) string { return "quarantine/" + key }

// MediaQuarantineQueue is the worker side of the media repository for
// quarantine jobs (repository.MediaRepository).
type MediaQuarantineQueue interface {
	ClaimQuarantineJob(ctx context.Context, now time.Time, lease time.Duration) (domain.MediaObject, bool, error)
	MarkQuarantined(ctx context.Context, id string, token int64, now time.Time) error
	MarkRestored(ctx context.Context, id string, token int64) error
	MarkPurgedQuarantine(ctx context.Context, id string, token int64, now time.Time) error
	MarkQuarantineRetry(ctx context.Context, id string, token int64, at time.Time) error
	// QuarantineHeld reports whether the row still has the claimed state and token.
	QuarantineHeld(ctx context.Context, id, state string, token int64) (bool, error)
}

// MediaQuarantiner moves the objects of deleted posts' photos to the
// quarantine prefix, back again on restore, and deletes them on purge
// (spec §5.6). Every step is idempotent so a crashed run is simply repeated.
type MediaQuarantiner struct {
	queue   MediaQuarantineQueue
	objects MediaObjectStorage
	clock   func() time.Time
	log     *slog.Logger
}

func NewMediaQuarantiner(queue MediaQuarantineQueue, objects MediaObjectStorage, clock func() time.Time, log *slog.Logger) *MediaQuarantiner {
	if log == nil {
		log = slog.Default()
	}
	return &MediaQuarantiner{queue: queue, objects: objects, clock: clock, log: log}
}

// RunOnce handles one due job. handled=false means nothing was due. err is
// reserved for database failures; a storage failure is logged at error level
// and rescheduled with backoff (never abandoned).
func (q *MediaQuarantiner) RunOnce(ctx context.Context) (bool, error) {
	now := q.clock().UTC()
	m, ok, err := q.queue.ClaimQuarantineJob(ctx, now, quarantineLease)
	if err != nil || !ok {
		return false, err
	}
	jobCtx, cancel := context.WithTimeout(ctx, quarantineJobTimeout)
	defer cancel()
	stepErr := q.run(jobCtx, m)
	if errors.Is(stepErr, errQuarantineSuperseded) {
		q.log.Info("social media quarantine job superseded", "media_id", m.ID, "state", m.QuarantineState)
		return true, nil
	}
	if stepErr != nil {
		if ctx.Err() != nil {
			return true, ctx.Err() // shutdown: the lease expiry reschedules it
		}
		delay := domain.QuarantineRetryDelay(m.QuarantineAttempts)
		q.log.Error("social media quarantine job failed; will retry", "media_id", m.ID,
			"state", m.QuarantineState, "attempt", m.QuarantineAttempts, "retry_in", delay.String(), "error", stepErr)
		err := q.queue.MarkQuarantineRetry(ctx, m.ID, m.QuarantineToken, now.Add(delay))
		if errors.Is(err, domain.ErrMediaStateChanged) {
			return true, nil
		}
		return true, err
	}
	switch m.QuarantineState {
	case domain.QuarantinePending:
		err = q.queue.MarkQuarantined(ctx, m.ID, m.QuarantineToken, now)
	case domain.QuarantineRestorePending:
		err = q.queue.MarkRestored(ctx, m.ID, m.QuarantineToken)
	case domain.QuarantinePurgePending:
		err = q.queue.MarkPurgedQuarantine(ctx, m.ID, m.QuarantineToken, now)
	default:
		return true, fmt.Errorf("quarantine job %s in unexpected state %q", m.ID, m.QuarantineState)
	}
	if errors.Is(err, domain.ErrMediaStateChanged) {
		q.log.Info("social media quarantine job superseded", "media_id", m.ID, "state", m.QuarantineState)
		return true, nil
	}
	return true, err
}

func (q *MediaQuarantiner) run(ctx context.Context, m domain.MediaObject) error {
	for _, key := range mediaObjectKeys(m) {
		var err error
		switch m.QuarantineState {
		case domain.QuarantinePending:
			err = q.move(ctx, m, key, QuarantineKey(key))
		case domain.QuarantineRestorePending:
			err = q.move(ctx, m, QuarantineKey(key), key)
		case domain.QuarantinePurgePending:
			err = q.remove(ctx, m, QuarantineKey(key))
			// A result a late processing worker wrote after the move.
			if err == nil {
				err = q.remove(ctx, m, key)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// move copies src to dst and deletes src. If src is missing, an interrupted
// run already moved it (dst present = success) or the key never existed (both
// absent: logged, nothing to move).
func (q *MediaQuarantiner) move(ctx context.Context, m domain.MediaObject, src, dst string) error {
	cctx, cancel := context.WithTimeout(ctx, quarantineCallTimeout)
	err := q.objects.Copy(cctx, src, dst)
	cancel()
	if errors.Is(err, storage.ErrObjectNotFound) {
		return q.checkDst(ctx, m, src, dst)
	}
	if err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	return q.remove(ctx, m, src)
}

func (q *MediaQuarantiner) checkDst(ctx context.Context, m domain.MediaObject, src, dst string) error {
	cctx, cancel := context.WithTimeout(ctx, quarantineCallTimeout)
	defer cancel()
	body, _, err := q.objects.Open(cctx, dst)
	if err == nil {
		_ = body.Close()
		return nil
	}
	if errors.Is(err, storage.ErrObjectNotFound) {
		q.log.Debug("social media object absent at both locations; nothing to move", "media_id", m.ID, "src", src)
		return nil
	}
	return fmt.Errorf("check %s: %w", dst, err)
}

// remove deletes key after re-checking that this job still owns the row, so a
// worker superseded mid-move (restore requested, late result) never deletes
// the copy the other direction relies on.
func (q *MediaQuarantiner) remove(ctx context.Context, m domain.MediaObject, key string) error {
	held, err := q.queue.QuarantineHeld(ctx, m.ID, m.QuarantineState, m.QuarantineToken)
	if err != nil {
		return err
	}
	if !held {
		return errQuarantineSuperseded
	}
	cctx, cancel := context.WithTimeout(ctx, quarantineCallTimeout)
	defer cancel()
	if err := q.objects.Delete(cctx, key); err != nil && !errors.Is(err, storage.ErrObjectNotFound) {
		return fmt.Errorf("delete %s: %w", key, err)
	}
	return nil
}

// mediaObjectKeys lists every key the object may occupy: the recorded ones plus
// the derived ones, which cover a photo still being processed.
func mediaObjectKeys(m domain.MediaObject) []string {
	large, thumb := derivativeKeys(m)
	candidates := []string{large, thumb}
	for _, k := range []*string{m.Key1080, m.Key320, m.SourceKey} {
		if k != nil && *k != "" {
			candidates = append(candidates, *k)
		}
	}
	seen := map[string]bool{}
	keys := make([]string, 0, len(candidates))
	for _, k := range candidates {
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	return keys
}
