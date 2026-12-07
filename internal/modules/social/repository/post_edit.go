package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/social/domain"
)

// EditPostInput replaces the body and the attached media of a personal post.
// MediaIDs is the complete list in display order: ids already attached are
// kept (and re-ordered), new ids must be the author's own uploads that are
// still uploading and unattached, and attached ids left out are dropped.
type EditPostInput struct {
	PostID   string
	AuthorID string
	Body     string
	MediaIDs []string
	Now      time.Time
	// Allow runs on the locked post before anything changes (edit window rule);
	// a non-nil error aborts the edit and is returned as is.
	Allow func(domain.Post) error
}

// Edit applies an author's edit in one transaction: it locks the post, stores
// the previous version as a revision, re-attaches the media and stamps
// edited_at. The post stays published; new media appear once processed.
// Dropped media keep post_id (position NULL) and go to quarantine, so a
// moderator can still inspect them. Page posts are ErrPostNotFound here.
func (r *PostRepository) Edit(ctx context.Context, in EditPostInput) (domain.Post, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return domain.Post{}, err
	}
	defer tx.Rollback(context.Background())

	var p domain.Post
	var editCount int
	err = tx.QueryRow(ctx, `
		SELECT id::text, author_user_id::text, body, status, published_at, moderation_state, edit_count
		FROM social_posts
		WHERE id = $1::uuid AND author_user_id = $2::uuid AND deleted_at IS NULL AND page_organization_id IS NULL
		FOR UPDATE`, in.PostID, in.AuthorID).
		Scan(&p.ID, &p.AuthorUserID, &p.Body, &p.Status, &p.PublishedAt, &p.ModerationState, &editCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Post{}, domain.ErrPostNotFound
	}
	if err != nil {
		return domain.Post{}, fmt.Errorf("lock post for edit: %w", err)
	}
	if p.Status != domain.PostPublished || p.ModerationState == domain.ModerationRemoved {
		return domain.Post{}, domain.ErrPostNotEditable
	}
	if in.Allow != nil {
		if err := in.Allow(p); err != nil {
			return domain.Post{}, err
		}
	}

	current, err := attachedMedia(ctx, tx, p.ID)
	if err != nil {
		return domain.Post{}, err
	}
	currentIDs := make([]string, 0, len(current))
	for _, m := range current {
		currentIDs = append(currentIDs, m.id)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO social_post_revisions (post_id, revision, body, media_ids, edited_by, created_at)
		VALUES ($1::uuid, $2, $3, $4::uuid[], $5::uuid, $6)`,
		p.ID, editCount+1, p.Body, currentIDs, in.AuthorID, in.Now); err != nil {
		return domain.Post{}, fmt.Errorf("insert post revision: %w", err)
	}

	wanted := make(map[string]bool, len(in.MediaIDs))
	for _, id := range in.MediaIDs {
		wanted[id] = true
	}
	attached := make(map[string]string, len(current))
	dropped := []string{}
	for _, m := range current {
		attached[m.id] = m.status
		if !wanted[m.id] {
			dropped = append(dropped, m.id)
		}
	}
	// Free every slot first: the (post_id, position) unique key is checked per statement.
	if _, err := tx.Exec(ctx, `
		UPDATE social_media_objects SET position = NULL WHERE post_id = $1::uuid AND position IS NOT NULL`, p.ID); err != nil {
		return domain.Post{}, fmt.Errorf("detach post media: %w", err)
	}
	if len(dropped) > 0 {
		if err := quarantineDropped(ctx, tx, dropped, in.Now); err != nil {
			return domain.Post{}, err
		}
	}
	for pos, id := range in.MediaIDs {
		if status, ok := attached[id]; ok {
			if status == domain.MediaFailed || status == domain.MediaDeleted {
				return domain.Post{}, domain.ErrMediaInvalid
			}
			if _, err := tx.Exec(ctx, `UPDATE social_media_objects SET position = $2 WHERE id = $1::uuid`, id, pos); err != nil {
				return domain.Post{}, fmt.Errorf("reorder media: %w", err)
			}
			continue
		}
		tag, err := tx.Exec(ctx, `
			UPDATE social_media_objects SET post_id = $1::uuid, position = $2, status = 'queued'
			WHERE id = $3::uuid AND owner_user_id = $4::uuid AND status = 'uploading' AND post_id IS NULL
			  AND kind <> 'dm_photo'`,
			p.ID, pos, id, in.AuthorID)
		if err != nil {
			return domain.Post{}, fmt.Errorf("attach media: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return domain.Post{}, domain.ErrMediaInvalid
		}
	}
	if err := checkPostMediaMix(ctx, tx, p.ID); err != nil {
		return domain.Post{}, err
	}

	err = tx.QueryRow(ctx, `
		UPDATE social_posts SET body = $2, edited_at = $3, edit_count = edit_count + 1
		WHERE id = $1::uuid
		RETURNING id::text, author_user_id::text, body, status, failure_reason, like_count, comment_count,
		          created_at, published_at, deleted_at, deleted_by::text, moderation_state, edited_at`,
		p.ID, in.Body, in.Now).
		Scan(&p.ID, &p.AuthorUserID, &p.Body, &p.Status, &p.FailureReason, &p.LikeCount, &p.CommentCount,
			&p.CreatedAt, &p.PublishedAt, &p.DeletedAt, &p.DeletedBy, &p.ModerationState, &p.EditedAt)
	if err != nil {
		return domain.Post{}, fmt.Errorf("update edited post: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Post{}, err
	}
	return p, nil
}

// checkPostMediaMix enforces "1-4 photos or exactly 1 video" on the media
// attached to the post (position set) inside the attaching transaction.
func checkPostMediaMix(ctx context.Context, tx pgx.Tx, postID string) error {
	rows, err := tx.Query(ctx, `
		SELECT kind FROM social_media_objects
		WHERE post_id = $1::uuid AND position IS NOT NULL
		ORDER BY position`, postID)
	if err != nil {
		return fmt.Errorf("load post media kinds: %w", err)
	}
	kinds, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("load post media kinds: %w", err)
	}
	return domain.CheckMediaMix(kinds)
}

type attachedMediaRow struct{ id, status string }

func attachedMedia(ctx context.Context, tx pgx.Tx, postID string) ([]attachedMediaRow, error) {
	rows, err := tx.Query(ctx, `
		SELECT id::text, status FROM social_media_objects
		WHERE post_id = $1::uuid AND position IS NOT NULL
		ORDER BY position`, postID)
	if err != nil {
		return nil, fmt.Errorf("load post media: %w", err)
	}
	defer rows.Close()
	out := []attachedMediaRow{}
	for rows.Next() {
		var m attachedMediaRow
		if err := rows.Scan(&m.id, &m.status); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// quarantineDropped queues media dropped by an edit for the move to
// quarantine, like requestQuarantine does for a deleted post. Failed objects
// are left to their own purge schedule.
func quarantineDropped(ctx context.Context, tx pgx.Tx, ids []string, now time.Time) error {
	if _, err := tx.Exec(ctx, `
		UPDATE social_media_objects
		SET quarantine_state = 'pending', quarantine_next_at = $2, quarantine_attempts = 0, purge_after = NULL,
		    quarantine_token = quarantine_token + 1
		WHERE id = ANY($1::uuid[]) AND quarantine_state = 'none' AND status NOT IN ('deleted', 'failed')`,
		ids, now); err != nil {
		return fmt.Errorf("quarantine dropped media: %w", err)
	}
	return nil
}

// ListRevisions returns the post's revisions, oldest first (moderators only).
func (r *PostRepository) ListRevisions(ctx context.Context, postID string) ([]domain.PostRevision, error) {
	rows, err := r.db.Query(ctx, `
		SELECT revision, body, media_ids::text[], edited_by::text, created_at
		FROM social_post_revisions WHERE post_id = $1::uuid ORDER BY revision`, postID)
	if err != nil {
		return nil, fmt.Errorf("list post revisions: %w", err)
	}
	defer rows.Close()
	out := []domain.PostRevision{}
	for rows.Next() {
		var rev domain.PostRevision
		if err := rows.Scan(&rev.Revision, &rev.Body, &rev.MediaIDs, &rev.EditedBy, &rev.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, rev)
	}
	return out, rows.Err()
}
