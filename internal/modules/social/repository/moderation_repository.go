package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/database"
)

// ModerationRepository serves the moderator queue and actions on social
// content (global tables, no RLS; the caller is authorised by the delivery
// layer). Every action runs in one transaction that also closes the open
// reports of its target and writes the audit_logs row, so a restored post
// starts from zero reports and an action never leaves a half-applied state.
type ModerationRepository struct {
	db *database.Pool
}

func NewModerationRepository(db *database.Pool) *ModerationRepository {
	return &ModerationRepository{db: db}
}

func (r *ModerationRepository) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// closeReports moves every open report of the target to status. An empty actor
// stores resolved_by NULL (automatic closing).
func closeReports(ctx context.Context, tx pgx.Tx, targetType, targetID, status, actor, note string, now time.Time) error {
	if _, err := tx.Exec(ctx, `
		UPDATE social_reports
		SET status = $3, resolved_by = NULLIF($4, '')::uuid, resolved_at = $5, resolution_note = $6
		WHERE target_type = $1 AND target_id = $2::uuid AND status = 'open'`,
		targetType, targetID, status, actor, now, note); err != nil {
		return fmt.Errorf("close reports: %w", err)
	}
	return nil
}

type moderationAudit struct {
	event, actor, targetUser, targetType, targetID, orgID, reason string
	extra                                                         map[string]any
}

