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

// InteractionRepository reads/writes social_post_likes and social_comments.
// Every counter on social_posts / social_comments changes in the same
// transaction as its row, with the post row locked FOR UPDATE so concurrent
// writers serialize per post.
type InteractionRepository struct {
	db *database.Pool
}

func NewInteractionRepository(db *database.Pool) *InteractionRepository {
	return &InteractionRepository{db: db}
}

// lockVisiblePost locks the post row if it is visible to the viewer (shared
// rule + no block either way); otherwise ErrPostNotFound.
func lockVisiblePost(ctx context.Context, tx pgx.Tx, postID, viewerID string) error {
	var id string
	err := tx.QueryRow(ctx, `
		SELECT p.id::text FROM social_posts p JOIN users u ON u.id = p.author_user_id
		WHERE p.id = $1::uuid AND `+visiblePostSQL+` AND `+blockedPairSQL("$2::uuid", "p.author_user_id")+`
		FOR UPDATE OF p`, postID, viewerID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrPostNotFound
	}
	return err
}

// Like is idempotent: like_count only grows when a like row was inserted.
func (r *InteractionRepository) Like(ctx context.Context, postID, userID string, now time.Time) (int, error) {
	return r.setLike(ctx, postID, userID, func(ctx context.Context, tx pgx.Tx) (bool, error) {
		tag, err := tx.Exec(ctx, `
			INSERT INTO social_post_likes (post_id, user_id, created_at) VALUES ($1::uuid, $2::uuid, $3)
			ON CONFLICT DO NOTHING`, postID, userID, now)
		return tag.RowsAffected() == 1, err
	}, 1)
}

