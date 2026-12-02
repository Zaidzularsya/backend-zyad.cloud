package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/database"
)

// ReportRepository reads/writes social_reports (global table, no RLS) and, for
// post targets, flips social_posts.moderation_state on auto-hide.
type ReportRepository struct {
	db *database.Pool
}

func NewReportRepository(db *database.Pool) *ReportRepository {
	return &ReportRepository{db: db}
}

// Create files a report in one transaction. The target must be visible to the
// reporter (same predicates as reading it), else the not-found error of its
// kind; reporting own content is ErrReportSelf. A repeat of an open report
// returns the existing row with created=false. For a post the row is locked
// FOR UPDATE, then the distinct open reporters whose accounts are at least
// ReporterMinAge old are counted; reaching AutoHideReporters flips a visible
// post to hidden_pending_review and reports autoHidden=true (once per transition,
// because a hidden post is no longer visible to new reporters).
func (r *ReportRepository) Create(ctx context.Context, in domain.ReportInput, now time.Time) (domain.Report, bool, bool, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return domain.Report{}, false, false, err
	}
	defer tx.Rollback(context.Background())

	author, excerpt, err := lockReportTarget(ctx, tx, in)
	if err != nil {
		return domain.Report{}, false, false, err
	}
	if author == in.ReporterID {
		return domain.Report{}, false, false, domain.ErrReportSelf
	}

	// DO UPDATE (a no-op) instead of DO NOTHING so the existing row comes back
	// in the same statement; xmax = 0 tells a fresh insert from a conflict.
	rep := domain.Report{TargetType: in.TargetType, TargetID: in.TargetID}
	var created bool
	err = tx.QueryRow(ctx, `
		INSERT INTO social_reports (reporter_user_id, target_type, target_id, reason, note, created_at)
		VALUES ($1::uuid, $2, $3::uuid, $4, $5, $6)
		ON CONFLICT (reporter_user_id, target_type, target_id) WHERE status = 'open'
		DO UPDATE SET reason = social_reports.reason
		RETURNING id::text, reason, note, status, created_at, (xmax = 0)`,
		in.ReporterID, in.TargetType, in.TargetID, in.Reason, in.Note, now).
		Scan(&rep.ID, &rep.Reason, &rep.Note, &rep.Status, &rep.CreatedAt, &created)
	if err != nil {
		return domain.Report{}, false, false, fmt.Errorf("insert report: %w", err)
	}

	autoHidden := false
	if in.TargetType == domain.ReportTargetPost {
		autoHidden, err = autoHidePost(ctx, tx, in.TargetID, now, &rep)
		if err != nil {
			return domain.Report{}, false, false, err
		}
		rep.TargetExcerpt = excerpt
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Report{}, false, false, err
	}
	return rep, created, autoHidden, nil
}

// lockReportTarget returns the content author (the user itself for user
// targets) when the target is visible to the reporter, plus a post excerpt.
func lockReportTarget(ctx context.Context, tx pgx.Tx, in domain.ReportInput) (author, excerpt string, err error) {
	var q string
	var notFound error
	switch in.TargetType {
	case domain.ReportTargetPost:
		q = `SELECT p.author_user_id::text, left(COALESCE(p.body, ''), 200)
			FROM social_posts p JOIN users u ON u.id = p.author_user_id
			WHERE p.id = $1::uuid AND ` + visiblePostSQL + ` AND ` + blockedPairSQL("$2::uuid", "p.author_user_id") + `
			FOR UPDATE OF p`
		notFound = domain.ErrPostNotFound
	case domain.ReportTargetComment:
		q = `SELECT c.author_user_id::text, ''
			FROM social_comments c
			JOIN social_posts p ON p.id = c.post_id
			JOIN users u ON u.id = p.author_user_id
			WHERE c.id = $1::uuid AND c.deleted_at IS NULL AND c.moderation_state = 'visible' AND ` + commentVisibleSQL("$2::uuid")
		notFound = domain.ErrCommentNotFound
	case domain.ReportTargetUser:
		q = `SELECT u.id::text, ''
			FROM users u
			WHERE u.id = $1::uuid AND u.status = 'active' AND NOT ` + suspendedUserSQL("u.id") + ` AND ` + blockedPairSQL("$2::uuid", "u.id")
		notFound = domain.ErrSocialUserNotFound
	default:
		return "", "", domain.ErrReportInvalid
	}
	err = tx.QueryRow(ctx, q, in.TargetID, in.ReporterID).Scan(&author, &excerpt)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", notFound
	}
	if err != nil {
		return "", "", fmt.Errorf("lock report target: %w", err)
	}
	return author, excerpt, nil
}

// autoHidePost counts eligible reporters of the locked post and hides it at the
// threshold. It stores the count on rep and reports whether this call hid the post.
func autoHidePost(ctx context.Context, tx pgx.Tx, postID string, now time.Time, rep *domain.Report) (bool, error) {
	if err := tx.QueryRow(ctx, `
		SELECT count(DISTINCT r.reporter_user_id)
		FROM social_reports r JOIN users ru ON ru.id = r.reporter_user_id
		WHERE r.target_type = 'post' AND r.target_id = $1::uuid AND r.status = 'open' AND ru.created_at <= $2`,
		postID, now.Add(-domain.ReporterMinAge)).Scan(&rep.EligibleCount); err != nil {
		return false, fmt.Errorf("count eligible reporters: %w", err)
	}
	if rep.EligibleCount < domain.AutoHideReporters {
		return false, nil
	}
	tag, err := tx.Exec(ctx, `
		UPDATE social_posts SET moderation_state = 'hidden_pending_review', moderated_at = $2
		WHERE id = $1::uuid AND moderation_state = 'visible'`, postID, now)
	if err != nil {
		return false, fmt.Errorf("auto-hide post: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