func writeModerationAudit(ctx context.Context, tx pgx.Tx, a moderationAudit) error {
	meta := map[string]any{"reason": a.reason, "target_type": a.targetType, "target_id": a.targetID}
	for k, v := range a.extra {
		meta[k] = v
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_logs (module, event, actor_user_id, target_user_id, target_type, target_id, organization_id, metadata, created_at)
		VALUES ('social', $1, NULLIF($2, '')::uuid, NULLIF($3, '')::uuid, $4, $5::uuid, NULLIF($6, '')::uuid, $7, now())`,
		a.event, a.actor, a.targetUser, a.targetType, a.targetID, a.orgID, raw); err != nil {
		return fmt.Errorf("insert moderation audit: %w", err)
	}
	return nil
}

// SetPostState removes (remove=true) or restores a published post. Removing a
// visible/hidden post queues its media for quarantine; restoring a removed one
// queues the media back, while a hidden post never had its media moved. A post
// its author deleted is ErrPostDeletedByAuthor; a post already in the target
// state is ErrModerationStateConflict.
func (r *ModerationRepository) SetPostState(ctx context.Context, postID, actorID, reason string, remove bool, now time.Time) error {
	return r.inTx(ctx, func(tx pgx.Tx) error {
		var author, state string
		var deleted bool
		err := tx.QueryRow(ctx, `
			SELECT author_user_id::text, moderation_state, deleted_at IS NOT NULL
			FROM social_posts WHERE id = $1::uuid AND status = 'published' FOR UPDATE`, postID).Scan(&author, &state, &deleted)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrPostNotFound
		}
		if err != nil {
			return fmt.Errorf("lock post: %w", err)
		}
		if deleted {
			return domain.ErrPostDeletedByAuthor
		}
		next, event := domain.ModerationVisible, domain.AuditPostRestored
		if remove {
			next, event = domain.ModerationRemoved, domain.AuditPostRemoved
		}
		if state == next {
			return domain.ErrModerationStateConflict
		}
		if _, err := tx.Exec(ctx, `
			UPDATE social_posts SET moderation_state = $2, moderated_by = $3::uuid, moderated_at = $4, moderation_reason = $5
			WHERE id = $1::uuid`, postID, next, actorID, now, reason); err != nil {
			return fmt.Errorf("update post moderation: %w", err)
		}
		switch {
		case remove:
			err = requestQuarantine(ctx, tx, postID, now)
		case state == domain.ModerationRemoved:
			err = requestRestore(ctx, tx, postID, now)
		}
		if err != nil {
			return err
		}
		if err := closeReports(ctx, tx, domain.ReportTargetPost, postID, domain.ReportStatusResolved, actorID, reason, now); err != nil {
			return err
		}
		return writeModerationAudit(ctx, tx, moderationAudit{event: event, actor: actorID, targetUser: author,
			targetType: domain.ReportTargetPost, targetID: postID, reason: reason})
	})
}

// SetCommentState removes or restores a comment and keeps the stored counters
// in step (post comment_count, parent reply_count), like author deletion does.
// scopeOrgID is empty for platform moderators; when set, only comments on a
// post published as that organization's page qualify (anything else is
// ErrCommentNotFound) and the audit event is the tenant one.
func (r *ModerationRepository) SetCommentState(ctx context.Context, commentID, actorID, reason string, remove bool, scopeOrgID string, now time.Time) error {
	return r.inTx(ctx, func(tx pgx.Tx) error {
		// Lock order is post, then comment, as in CreateComment/DeleteComment.
		var postID string
		err := tx.QueryRow(ctx, `SELECT post_id::text FROM social_comments WHERE id = $1::uuid`, commentID).Scan(&postID)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrCommentNotFound
		}
		if err != nil {
			return err
		}
		var pageOrg *string
		if err := tx.QueryRow(ctx, `SELECT page_organization_id::text FROM social_posts WHERE id = $1::uuid FOR UPDATE`, postID).Scan(&pageOrg); err != nil {
			return fmt.Errorf("lock post: %w", err)
		}
		if scopeOrgID != "" && (pageOrg == nil || *pageOrg != scopeOrgID) {
			return domain.ErrCommentNotFound
		}
		var author, state string
		var parent *string
		err = tx.QueryRow(ctx, `
			SELECT author_user_id::text, parent_comment_id::text, moderation_state
			FROM social_comments WHERE id = $1::uuid AND deleted_at IS NULL FOR UPDATE`, commentID).Scan(&author, &parent, &state)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrCommentNotFound
		}
		if err != nil {
			return err
		}
		next, event, delta := domain.ModerationVisible, domain.AuditCommentRestored, 1
		if remove {
			next, event, delta = domain.ModerationRemoved, domain.AuditCommentRemoved, -1
			if scopeOrgID != "" {
				event = domain.AuditCommentRemovedByTenant
			}
		}
		if state == next {
			if scopeOrgID != "" {
				return domain.ErrCommentNotFound
			}
			return domain.ErrModerationStateConflict
		}
		if _, err := tx.Exec(ctx, `
			UPDATE social_comments SET moderation_state = $2, moderated_by = $3::uuid, moderated_at = $4, moderation_reason = $5
			WHERE id = $1::uuid`, commentID, next, actorID, now, reason); err != nil {
			return fmt.Errorf("update comment moderation: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE social_posts SET comment_count = comment_count + $2 WHERE id = $1::uuid`, postID, delta); err != nil {
			return fmt.Errorf("update comment_count: %w", err)
		}
		if parent != nil {
			if _, err := tx.Exec(ctx, `UPDATE social_comments SET reply_count = reply_count + $2 WHERE id = $1::uuid`, *parent, delta); err != nil {
				return fmt.Errorf("update reply_count: %w", err)
			}
		}
		if err := closeReports(ctx, tx, domain.ReportTargetComment, commentID, domain.ReportStatusResolved, actorID, reason, now); err != nil {
			return err
		}
		return writeModerationAudit(ctx, tx, moderationAudit{event: event, actor: actorID, targetUser: author,
			targetType: domain.ReportTargetComment, targetID: commentID, orgID: scopeOrgID, reason: reason,
			extra: map[string]any{"post_id": postID}})
	})
}