// Unlike is idempotent: like_count only shrinks when a like row was removed.
func (r *InteractionRepository) Unlike(ctx context.Context, postID, userID string) (int, error) {
	return r.setLike(ctx, postID, userID, func(ctx context.Context, tx pgx.Tx) (bool, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM social_post_likes WHERE post_id = $1::uuid AND user_id = $2::uuid`, postID, userID)
		return tag.RowsAffected() == 1, err
	}, -1)
}

func (r *InteractionRepository) setLike(ctx context.Context, postID, userID string,
	change func(context.Context, pgx.Tx) (bool, error), delta int) (int, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(context.Background())
	if err := lockVisiblePost(ctx, tx, postID, userID); err != nil {
		return 0, err
	}
	changed, err := change(ctx, tx)
	if err != nil {
		return 0, fmt.Errorf("change like: %w", err)
	}
	if changed {
		if _, err := tx.Exec(ctx, `UPDATE social_posts SET like_count = like_count + $2 WHERE id = $1::uuid`, postID, delta); err != nil {
			return 0, fmt.Errorf("update like_count: %w", err)
		}
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT like_count FROM social_posts WHERE id = $1::uuid`, postID).Scan(&count); err != nil {
		return 0, err
	}
	return count, tx.Commit(ctx)
}

// CreateComment inserts a top-level comment or a reply. A parent must be an
// active top-level comment of the same post (ErrCommentParentInvalid); the
// post must be visible (ErrPostNotFound). in.CreatedAt is stored as given.
func (r *InteractionRepository) CreateComment(ctx context.Context, in domain.Comment) (domain.Comment, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return domain.Comment{}, err
	}
	defer tx.Rollback(context.Background())
	if err := lockVisiblePost(ctx, tx, in.PostID, in.AuthorUserID); err != nil {
		return domain.Comment{}, err
	}
	if in.ParentCommentID != nil {
		var parentPost string
		var grandparent *string
		var deleted *time.Time
		var parentState string
		// A parent written by someone blocked either way is hidden from the
		// replier, so it is treated like an unknown parent.
		err := tx.QueryRow(ctx, `
			SELECT c.post_id::text, c.parent_comment_id::text, c.deleted_at, c.moderation_state FROM social_comments c
			WHERE c.id = $1::uuid AND `+blockedPairSQL("$2::uuid", "c.author_user_id")+`
			FOR UPDATE`, *in.ParentCommentID, in.AuthorUserID).Scan(&parentPost, &grandparent, &deleted, &parentState)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Comment{}, domain.ErrCommentParentInvalid
		}
		if err != nil {
			return domain.Comment{}, fmt.Errorf("load parent comment: %w", err)
		}
		if parentPost != in.PostID || grandparent != nil || deleted != nil || parentState == "removed" {
			return domain.Comment{}, domain.ErrCommentParentInvalid
		}
	}
	var c domain.Comment
	err = tx.QueryRow(ctx, `
		INSERT INTO social_comments (post_id, author_user_id, parent_comment_id, body, created_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5)
		RETURNING id::text, post_id::text, author_user_id::text, parent_comment_id::text, body, reply_count,
		          created_at, deleted_at, deleted_by::text`,
		in.PostID, in.AuthorUserID, in.ParentCommentID, in.Body, in.CreatedAt).
		Scan(&c.ID, &c.PostID, &c.AuthorUserID, &c.ParentCommentID, &c.Body, &c.ReplyCount, &c.CreatedAt, &c.DeletedAt, &c.DeletedBy)
	if err != nil {
		return domain.Comment{}, fmt.Errorf("insert comment: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE social_posts SET comment_count = comment_count + 1 WHERE id = $1::uuid`, in.PostID); err != nil {
		return domain.Comment{}, fmt.Errorf("update comment_count: %w", err)
	}
	if in.ParentCommentID != nil {
		if _, err := tx.Exec(ctx, `UPDATE social_comments SET reply_count = reply_count + 1 WHERE id = $1::uuid`, *in.ParentCommentID); err != nil {
			return domain.Comment{}, fmt.Errorf("update reply_count: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Comment{}, err
	}
	return c, nil
}

// DeleteComment soft-deletes a comment for its author or the post's author;
// anything else (including unknown / already deleted) is ErrCommentNotFound.
// Only the deleted comment leaves comment_count: replies of a deleted parent
// stay active and counted.
func (r *InteractionRepository) DeleteComment(ctx context.Context, commentID, actorID string, now time.Time) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())

	// Lock order is always post, then comment, matching CreateComment.
	var postID string
	err = tx.QueryRow(ctx, `SELECT post_id::text FROM social_comments WHERE id = $1::uuid`, commentID).Scan(&postID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrCommentNotFound
	}
	if err != nil {
		return err
	}
	var postAuthor string
	if err := tx.QueryRow(ctx, `SELECT author_user_id::text FROM social_posts WHERE id = $1::uuid FOR UPDATE`, postID).Scan(&postAuthor); err != nil {
		return fmt.Errorf("lock post: %w", err)
	}
	var author, state string
	var parent *string
	err = tx.QueryRow(ctx, `
		SELECT author_user_id::text, parent_comment_id::text, moderation_state FROM social_comments
		WHERE id = $1::uuid AND deleted_at IS NULL FOR UPDATE`, commentID).Scan(&author, &parent, &state)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrCommentNotFound
	}
	if err != nil {
		return err
	}
	if actorID != author && actorID != postAuthor {
		return domain.ErrCommentNotFound
	}
	if _, err := tx.Exec(ctx, `UPDATE social_comments SET deleted_at = $2, deleted_by = $3::uuid WHERE id = $1::uuid`, commentID, now, actorID); err != nil {
		return fmt.Errorf("soft delete comment: %w", err)
	}
	if state != domain.ModerationVisible {
		// A moderator already took this comment out of the counters.
		return tx.Commit(ctx)
	}
	if _, err := tx.Exec(ctx, `UPDATE social_posts SET comment_count = comment_count - 1 WHERE id = $1::uuid`, postID); err != nil {
		return fmt.Errorf("update comment_count: %w", err)
	}
	if parent != nil {
		if _, err := tx.Exec(ctx, `UPDATE social_comments SET reply_count = reply_count - 1 WHERE id = $1::uuid`, *parent); err != nil {
			return fmt.Errorf("update reply_count: %w", err)
		}
	}
	return tx.Commit(ctx)
}

