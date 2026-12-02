package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"zyad.cloud/internal/modules/social/domain"
)

type sqlExecer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// requestQuarantine queues the media of a deleted post for the move to
// quarantine. purge_after is cleared: media of deleted posts is never purged
// automatically. Media still processing is included; the mover only moves keys
// that exist and MarkReady re-queues a result that lands later.
func requestQuarantine(ctx context.Context, db sqlExecer, postID string, now time.Time) error {
	if _, err := db.Exec(ctx, `
		UPDATE social_media_objects
		SET quarantine_state = 'pending', quarantine_next_at = $2, quarantine_attempts = 0, purge_after = NULL
		WHERE post_id = $1::uuid AND quarantine_state = 'none' AND status <> 'deleted'`, postID, now); err != nil {
		return fmt.Errorf("request media quarantine: %w", err)
	}
	return nil
}

// RequestQuarantine moves none -> pending for the media of postID.
func (r *MediaRepository) RequestQuarantine(ctx context.Context, postID string, now time.Time) error {
	return requestQuarantine(ctx, r.db, postID, now)
}

// RequestRestore queues the move back to the public keys (quarantined or still
// pending -> restore_pending).
func (r *MediaRepository) RequestRestore(ctx context.Context, postID string, now time.Time) error {
	return r.request(ctx, `
		UPDATE social_media_objects
		SET quarantine_state = 'restore_pending', quarantine_next_at = $2, quarantine_attempts = 0
		WHERE post_id = $1::uuid AND quarantine_state IN ('quarantined', 'pending')`, postID, now)
}

// RequestPurge queues permanent deletion of the quarantined objects (quarantined -> purge_pending).
func (r *MediaRepository) RequestPurge(ctx context.Context, postID string, now time.Time) error {
	return r.request(ctx, `
		UPDATE social_media_objects
		SET quarantine_state = 'purge_pending', quarantine_next_at = $2, quarantine_attempts = 0
		WHERE post_id = $1::uuid AND quarantine_state = 'quarantined'`, postID, now)
}

func (r *MediaRepository) request(ctx context.Context, sql, postID string, now time.Time) error {
	if _, err := r.db.Exec(ctx, sql, postID, now); err != nil {
		return fmt.Errorf("request media quarantine change: %w", err)
	}
	return nil
}

// ClaimQuarantineJob leases one due job. The lease is expressed by pushing
// quarantine_next_at forward, so a crashed worker's job becomes due again.
func (r *MediaRepository) ClaimQuarantineJob(ctx context.Context, now time.Time, lease time.Duration) (domain.MediaObject, bool, error) {
	rows, err := r.db.Query(ctx, `
		WITH next AS (
			SELECT id FROM social_media_objects
			WHERE quarantine_state IN ('pending', 'restore_pending', 'purge_pending') AND quarantine_next_at <= $1
			ORDER BY quarantine_next_at, id
			LIMIT 1
			FOR UPDATE SKIP LOCKED
		)
		UPDATE social_media_objects
		SET quarantine_next_at = $2, quarantine_attempts = quarantine_attempts + 1
		WHERE id = (SELECT id FROM next)
		RETURNING `+mediaColumns, now, now.Add(lease))
	if err != nil {
		return domain.MediaObject{}, false, fmt.Errorf("claim quarantine job: %w", err)
	}
	m, err := pgx.CollectExactlyOneRow(rows, scanMedia)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.MediaObject{}, false, nil
	}
	if err != nil {
		return domain.MediaObject{}, false, fmt.Errorf("claim quarantine job: %w", err)
	}
	return m, true, nil
}

// MarkQuarantined completes a pending move. quarantine_attempts > 0 means the
// row is still held by a claim; MarkReady zeroes it when new variants appeared
// mid-move, which makes this call return ErrMediaStateChanged so the row is moved again.
func (r *MediaRepository) MarkQuarantined(ctx context.Context, id string, now time.Time) error {
	return r.mark(ctx, `
		UPDATE social_media_objects
		SET quarantine_state = 'quarantined', quarantined_at = $2, quarantine_next_at = NULL, quarantine_attempts = 0
		WHERE id = $1::uuid AND quarantine_state = 'pending' AND quarantine_attempts > 0`, id, now)
}

// MarkRestored completes a restore: the media is public-eligible again.
func (r *MediaRepository) MarkRestored(ctx context.Context, id string) error {
	return r.mark(ctx, `
		UPDATE social_media_objects
		SET quarantine_state = 'none', quarantined_at = NULL, quarantine_next_at = NULL, quarantine_attempts = 0
		WHERE id = $1::uuid AND quarantine_state = 'restore_pending'`, id)
}

// MarkPurgedQuarantine completes a purge; status becomes deleted so the bytes leave TotalBytes.
func (r *MediaRepository) MarkPurgedQuarantine(ctx context.Context, id string, now time.Time) error {
	return r.mark(ctx, `
		UPDATE social_media_objects
		SET quarantine_state = 'purged', status = 'deleted', deleted_at = $2, quarantine_next_at = NULL, quarantine_attempts = 0
		WHERE id = $1::uuid AND quarantine_state = 'purge_pending'`, id, now)
}

// MarkQuarantineRetry reschedules a failed job at the given time; attempt is
// the value ClaimQuarantineJob returned. The attempt counter is kept so the
// backoff keeps growing.
func (r *MediaRepository) MarkQuarantineRetry(ctx context.Context, id string, attempt int, at time.Time) error {
	return r.mark(ctx, `
		UPDATE social_media_objects SET quarantine_next_at = $2
		WHERE id = $1::uuid AND quarantine_state IN ('pending', 'restore_pending', 'purge_pending')
		  AND quarantine_attempts = $3`, id, at, attempt)
}

func (r *MediaRepository) mark(ctx context.Context, sql string, args ...any) error {
	tag, err := r.db.Exec(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("mark media quarantine: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrMediaStateChanged
	}
	return nil
}