// Suspend upserts the user's state as suspended; until nil means no end.
func (r *ModerationRepository) Suspend(ctx context.Context, userID, actorID, reason string, until *time.Time, now time.Time) error {
	return r.inTx(ctx, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid AND deleted_at IS NULL)`, userID).Scan(&exists); err != nil {
			return fmt.Errorf("check user: %w", err)
		}
		if !exists {
			return domain.ErrSocialUserNotFound
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO social_user_states (user_id, state, reason, until, actor_user_id, created_at, updated_at)
			VALUES ($1::uuid, 'suspended', $2, $3, $4::uuid, $5, $5)
			ON CONFLICT (user_id) DO UPDATE
			SET state = 'suspended', reason = EXCLUDED.reason, until = EXCLUDED.until,
			    actor_user_id = EXCLUDED.actor_user_id, updated_at = EXCLUDED.updated_at`,
			userID, reason, until, actorID, now); err != nil {
			return fmt.Errorf("suspend user: %w", err)
		}
		if err := closeReports(ctx, tx, domain.ReportTargetUser, userID, domain.ReportStatusResolved, actorID, reason, now); err != nil {
			return err
		}
		extra := map[string]any{}
		if until != nil {
			extra["until"] = until.UTC()
		}
		return writeModerationAudit(ctx, tx, moderationAudit{event: domain.AuditUserSuspended, actor: actorID, targetUser: userID,
			targetType: domain.ReportTargetUser, targetID: userID, reason: reason, extra: extra})
	})
}

// Unsuspend returns the user to active; a user that is not suspended is ErrModerationStateConflict.
func (r *ModerationRepository) Unsuspend(ctx context.Context, userID, actorID, reason string, now time.Time) error {
	return r.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE social_user_states
			SET state = 'active', reason = $2, until = NULL, actor_user_id = $3::uuid, updated_at = $4
			WHERE user_id = $1::uuid AND state = 'suspended'`, userID, reason, actorID, now)
		if err != nil {
			return fmt.Errorf("unsuspend user: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrModerationStateConflict
		}
		if err := closeReports(ctx, tx, domain.ReportTargetUser, userID, domain.ReportStatusResolved, actorID, reason, now); err != nil {
			return err
		}
		return writeModerationAudit(ctx, tx, moderationAudit{event: domain.AuditUserUnsuspended, actor: actorID, targetUser: userID,
			targetType: domain.ReportTargetUser, targetID: userID, reason: reason})
	})
}

// DismissReport dismisses the given open report and every other open report on
// the same target; the target itself is left as it is.
func (r *ModerationRepository) DismissReport(ctx context.Context, reportID, actorID, reason string, now time.Time) error {
	return r.inTx(ctx, func(tx pgx.Tx) error {
		var targetType, targetID string
		err := tx.QueryRow(ctx, `
			SELECT target_type, target_id::text FROM social_reports WHERE id = $1::uuid AND status = 'open' FOR UPDATE`, reportID).
			Scan(&targetType, &targetID)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrReportNotFound
		}
		if err != nil {
			return fmt.Errorf("lock report: %w", err)
		}
		if targetType == domain.ReportTargetPost {
			// An auto-hidden post needs an explicit restore or remove; dismissing would leave it
			// hidden with no open report and out of the queue.
			var state string
			if err := tx.QueryRow(ctx, `SELECT moderation_state FROM social_posts WHERE id = $1::uuid FOR UPDATE`, targetID).Scan(&state); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("lock post: %w", err)
			} else if err == nil && state == domain.ModerationHidden {
				return domain.ErrModerationStateConflict
			}
		}
		if err := closeReports(ctx, tx, targetType, targetID, domain.ReportStatusDismissed, actorID, reason, now); err != nil {
			return err
		}
		return writeModerationAudit(ctx, tx, moderationAudit{event: domain.AuditReportDismissed, actor: actorID,
			targetType: targetType, targetID: targetID, reason: reason, extra: map[string]any{"report_id": reportID}})
	})
}

// Summary counts targets with open reports and posts waiting for review.
func (r *ModerationRepository) Summary(ctx context.Context) (domain.ModerationSummary, error) {
	var s domain.ModerationSummary
	err := r.db.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM (SELECT DISTINCT target_type, target_id FROM social_reports WHERE status = 'open') t)::int,
		       (SELECT count(*) FROM social_posts WHERE moderation_state = 'hidden_pending_review' AND deleted_at IS NULL)::int`).
		Scan(&s.OpenReports, &s.HiddenPendingReview)
	if err != nil {
		return s, fmt.Errorf("moderation summary: %w", err)
	}
	return s, nil
}

