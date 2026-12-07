package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/platform/database"
)

// NotifyRepository answers the lookups the notification emitters need after a
// social action succeeded (who owns the post/comment, may the actor notify).
type NotifyRepository struct {
	db *database.Pool
}

func NewNotifyRepository(db *database.Pool) *NotifyRepository { return &NotifyRepository{db: db} }

// PostOwner returns the personal author of a post. It returns "" for a page
// post (the page speaks for the organization, nobody personal to notify) and
// for an unknown post.
func (r *NotifyRepository) PostOwner(ctx context.Context, postID string) (string, error) {
	var owner string
	err := r.db.QueryRow(ctx, `
		SELECT author_user_id::text FROM social_posts
		WHERE id = $1::uuid AND page_organization_id IS NULL`, postID).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("lookup post owner: %w", err)
	}
	return owner, nil
}

// CommentAuthor returns the author of a comment, "" when unknown.
func (r *NotifyRepository) CommentAuthor(ctx context.Context, commentID string) (string, error) {
	var author string
	err := r.db.QueryRow(ctx, `SELECT author_user_id::text FROM social_comments WHERE id = $1::uuid`, commentID).Scan(&author)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("lookup comment author: %w", err)
	}
	return author, nil
}

// HasBlockOrMute reports whether owner must not be notified about actor: a
// block in either direction, or owner muted actor.
func (r *NotifyRepository) HasBlockOrMute(ctx context.Context, owner, actor string) (bool, error) {
	var allowed bool
	err := r.db.QueryRow(ctx, `SELECT `+blockedPairSQL("$1::uuid", "$2::uuid")+` AND `+mutedSQL("$1::uuid", "$2::uuid"), owner, actor).Scan(&allowed)
	if err != nil {
		return false, fmt.Errorf("check block or mute: %w", err)
	}
	return !allowed, nil
}
