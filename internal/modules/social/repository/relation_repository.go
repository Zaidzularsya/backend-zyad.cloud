package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/database"
)

// RelationRepository reads/writes social_follows, social_blocks and social_mutes
// (global tables, no RLS).
type RelationRepository struct {
	db *database.Pool
}

func NewRelationRepository(db *database.Pool) *RelationRepository {
	return &RelationRepository{db: db}
}

// lockPair serializes follow/block writes between the same two users for the
// transaction. Without it a follow that passed the block check could commit
// after a concurrent block already deleted the follows, leaving a follow across
// a block. The key is order-independent.
func lockPair(ctx context.Context, tx pgx.Tx, a, b string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(least($1::text, $2::text) || ':' || greatest($1::text, $2::text), 0))`, a, b)
	return err
}

// Follow is idempotent. The target must be active and not blocked either way
// with the follower; otherwise ErrSocialUserNotFound (no hint about blocks).
func (r *RelationRepository) Follow(ctx context.Context, follower, followee string, now time.Time) (int, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(context.Background())
	if err := lockPair(ctx, tx, follower, followee); err != nil {
		return 0, err
	}
	var ok bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM users u WHERE u.id = $2::uuid AND u.status = 'active' AND `+
		blockedPairSQL("$1::uuid", "u.id")+`)`, follower, followee).Scan(&ok); err != nil {
		return 0, fmt.Errorf("check follow target: %w", err)
	}
	if !ok {
		return 0, domain.ErrSocialUserNotFound
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO social_follows (follower_user_id, followee_user_id, created_at) VALUES ($1::uuid, $2::uuid, $3)
		ON CONFLICT DO NOTHING`, follower, followee, now); err != nil {
		return 0, fmt.Errorf("insert follow: %w", err)
	}
	n, err := followerCount(ctx, tx, followee)
	if err != nil {
		return 0, err
	}
	return n, tx.Commit(ctx)
}

// Unfollow is idempotent and returns the followee's follower count, or
// ErrSocialUserNotFound when the target is unknown/inactive or blocked either way.
func (r *RelationRepository) Unfollow(ctx context.Context, follower, followee string) (int, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, `DELETE FROM social_follows WHERE follower_user_id = $1::uuid AND followee_user_id = $2::uuid`,
		follower, followee); err != nil {
		return 0, fmt.Errorf("delete follow: %w", err)
	}
	// The row is removed regardless (cleans stale follows), but the count is only
	// revealed for an active target that is not blocked either way with the caller.
	var ok bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM users u WHERE u.id = $2::uuid AND u.status = 'active' AND u.deleted_at IS NULL AND `+
		blockedPairSQL("$1::uuid", "u.id")+`)`, follower, followee).Scan(&ok); err != nil {
		return 0, fmt.Errorf("check unfollow target: %w", err)
	}
	if !ok {
		if err := tx.Commit(ctx); err != nil {
			return 0, err
		}
		return 0, domain.ErrSocialUserNotFound
	}
	n, err := followerCount(ctx, tx, followee)
	if err != nil {
		return 0, err
	}
	return n, tx.Commit(ctx)
}

// followerCount is the single follower_count definition: only followers whose
// account is active (same as the profile).
func followerCount(ctx context.Context, tx pgx.Tx, userID string) (int, error) {
	var n int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM social_follows f JOIN users fu ON fu.id = f.follower_user_id AND fu.status = 'active'
		WHERE f.followee_user_id = $1::uuid`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count followers: %w", err)
	}
	return n, nil
}

func userExists(ctx context.Context, tx pgx.Tx, id string) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid)`, id).Scan(&ok)
	return ok, err
}

// IsBlockedEitherWay reports whether a blocked b or b blocked a.
func (r *RelationRepository) IsBlockedEitherWay(ctx context.Context, a, b string) (bool, error) {
	var notBlocked bool
	if err := r.db.QueryRow(ctx, `SELECT `+blockedPairSQL("$1::uuid", "$2::uuid"), a, b).Scan(&notBlocked); err != nil {
		return false, fmt.Errorf("check block: %w", err)
	}
	return !notBlocked, nil
}

// Block is idempotent and, in the same transaction, removes follows in both
// directions. Unblocking later does not restore them.
func (r *RelationRepository) Block(ctx context.Context, blocker, blocked string, now time.Time) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	if err := lockPair(ctx, tx, blocker, blocked); err != nil {
		return err
	}
	ok, err := userExists(ctx, tx, blocked)
	if err != nil {
		return fmt.Errorf("check block target: %w", err)
	}
	if !ok {
		return domain.ErrSocialUserNotFound
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO social_blocks (blocker_user_id, blocked_user_id, created_at) VALUES ($1::uuid, $2::uuid, $3)
		ON CONFLICT DO NOTHING`, blocker, blocked, now); err != nil {
		return fmt.Errorf("insert block: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM social_follows
		WHERE (follower_user_id = $1::uuid AND followee_user_id = $2::uuid)
		   OR (follower_user_id = $2::uuid AND followee_user_id = $1::uuid)`, blocker, blocked); err != nil {
		return fmt.Errorf("delete follows: %w", err)
	}
	return tx.Commit(ctx)
}

