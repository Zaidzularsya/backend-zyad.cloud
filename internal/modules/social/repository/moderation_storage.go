package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/social/domain"
)

// StorageUsage splits the bytes still in the bucket: active (not in
// quarantine) and quarantine (moving to, held in, or leaving quarantine).
// Their sum equals MediaRepository.TotalBytes.
func (r *ModerationRepository) StorageUsage(ctx context.Context) (active, quarantine int64, err error) {
	err = r.db.QueryRow(ctx, `
		SELECT COALESCE(SUM(size_bytes) FILTER (WHERE quarantine_state = 'none'), 0)::bigint,
		       COALESCE(SUM(size_bytes) FILTER (WHERE quarantine_state <> 'none'), 0)::bigint
		FROM social_media_objects WHERE status <> 'deleted'`).Scan(&active, &quarantine)
	if err != nil {
		return 0, 0, fmt.Errorf("sum social storage usage: %w", err)
	}
	return active, quarantine, nil
}

// RecordStorageAlert inserts the (threshold, date) dedup row and reports
// whether it is new, i.e. whether this caller should send the warning.
func (r *ModerationRepository) RecordStorageAlert(ctx context.Context, threshold int, date time.Time) (bool, error) {
	tag, err := r.db.Exec(ctx, `
		INSERT INTO social_storage_alerts (threshold, alert_date) VALUES ($1, $2::date)
		ON CONFLICT (threshold, alert_date) DO NOTHING`, threshold, date)
	if err != nil {
		return false, fmt.Errorf("record storage alert: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// DeleteStorageAlert releases a dedup row so a failed notification is retried.
func (r *ModerationRepository) DeleteStorageAlert(ctx context.Context, threshold int, date time.Time) error {
	if _, err := r.db.Exec(ctx, `DELETE FROM social_storage_alerts WHERE threshold = $1 AND alert_date = $2::date`, threshold, date); err != nil {
		return fmt.Errorf("delete storage alert: %w", err)
	}
	return nil
}

// UserQuotaOverride returns the user's media quota override (nil = default).
// An unknown or deleted user is ErrSocialUserNotFound.
func (r *ModerationRepository) UserQuotaOverride(ctx context.Context, userID string) (*int64, error) {
	var override *int64
	err := r.db.QueryRow(ctx, `
		SELECT s.media_quota_bytes
		FROM users u LEFT JOIN social_user_states s ON s.user_id = u.id
		WHERE u.id = $1::uuid AND u.deleted_at IS NULL`, userID).Scan(&override)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrSocialUserNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read user quota: %w", err)
	}
	return override, nil
}

// SetUserQuota stores the override (nil = back to default) and writes the audit
// row with the old and new value. The upsert never touches the suspension columns.
func (r *ModerationRepository) SetUserQuota(ctx context.Context, userID, actorID, reason string, quota *int64, now time.Time) error {
	return r.inTx(ctx, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid AND deleted_at IS NULL)`, userID).Scan(&exists); err != nil {
			return fmt.Errorf("check user: %w", err)
		}
		if !exists {
			return domain.ErrSocialUserNotFound
		}
		var previous *int64
		if err := tx.QueryRow(ctx, `SELECT media_quota_bytes FROM social_user_states WHERE user_id = $1::uuid FOR UPDATE`, userID).Scan(&previous); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read previous quota: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO social_user_states (user_id, state, media_quota_bytes, created_at, updated_at)
			VALUES ($1::uuid, 'active', $2, $3, $3)
			ON CONFLICT (user_id) DO UPDATE SET media_quota_bytes = EXCLUDED.media_quota_bytes, updated_at = EXCLUDED.updated_at`,
			userID, quota, now); err != nil {
			return fmt.Errorf("set user quota: %w", err)
		}
		return writeModerationAudit(ctx, tx, moderationAudit{event: domain.AuditUserQuotaChanged, actor: actorID, targetUser: userID,
			targetType: domain.ReportTargetUser, targetID: userID, reason: reason,
			extra: map[string]any{"previous_quota_bytes": previous, "quota_bytes": quota}})
	})
}

