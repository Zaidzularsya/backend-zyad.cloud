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

// QuarantineKey is where the object stored at key lives while quarantined. The
// prefix is denied on the media host and never put in an API response.
func QuarantineKey(key string) string { return "quarantine/" + key }

// MediaQuarantineQueue is the worker side of the media repository for
// quarantine jobs (repository.MediaRepository).
type MediaQuarantineQueue interface {
	ClaimQuarantineJob(ctx context.Context, now time.Time, lease time.Duration) (domain.MediaObject, bool, error)
	MarkQuarantined(ctx context.Context, id string, now time.Time) error
	MarkRestored(ctx context.Context, id string) error
	MarkPurgedQuarantine(ctx context.Context, id string, now time.Time) error
	MarkQuarantineRetry(ctx context.Context, id string, attempt int, at time.Time) error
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
	stepErr := q.run(ctx, m)
	if stepErr != nil {
		if ctx.Err() != nil {
			return true, ctx.Err() // shutdown: the lease expiry reschedules it
		}
		delay := domain.QuarantineRetryDelay(m.QuarantineAttempts)
		q.log.Error("social media quarantine job failed; will retry", "media_id", m.ID,
			"state", m.QuarantineState, "attempt", m.QuarantineAttempts, "retry_in", delay.String(), "error", stepErr)
		err := q.queue.MarkQuarantineRetry(ctx, m.ID, m.QuarantineAttempts, now.Add(delay))
		if errors.Is(err, domain.ErrMediaStateChanged) {
			return true, nil
		}
		return true, err
	}
	switch m.QuarantineState {
	case domain.QuarantinePending:
		err = q.queue.MarkQuarantined(ctx, m.ID, now)
	case domain.QuarantineRestorePending:
		err = q.queue.MarkRestored(ctx, m.ID)
	case domain.QuarantinePurgePending:
		err = q.queue.MarkPurgedQuarantine(ctx, m.ID, now)
	default:
		return true, fmt.Errorf("quarantine job %s in unexpected state %q", m.ID, m.QuarantineState)
	}
	if errors.Is(err, domain.ErrMediaStateChanged) {
		// Changed under us (e.g. a late processing result added variants); it is due again.
		q.log.Info("social media quarantine job superseded", "media_id", m.ID, "state", m.QuarantineState)
		return true, nil
	}
	return true, err
}

func (q *MediaQuarantiner) run(ctx context.Context, m domain.MediaObject) error {
	keys := mediaObjectKeys(m)
	for _, key := range keys {
		var err error
		switch m.QuarantineState {
		case domain.QuarantinePending:
			err = q.move(ctx, key, QuarantineKey(key))
		case domain.QuarantineRestorePending:
			err = q.move(ctx, QuarantineKey(key), key)
		case domain.QuarantinePurgePending:
			err = q.remove(ctx, QuarantineKey(key))
			// A result a late processing worker wrote after the move.
			if err == nil {
				err = q.remove(ctx, key)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// move copies src to dst and deletes src. A missing source means the key was
// already moved by an interrupted run or never existed; both are fine.
func (q *MediaQuarantiner) move(ctx context.Context, src, dst string) error {
	if err := q.objects.Copy(ctx, src, dst); err != nil {
		if errors.Is(err, storage.ErrObjectNotFound) {
			return nil
		}
		return fmt.Errorf("copy %s: %w", src, err)
	}
	return q.remove(ctx, src)
}

func (q *MediaQuarantiner) remove(ctx context.Context, key string) error {
	if err := q.objects.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrObjectNotFound) {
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