func (r *RelationRepository) Unblock(ctx context.Context, blocker, blocked string) error {
	_, err := r.db.Exec(ctx, `DELETE FROM social_blocks WHERE blocker_user_id = $1::uuid AND blocked_user_id = $2::uuid`, blocker, blocked)
	return err
}

// Mute is idempotent; the target only has to exist.
func (r *RelationRepository) Mute(ctx context.Context, muter, muted string, now time.Time) error {
	tag, err := r.db.Exec(ctx, `
		INSERT INTO social_mutes (muter_user_id, muted_user_id, created_at)
		SELECT $1::uuid, u.id, $3 FROM users u WHERE u.id = $2::uuid
		ON CONFLICT DO NOTHING`, muter, muted, now)
	if err != nil {
		return fmt.Errorf("insert mute: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// Either already muted or no such user.
		var ok bool
		if err := r.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid)`, muted).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return domain.ErrSocialUserNotFound
		}
	}
	return nil
}

func (r *RelationRepository) Unmute(ctx context.Context, muter, muted string) error {
	_, err := r.db.Exec(ctx, `DELETE FROM social_mutes WHERE muter_user_id = $1::uuid AND muted_user_id = $2::uuid`, muter, muted)
	return err
}

// ListBlocks and ListMutes show every counterpart whatever its status, so the
// user can always undo the relation.
func (r *RelationRepository) ListBlocks(ctx context.Context, userID string, after *domain.Cursor, limit int) ([]domain.UserSummary, error) {
	return r.listUsers(ctx, userRelationList{table: "social_blocks", ownerCol: "blocker_user_id", otherCol: "blocked_user_id"},
		userID, userID, after, limit)
}

func (r *RelationRepository) ListMutes(ctx context.Context, userID string, after *domain.Cursor, limit int) ([]domain.UserSummary, error) {
	return r.listUsers(ctx, userRelationList{table: "social_mutes", ownerCol: "muter_user_id", otherCol: "muted_user_id"},
		userID, userID, after, limit)
}

// ListFollowers lists who follows targetID, as seen by viewerID. A target the
// viewer cannot see (inactive, or blocked either way) is ErrSocialUserNotFound.
func (r *RelationRepository) ListFollowers(ctx context.Context, targetID, viewerID string, after *domain.Cursor, limit int) ([]domain.UserSummary, error) {
	return r.listUsers(ctx, userRelationList{table: "social_follows", ownerCol: "followee_user_id", otherCol: "follower_user_id", viewerAware: true},
		targetID, viewerID, after, limit)
}

// ListFollowing lists whom targetID follows, as seen by viewerID.
func (r *RelationRepository) ListFollowing(ctx context.Context, targetID, viewerID string, after *domain.Cursor, limit int) ([]domain.UserSummary, error) {
	return r.listUsers(ctx, userRelationList{table: "social_follows", ownerCol: "follower_user_id", otherCol: "followee_user_id", viewerAware: true},
		targetID, viewerID, after, limit)
}

// userRelationList names a relation table and its two columns; values are
// compile-time constants, never request input.
type userRelationList struct {
	table, ownerCol, otherCol string
	// viewerAware hides inactive and two-way-blocked users and requires the
	// owner itself to be visible to the viewer.
	viewerAware bool
}

func (r *RelationRepository) listUsers(ctx context.Context, l userRelationList, ownerID, viewerID string, after *domain.Cursor, limit int) ([]domain.UserSummary, error) {
	if l.viewerAware {
		var ok bool
		if err := r.db.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM users u WHERE u.id = $1::uuid AND u.status = 'active' AND `+
			blockedPairSQL("$2::uuid", "u.id")+`)`, ownerID, viewerID).Scan(&ok); err != nil {
			return nil, fmt.Errorf("check list owner: %w", err)
		}
		if !ok {
			return nil, domain.ErrSocialUserNotFound
		}
	}
	q := fmt.Sprintf(`
		SELECT u.id::text, u.name, u.username, up.avatar_url, rel.created_at,
		       EXISTS (SELECT 1 FROM social_follows vf WHERE vf.follower_user_id = $2::uuid AND vf.followee_user_id = u.id)
		FROM %[1]s rel
		JOIN users u ON u.id = rel.%[3]s
		LEFT JOIN user_profiles up ON up.user_id = u.id
		WHERE rel.%[2]s = $1::uuid`, l.table, l.ownerCol, l.otherCol)
	if l.viewerAware {
		q += ` AND u.status = 'active' AND ` + blockedPairSQL("$2::uuid", "u.id")
	}
	args := []any{ownerID, viewerID}
	if after != nil {
		q += ` AND (rel.created_at, u.id) < ($3, $4::uuid)`
		args = append(args, after.At, after.ID)
	}
	q += fmt.Sprintf(` ORDER BY rel.created_at DESC, u.id DESC LIMIT %d`, limit)
	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", l.table, err)
	}
	defer rows.Close()
	out := []domain.UserSummary{}
	for rows.Next() {
		var s domain.UserSummary
		if err := rows.Scan(&s.ID, &s.Name, &s.Username, &s.AvatarURL, &s.At, &s.FollowedByMe); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
