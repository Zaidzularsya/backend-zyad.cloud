package repository

import (
	"context"
	"fmt"
	"time"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/database"
)

// SaveRepository reads/writes social_saves (global table, no RLS). Saves apply
// the same visibility + two-way block rule as the feed, but never the mute rule.
type SaveRepository struct {
	db   *database.Pool
	post *PostRepository
}

func NewSaveRepository(db *database.Pool) *SaveRepository {
	return &SaveRepository{db: db, post: NewPostRepository(db)}
}

// savedVisibleSQL is the visibility rule for post p (author u) seen by viewer $1.
func savedVisibleSQL() string {
	return visiblePostSQL + ` AND ` + blockedPairSQL("$1::uuid", "p.author_user_id")
}

// Save is idempotent. inserted reports whether a new row was written. A post the
// viewer cannot see (missing, deleted, unpublished, blocked either way) is ErrPostNotFound.
func (r *SaveRepository) Save(ctx context.Context, userID, postID string, now time.Time) (bool, error) {
	tag, err := r.db.Exec(ctx, `
		INSERT INTO social_saves (user_id, post_id, created_at)
		SELECT $1::uuid, p.id, $3 FROM social_posts p JOIN users u ON u.id = p.author_user_id
		WHERE p.id = $2::uuid AND `+savedVisibleSQL()+`
		ON CONFLICT DO NOTHING`, userID, postID, now)
	if err != nil {
		return false, fmt.Errorf("insert save: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return true, nil
	}
	visible, err := r.visible(ctx, userID, postID)
	if err != nil {
		return false, err
	}
	if !visible {
		return false, domain.ErrPostNotFound
	}
	return false, nil
}

// Unsave is idempotent; a post the viewer cannot see is ErrPostNotFound like Save.
func (r *SaveRepository) Unsave(ctx context.Context, userID, postID string) error {
	visible, err := r.visible(ctx, userID, postID)
	if err != nil {
		return err
	}
	if !visible {
		return domain.ErrPostNotFound
	}
	if _, err := r.db.Exec(ctx, `DELETE FROM social_saves WHERE user_id = $1::uuid AND post_id = $2::uuid`, userID, postID); err != nil {
		return fmt.Errorf("delete save: %w", err)
	}
	return nil
}

func (r *SaveRepository) visible(ctx context.Context, userID, postID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM social_posts p JOIN users u ON u.id = p.author_user_id
		               WHERE p.id = $2::uuid AND `+savedVisibleSQL()+`)`, userID, postID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check post visible: %w", err)
	}
	return ok, nil
}

// ListSaved returns the viewer's saved posts that are still visible, newest save
// first. The cursor is (save time, post id); each view carries SavedAt.
func (r *SaveRepository) ListSaved(ctx context.Context, userID string, after *domain.Cursor, limit int) ([]domain.PostView, error) {
	q := `SELECT p.id::text, s.created_at
		FROM social_saves s
		JOIN social_posts p ON p.id = s.post_id
		JOIN users u ON u.id = p.author_user_id
		WHERE s.user_id = $1::uuid AND ` + savedVisibleSQL()
	args := []any{userID}
	if after != nil {
		q += ` AND (s.created_at, p.id) < ($2, $3::uuid)`
		args = append(args, after.At, after.ID)
	}
	q += fmt.Sprintf(` ORDER BY s.created_at DESC, p.id DESC LIMIT %d`, limit)
	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("query saved: %w", err)
	}
	defer rows.Close()
	ids := []string{}
	savedAt := map[string]time.Time{}
	for rows.Next() {
		var id string
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		ids = append(ids, id)
		savedAt[id] = at
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []domain.PostView{}, nil
	}
	views, err := r.post.listViews(ctx, userID, postViewSelect+` WHERE p.id = ANY($2::uuid[])`, []any{userID, ids})
	if err != nil {
		return nil, err
	}
	byID := make(map[string]domain.PostView, len(views))
	for _, v := range views {
		at := savedAt[v.ID]
		v.SavedAt = &at
		byID[v.ID] = v
	}
	out := make([]domain.PostView, 0, len(ids))
	for _, id := range ids {
		if v, ok := byID[id]; ok {
			out = append(out, v)
		}
	}
	return out, nil
}