// replyCountSQL is c.reply_count minus the visible replies of currently
// suspended users (same reasoning as commentCountSQL).
var replyCountSQL = `(c.reply_count - (SELECT count(*) FROM social_comments hr
		WHERE hr.parent_comment_id = c.id AND hr.deleted_at IS NULL AND hr.moderation_state = 'visible'
		AND ` + suspendedUserSQL("hr.author_user_id") + `))`

var commentViewSelect = `
	SELECT c.id::text, c.post_id::text, c.author_user_id::text, c.parent_comment_id::text, c.body, ` + replyCountSQL + `,
	       c.created_at, c.deleted_at, cu.name, cu.username, up.avatar_url, c.moderation_state
	FROM social_comments c
	JOIN social_posts p ON p.id = c.post_id
	JOIN users u ON u.id = p.author_user_id
	JOIN users cu ON cu.id = c.author_user_id
	LEFT JOIN user_profiles up ON up.user_id = cu.id`

// commentVisibleSQL hides comments of a post the viewer cannot see and
// active comments whose author is blocked either way or currently suspended
// (deleted and moderator-removed placeholders are anonymised by scanComments,
// so they stay and keep third-party replies reachable). viewerParam is a placeholder.
func commentVisibleSQL(viewerParam string) string {
	return visiblePostSQL + ` AND ` + blockedPairSQL(viewerParam, "p.author_user_id") +
		` AND (c.deleted_at IS NOT NULL OR c.moderation_state = 'removed' OR (` +
		blockedPairSQL(viewerParam, "c.author_user_id") + ` AND NOT ` + suspendedUserSQL("c.author_user_id") + `))`
}

// topCommentsQuery builds the top-level comment page query. Kept separate so
// the integration test can EXPLAIN the exact SQL.
func topCommentsQuery(postID, viewerID string, after *domain.Cursor, limit int) (string, []any) {
	q := commentViewSelect + ` WHERE c.post_id = $1::uuid AND ` + commentVisibleSQL("$2::uuid") + `
		AND c.parent_comment_id IS NULL
		AND ((c.deleted_at IS NULL AND c.moderation_state = 'visible') OR c.reply_count > 0)`
	args := []any{postID, viewerID}
	if after != nil {
		q += ` AND (c.created_at, c.id) > ($3, $4::uuid)`
		args = append(args, after.At, after.ID)
	}
	q += fmt.Sprintf(` ORDER BY c.created_at, c.id LIMIT %d`, limit)
	return q, args
}

// ListComments returns top-level comments of a post visible to the viewer,
// oldest first, each with its first two active replies. Comments and replies
// by authors blocked either way are skipped (reply_count stays global). A
// deleted comment is listed (as a placeholder) only while it still has active replies.
func (r *InteractionRepository) ListComments(ctx context.Context, postID, viewerID string, after *domain.Cursor, limit int) ([]domain.CommentView, error) {
	q, args := topCommentsQuery(postID, viewerID, after, limit)
	views, err := r.scanComments(ctx, q, args, viewerID)
	if err != nil {
		return nil, err
	}
	if len(views) == 0 {
		// Distinguish "no comments" from "no such visible post".
		ok, err := r.postVisible(ctx, postID, viewerID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, domain.ErrPostNotFound
		}
		return views, nil
	}
	ids := make([]string, len(views))
	index := make(map[string]int, len(views))
	for i, v := range views {
		ids[i] = v.ID
		index[v.ID] = i
	}
	// Blocked authors are filtered before ranking so the preview still holds
	// up to two visible replies.
	replies, err := r.scanComments(ctx, commentViewSelect+`
		WHERE c.id IN (
			SELECT id FROM (
				SELECT rc.id, row_number() OVER (PARTITION BY rc.parent_comment_id ORDER BY rc.created_at, rc.id) AS rn
				FROM social_comments rc
				WHERE rc.parent_comment_id = ANY($1::uuid[]) AND rc.deleted_at IS NULL AND rc.moderation_state = 'visible'
				  AND NOT `+suspendedUserSQL("rc.author_user_id")+`
				  AND `+blockedPairSQL("$2::uuid", "rc.author_user_id")+`
			) x WHERE rn <= 2)
		ORDER BY c.created_at, c.id`, []any{ids, viewerID}, viewerID)
	if err != nil {
		return nil, err
	}
	for _, rep := range replies {
		if i, ok := index[*rep.ParentCommentID]; ok {
			views[i].Replies = append(views[i].Replies, rep)
		}
	}
	return views, nil
}

