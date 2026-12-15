package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/database"
)

// ProfileRepository reads public profiles and a user's post list.
type ProfileRepository struct {
	db    *database.Pool
	posts *PostRepository
}

func NewProfileRepository(db *database.Pool) *ProfileRepository {
	return &ProfileRepository{db: db, posts: NewPostRepository(db)}
}

// ResolveUsername maps a username to a user id, case-insensitively (matches the
// unique index on lower(username)). Unknown name is ErrSocialUserNotFound.
func (r *ProfileRepository) ResolveUsername(ctx context.Context, username string) (string, error) {
	var id string
	err := r.db.QueryRow(ctx, `
		SELECT id::text FROM users WHERE lower(username) = $1 AND deleted_at IS NULL`,
		strings.ToLower(username)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", domain.ErrSocialUserNotFound
	}
	if err != nil {
		return "", fmt.Errorf("resolve username: %w", err)
	}
	return id, nil
}

// GetProfile returns the profile of targetID as seen by viewerID. A target that
// is missing, inactive, suspended from social or blocked either way is ErrSocialUserNotFound.
func (r *ProfileRepository) GetProfile(ctx context.Context, targetID, viewerID string) (domain.Profile, error) {
	var p domain.Profile
	err := r.db.QueryRow(ctx, `
		SELECT u.id::text, u.name, u.username, up.avatar_url, up.bio, up.region_code,
		  (SELECT count(*) FROM social_follows f JOIN users fu ON fu.id = f.follower_user_id AND fu.status = 'active'
		    WHERE f.followee_user_id = u.id),
		  (SELECT count(*) FROM social_follows f WHERE f.follower_user_id = u.id),
		  (SELECT count(*) FROM social_posts p WHERE p.author_user_id = u.id AND p.status = 'published' AND p.deleted_at IS NULL AND p.moderation_state = 'visible' AND `+pageActiveSQL+`),
		  EXISTS (SELECT 1 FROM social_follows f WHERE f.follower_user_id = $2::uuid AND f.followee_user_id = u.id),
		  EXISTS (SELECT 1 FROM social_follows f WHERE f.follower_user_id = u.id AND f.followee_user_id = $2::uuid),
		  u.id = $2::uuid,
		  EXISTS (SELECT 1 FROM social_mutes m WHERE m.muter_user_id = $2::uuid AND m.muted_user_id = u.id)
		FROM users u
		LEFT JOIN user_profiles up ON up.user_id = u.id
		WHERE u.id = $1::uuid AND u.status = 'active' AND u.deleted_at IS NULL AND NOT `+suspendedUserSQL("u.id")+` AND `+blockedPairSQL("$2::uuid", "u.id"),
		targetID, viewerID).Scan(&p.ID, &p.Name, &p.Username, &p.AvatarURL, &p.Bio, &p.RegionCode,
		&p.FollowerCount, &p.FollowingCount, &p.PostCount, &p.FollowedByMe, &p.FollowsMe, &p.IsMe, &p.MutedByMe)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Profile{}, domain.ErrSocialUserNotFound
	}
	if err != nil {
		return domain.Profile{}, fmt.Errorf("get profile: %w", err)
	}
	return p, nil
}

// ListUserPosts lists targetID's visible posts for viewerID: published, author
// active, no block either way. Mutes are deliberately not applied. A target the
// viewer cannot see is ErrSocialUserNotFound.
func (r *ProfileRepository) ListUserPosts(ctx context.Context, targetID, viewerID string, after *domain.Cursor, limit int) ([]domain.PostView, error) {
	var ok bool
	if err := r.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM users u WHERE u.id = $1::uuid AND u.status = 'active' AND u.deleted_at IS NULL AND NOT `+suspendedUserSQL("u.id")+` AND `+
		blockedPairSQL("$2::uuid", "u.id")+`)`, targetID, viewerID).Scan(&ok); err != nil {
		return nil, fmt.Errorf("check profile target: %w", err)
	}
	if !ok {
		return nil, domain.ErrSocialUserNotFound
	}
	q := postViewSelect + ` WHERE p.author_user_id = $2::uuid AND ` + visiblePostSQL +
		` AND ` + blockedPairSQL("$1::uuid", "p.author_user_id")
	args := []any{viewerID, targetID}
	if after != nil {
		q += ` AND (p.published_at, p.id) < ($3, $4::uuid)`
		args = append(args, after.At, after.ID)
	}
	q += fmt.Sprintf(` ORDER BY p.published_at DESC, p.id DESC LIMIT %d`, limit)
	return r.posts.listViews(ctx, viewerID, q, args)
}

// likeEscaper escapes LIKE wildcards (and the escape char itself) in user input.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// SearchUsers finds active users by name or username (never email) whose name
// or username starts with q, or whose name has a word starting with q. Self,
// two-way blocked and suspended users are excluded.
func (r *ProfileRepository) SearchUsers(ctx context.Context, viewerID, q string, limit int) ([]domain.UserSummary, error) {
	esc := likeEscaper.Replace(q)
	rows, err := r.db.Query(ctx, `
		SELECT u.id::text, u.name, u.username, up.avatar_url,
		       EXISTS (SELECT 1 FROM social_follows f WHERE f.follower_user_id = $1::uuid AND f.followee_user_id = u.id)
		FROM users u
		LEFT JOIN user_profiles up ON up.user_id = u.id
		WHERE u.id <> $1::uuid AND u.status = 'active' AND u.deleted_at IS NULL
		  AND NOT `+suspendedUserSQL("u.id")+` AND `+blockedPairSQL("$1::uuid", "u.id")+`
		  AND (u.name ILIKE $2 OR u.name ILIKE $3 OR u.username ILIKE $2)
		ORDER BY lower(u.name), u.id
		LIMIT $4`, viewerID, esc+"%", "% "+esc+"%", limit)
	if err != nil {
		return nil, fmt.Errorf("search users: %w", err)
	}
	defer rows.Close()
	out := []domain.UserSummary{}
	for rows.Next() {
		var s domain.UserSummary
		if err := rows.Scan(&s.ID, &s.Name, &s.Username, &s.AvatarURL, &s.FollowedByMe); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