// ListQuarantine lists posts that have media in quarantine or moving through
// it, newest first, keyset on (deleted_at, post_id). deleted_at is the author's
// deletion time, else the moderation time; deleted_by follows the same rule.
func (r *ModerationRepository) ListQuarantine(ctx context.Context, f domain.QuarantineFilter) ([]domain.QuarantineItem, error) {
	var afterAt *time.Time
	var afterID *string
	if f.After != nil {
		afterAt, afterID = &f.After.At, &f.After.ID
	}
	rows, err := r.db.Query(ctx, `
		WITH q AS (
			SELECT p.id, p.author_user_id,
			       (p.deleted_at IS NOT NULL) AS by_author,
			       COALESCE(p.deleted_at, p.moderated_at, p.created_at) AS at,
			       count(*)::int AS files, COALESCE(sum(m.size_bytes), 0)::bigint AS bytes,
			       CASE WHEN bool_or(m.quarantine_state = 'purge_pending') THEN 'purge_pending'
			            WHEN bool_or(m.quarantine_state = 'restore_pending') THEN 'restore_pending'
			            WHEN bool_or(m.quarantine_state = 'pending') THEN 'pending'
			            ELSE 'quarantined' END AS state
			FROM social_posts p
			JOIN social_media_objects m ON m.post_id = p.id AND m.status <> 'deleted'
			     AND m.quarantine_state IN ('pending', 'quarantined', 'restore_pending', 'purge_pending')
			WHERE ($1 = '' OR p.author_user_id = NULLIF($1, '')::uuid)
			GROUP BY p.id
		)
		SELECT q.id::text, u.id::text, u.name, u.username, q.by_author, q.at, q.files, q.bytes, q.state
		FROM q JOIN users u ON u.id = q.author_user_id
		WHERE ($2::timestamptz IS NULL OR q.at < $2)
		  AND ($3::timestamptz IS NULL OR (q.at, q.id) < ($3::timestamptz, $4::uuid))
		ORDER BY q.at DESC, q.id DESC
		LIMIT $5`, f.UserID, f.Before, afterAt, afterID, f.Limit)
	if err != nil {
		return nil, fmt.Errorf("list quarantine: %w", err)
	}
	defer rows.Close()
	items := []domain.QuarantineItem{}
	for rows.Next() {
		var it domain.QuarantineItem
		var byAuthor bool
		if err := rows.Scan(&it.PostID, &it.Author.ID, &it.Author.Name, &it.Author.Username, &byAuthor, &it.DeletedAt,
			&it.FileCount, &it.TotalBytes, &it.State); err != nil {
			return nil, err
		}
		it.DeletedAt = it.DeletedAt.UTC()
		it.DeletedBy = domain.DeletedByModerator
		if byAuthor {
			it.DeletedBy = domain.DeletedByAuthor
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// PurgePost queues permanent deletion of the post's quarantined files
// (quarantined -> purge_pending); the quarantine worker does the delete. Files
// still moving (pending, restore_pending, purge_pending) are counted as
// skipped. A post with nothing quarantined (restored, still moving, already
// purging or purged) is ErrQuarantineNotReady and writes no audit row. The post
// row lock serialises this with restore/remove.
func (r *ModerationRepository) PurgePost(ctx context.Context, postID, actorID, reason string, now time.Time) (domain.PurgeResult, error) {
	var res domain.PurgeResult
	err := r.inTx(ctx, func(tx pgx.Tx) error {
		var author string
		err := tx.QueryRow(ctx, `SELECT author_user_id::text FROM social_posts WHERE id = $1::uuid FOR UPDATE`, postID).Scan(&author)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrPostNotFound
		}
		if err != nil {
			return fmt.Errorf("lock post: %w", err)
		}
		var skipped int
		var bytes int64
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE quarantine_state IN ('pending', 'restore_pending', 'purge_pending'))::int,
			       COALESCE(sum(size_bytes) FILTER (WHERE quarantine_state = 'quarantined'), 0)::bigint
			FROM social_media_objects WHERE post_id = $1::uuid AND status <> 'deleted'`, postID).Scan(&skipped, &bytes); err != nil {
			return fmt.Errorf("count quarantined media: %w", err)
		}
		n, err := requestPurge(ctx, tx, postID, now)
		if err != nil {
			return err
		}
		if n == 0 {
			return domain.ErrQuarantineNotReady
		}
		res = domain.PurgeResult{Requested: int(n), Skipped: skipped}
		return writeModerationAudit(ctx, tx, moderationAudit{event: domain.AuditMediaPurged, actor: actorID, targetUser: author,
			targetType: domain.ReportTargetPost, targetID: postID, reason: reason,
			extra: map[string]any{"files": n, "skipped": skipped, "bytes": bytes}})
	})
	if err != nil {
		return domain.PurgeResult{}, err
	}
	return res, nil
}