// ListReplies returns the active replies of a top-level comment, oldest first.
// The parent must be visible to the viewer (post and parent author not
// blocked either way); replies by blocked authors are skipped.
func (r *InteractionRepository) ListReplies(ctx context.Context, commentID, viewerID string, after *domain.Cursor, limit int) ([]domain.CommentView, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM social_comments c
			JOIN social_posts p ON p.id = c.post_id JOIN users u ON u.id = p.author_user_id
			WHERE c.id = $1::uuid AND c.parent_comment_id IS NULL AND `+commentVisibleSQL("$2::uuid")+`)`,
		commentID, viewerID).Scan(&ok)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, domain.ErrCommentNotFound
	}
	q := commentViewSelect + ` WHERE c.parent_comment_id = $1::uuid AND c.deleted_at IS NULL AND c.moderation_state = 'visible'
		AND NOT ` + suspendedUserSQL("c.author_user_id") + `
		AND ` + blockedPairSQL("$2::uuid", "c.author_user_id")
	args := []any{commentID, viewerID}
	if after != nil {
		q += ` AND (c.created_at, c.id) > ($3, $4::uuid)`
		args = append(args, after.At, after.ID)
	}
	q += fmt.Sprintf(` ORDER BY c.created_at, c.id LIMIT %d`, limit)
	return r.scanComments(ctx, q, args, viewerID)
}

// GetComment returns one comment (active or deleted placeholder) visible to
// the viewer: post visible and neither post nor comment author blocked either way.
func (r *InteractionRepository) GetComment(ctx context.Context, commentID, viewerID string) (domain.CommentView, error) {
	views, err := r.scanComments(ctx, commentViewSelect+` WHERE c.id = $1::uuid AND `+commentVisibleSQL("$2::uuid"),
		[]any{commentID, viewerID}, viewerID)
	if err != nil {
		return domain.CommentView{}, err
	}
	if len(views) == 0 {
		return domain.CommentView{}, domain.ErrCommentNotFound
	}
	return views[0], nil
}

func (r *InteractionRepository) postVisible(ctx context.Context, postID, viewerID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM social_posts p JOIN users u ON u.id = p.author_user_id
		               WHERE p.id = $1::uuid AND `+visiblePostSQL+` AND `+blockedPairSQL("$2::uuid", "p.author_user_id")+`)`,
		postID, viewerID).Scan(&ok)
	return ok, err
}

// scanComments maps rows to views. Deleted and moderator-removed comments are rendered as
// placeholders: no body, no author, never "mine".
func (r *InteractionRepository) scanComments(ctx context.Context, q string, args []any, viewerID string) ([]domain.CommentView, error) {
	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("query comments: %w", err)
	}
	defer rows.Close()
	views := []domain.CommentView{}
	for rows.Next() {
		var v domain.CommentView
		if err := rows.Scan(&v.ID, &v.PostID, &v.AuthorUserID, &v.ParentCommentID, &v.Body, &v.ReplyCount,
			&v.CreatedAt, &v.DeletedAt, &v.Author.Name, &v.Author.Username, &v.Author.AvatarURL, &v.ModerationState); err != nil {
			return nil, err
		}
		v.Replies = []domain.CommentView{}
		removed := v.ModerationState == "removed"
		if v.DeletedAt != nil || removed {
			v.Deleted = true
			v.RemovedByModerator = removed
			v.Body = ""
			v.Author = domain.AuthorView{}
			v.AuthorUserID = ""
		} else {
			v.Author.ID = v.AuthorUserID
			v.IsMine = v.AuthorUserID == viewerID
		}
		views = append(views, v)
	}
	return views, rows.Err()
}