// MediaForContent returns a photo attached to a post whose variants exist,
// whatever its quarantine state (the service picks the object key).
func (r *ModerationRepository) MediaForContent(ctx context.Context, mediaID string) (domain.MediaObject, error) {
	rows, err := r.db.Query(ctx, `
		SELECT `+mediaColumns+` FROM social_media_objects
		WHERE id = $1::uuid AND post_id IS NOT NULL AND key_1080 IS NOT NULL AND key_320 IS NOT NULL`, mediaID)
	if err != nil {
		return domain.MediaObject{}, fmt.Errorf("load media: %w", err)
	}
	m, err := pgx.CollectExactlyOneRow(rows, scanMedia)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.MediaObject{}, domain.ErrMediaNotFound
	}
	if err != nil {
		return domain.MediaObject{}, fmt.Errorf("load media: %w", err)
	}
	return m, nil
}

// ListQueue returns reports grouped per target, newest report first, keyset on
// (latest_report_at, target_id). Target summaries are loaded in one query per type.
func (r *ModerationRepository) ListQueue(ctx context.Context, f domain.QueueFilter) ([]domain.QueueItem, error) {
	var afterAt *time.Time
	var afterID *string
	if f.After != nil {
		afterAt, afterID = &f.After.At, &f.After.ID
	}
	rows, err := r.db.Query(ctx, `
		SELECT r.target_type, r.target_id::text, count(*)::int, max(r.created_at) AS latest, array_agg(r.reason)
		FROM social_reports r
		WHERE r.status = $1 AND ($2 = '' OR r.target_type = $2)
		GROUP BY r.target_type, r.target_id
		HAVING $3::timestamptz IS NULL OR (max(r.created_at), r.target_id) < ($3::timestamptz, $4::uuid)
		ORDER BY latest DESC, r.target_id DESC
		LIMIT $5`, f.Status, f.TargetType, afterAt, afterID, f.Limit)
	if err != nil {
		return nil, fmt.Errorf("list moderation queue: %w", err)
	}
	defer rows.Close()
	items := []domain.QueueItem{}
	ids := map[string][]string{}
	for rows.Next() {
		var it domain.QueueItem
		var reasons []string
		if err := rows.Scan(&it.TargetType, &it.TargetID, &it.ReportCount, &it.LatestReportAt, &reasons); err != nil {
			return nil, err
		}
		it.LatestReportAt = it.LatestReportAt.UTC()
		it.Reasons = map[string]int{}
		for _, reason := range reasons {
			it.Reasons[reason]++
		}
		items = append(items, it)
		ids[it.TargetType] = append(ids[it.TargetType], it.TargetID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for typ, list := range ids {
		sums, err := r.summaries(ctx, typ, list)
		if err != nil {
			return nil, err
		}
		for i := range items {
			if items[i].TargetType == typ {
				items[i].Target = sums[items[i].TargetID]
			}
		}
	}
	return items, nil
}

// summaryQueries select (id, excerpt, author id, name, username, state, photo count) per target type.
var summaryQueries = map[string]string{
	domain.ReportTargetPost: `
		SELECT p.id::text, left(COALESCE(p.body, ''), 200), u.id::text, u.name, u.username, p.moderation_state,
		       (SELECT count(*) FROM social_media_objects m WHERE m.post_id = p.id AND m.status = 'ready' AND m.quarantine_state <> 'purged')::int
		FROM social_posts p JOIN users u ON u.id = p.author_user_id WHERE p.id = ANY($1::uuid[])`,
	domain.ReportTargetComment: `
		SELECT c.id::text, left(COALESCE(c.body, ''), 200), u.id::text, u.name, u.username, c.moderation_state, 0
		FROM social_comments c JOIN users u ON u.id = c.author_user_id WHERE c.id = ANY($1::uuid[])`,
	domain.ReportTargetUser: `
		SELECT u.id::text, '', u.id::text, u.name, u.username,
		       CASE WHEN ` + "EXISTS (SELECT 1 FROM social_user_states s WHERE s.user_id = u.id AND s.state = 'suspended' AND (s.until IS NULL OR s.until > now()))" + ` THEN 'suspended' ELSE 'active' END, 0
		FROM users u WHERE u.id = ANY($1::uuid[])`,
}

func (r *ModerationRepository) summaries(ctx context.Context, targetType string, ids []string) (map[string]domain.TargetSummary, error) {
	rows, err := r.db.Query(ctx, summaryQueries[targetType], ids)
	if err != nil {
		return nil, fmt.Errorf("load target summaries: %w", err)
	}
	defer rows.Close()
	out := map[string]domain.TargetSummary{}
	for rows.Next() {
		var id string
		var s domain.TargetSummary
		var a domain.TargetPerson
		if err := rows.Scan(&id, &s.Excerpt, &a.ID, &a.Name, &a.Username, &s.ModerationState, &s.PhotoCount); err != nil {
			return nil, err
		}
		s.Author = &a
		out[id] = s
	}
	return out, rows.Err()
}

// GetTarget returns the full content, reports and moderation history of a
// target, whatever its state (removed, hidden or deleted by the author).
func (r *ModerationRepository) GetTarget(ctx context.Context, targetType, targetID string) (domain.TargetDetail, error) {
	d := domain.TargetDetail{TargetType: targetType, TargetID: targetID, Photos: []domain.TargetPhoto{}}
	var a domain.TargetPerson
	var err error
	switch targetType {
	case domain.ReportTargetPost:
		var pageOrg, pageName *string
		err = r.db.QueryRow(ctx, `
			SELECT COALESCE(p.body, ''), u.id::text, u.name, u.username, p.moderation_state, p.deleted_at IS NOT NULL,
			       p.page_organization_id::text, sp.display_name
			FROM social_posts p JOIN users u ON u.id = p.author_user_id
			LEFT JOIN social_pages sp ON sp.organization_id = p.page_organization_id
			WHERE p.id = $1::uuid`, targetID).Scan(&d.Body, &a.ID, &a.Name, &a.Username, &d.ModerationState, &d.DeletedByAuthor, &pageOrg, &pageName)
		if pageOrg != nil && pageName != nil {
			d.Page = &domain.TargetPage{OrganizationID: *pageOrg, Name: *pageName}
		}
		err = notFoundAs(err, domain.ErrPostNotFound)
	case domain.ReportTargetComment:
		err = r.db.QueryRow(ctx, `
			SELECT c.body, u.id::text, u.name, u.username, c.moderation_state, c.deleted_at IS NOT NULL, c.post_id::text
			FROM social_comments c JOIN users u ON u.id = c.author_user_id
			WHERE c.id = $1::uuid`, targetID).Scan(&d.Body, &a.ID, &a.Name, &a.Username, &d.ModerationState, &d.DeletedByAuthor, &d.PostID)
		err = notFoundAs(err, domain.ErrCommentNotFound)
	case domain.ReportTargetUser:
		err = r.db.QueryRow(ctx, `
			SELECT u.id::text, u.name, u.username,
			       CASE WHEN `+suspendedUserSQL("u.id")+` THEN 'suspended' ELSE 'active' END
			FROM users u WHERE u.id = $1::uuid`, targetID).Scan(&a.ID, &a.Name, &a.Username, &d.ModerationState)
		err = notFoundAs(err, domain.ErrSocialUserNotFound)
	default:
		return d, domain.ErrModerationInvalid
	}
	if err != nil {
		return domain.TargetDetail{}, err
	}
	d.Author = &a

	if targetType == domain.ReportTargetPost {
		if d.Photos, err = r.targetPhotos(ctx, targetID); err != nil {
			return domain.TargetDetail{}, err
		}
	}
	if d.Reports, err = r.targetReports(ctx, targetType, targetID); err != nil {
		return domain.TargetDetail{}, err
	}
	if d.History, err = r.targetHistory(ctx, targetType, targetID); err != nil {
		return domain.TargetDetail{}, err
	}
	return d, nil
}

func notFoundAs(err, notFound error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound
	}
	if err != nil {
		return fmt.Errorf("load moderation target: %w", err)
	}
	return nil
}

func (r *ModerationRepository) targetPhotos(ctx context.Context, postID string) ([]domain.TargetPhoto, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id::text, kind, COALESCE(width, 0), COALESCE(height, 0), quarantine_state
		FROM social_media_objects
		WHERE post_id = $1::uuid AND status = 'ready' AND quarantine_state <> 'purged' AND key_1080 IS NOT NULL AND key_320 IS NOT NULL
		ORDER BY position`, postID)
	if err != nil {
		return nil, fmt.Errorf("load target photos: %w", err)
	}
	defer rows.Close()
	out := []domain.TargetPhoto{}
	for rows.Next() {
		var p domain.TargetPhoto
		if err := rows.Scan(&p.ID, &p.Kind, &p.Width, &p.Height, &p.QuarantineState); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *ModerationRepository) targetReports(ctx context.Context, targetType, targetID string) ([]domain.ReportEntry, error) {
	rows, err := r.db.Query(ctx, `
		SELECT r.id::text, u.id::text, u.name, r.reason, r.note, r.status, r.created_at, r.resolved_at, r.resolution_note
		FROM social_reports r JOIN users u ON u.id = r.reporter_user_id
		WHERE r.target_type = $1 AND r.target_id = $2::uuid
		ORDER BY r.created_at DESC, r.id DESC`, targetType, targetID)
	if err != nil {
		return nil, fmt.Errorf("load target reports: %w", err)
	}
	defer rows.Close()
	out := []domain.ReportEntry{}
	for rows.Next() {
		var e domain.ReportEntry
		if err := rows.Scan(&e.ID, &e.ReporterID, &e.ReporterName, &e.Reason, &e.Note, &e.Status, &e.CreatedAt, &e.ResolvedAt, &e.ResolutionNote); err != nil {
			return nil, err
		}
		e.CreatedAt = e.CreatedAt.UTC()
		if e.ResolvedAt != nil {
			t := e.ResolvedAt.UTC()
			e.ResolvedAt = &t
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

const moderationHistoryLimit = 50

func (r *ModerationRepository) targetHistory(ctx context.Context, targetType, targetID string) ([]domain.ModerationEvent, error) {
	rows, err := r.db.Query(ctx, `
		SELECT a.event, a.actor_user_id::text, u.name, COALESCE(a.metadata->>'reason', ''), a.created_at
		FROM audit_logs a LEFT JOIN users u ON u.id = a.actor_user_id
		WHERE a.module = 'social' AND a.target_type = $1 AND a.target_id = $2::uuid AND a.event LIKE 'social.%'
		ORDER BY a.created_at DESC, a.id DESC
		LIMIT $3`, targetType, targetID, moderationHistoryLimit)
	if err != nil {
		return nil, fmt.Errorf("load moderation history: %w", err)
	}
	defer rows.Close()
	out := []domain.ModerationEvent{}
	for rows.Next() {
		var e domain.ModerationEvent
		if err := rows.Scan(&e.Event, &e.ActorUserID, &e.ActorName, &e.Reason, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.CreatedAt = e.CreatedAt.UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}
