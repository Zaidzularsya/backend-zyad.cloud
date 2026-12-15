package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/inbox/domain"
	"zyad.cloud/internal/platform/database"
)

// NotificationRepository reads/writes user_notifications and
// user_notification_actors (global tables, no RLS; always filtered by user_id).
type NotificationRepository struct {
	db *database.Pool
}

func NewNotificationRepository(db *database.Pool) *NotificationRepository {
	return &NotificationRepository{db: db}
}

// visibleSQL hides organization-scoped rows once the user is no longer an
// active member (same membership table/status as workspaceOwnerRepo.ListOwners).
const visibleSQL = `(n.organization_id IS NULL OR EXISTS (
	SELECT 1 FROM organization_memberships m
	WHERE m.organization_id = n.organization_id AND m.user_id = n.user_id AND m.status = 'active'))`

const insertCols = `user_id, type, organization_id, actor_user_id, target_type, target_id, group_key, dedupe_key, data`
const insertVals = `$1::uuid, $2, NULLIF($3,'')::uuid, NULLIF($4,'')::uuid, $5, NULLIF($6,'')::uuid, NULLIF($7,''), NULLIF($8,''), $9::jsonb`

// Insert stores e. It returns inserted=false when a DedupeKey collision made it
// a no-op. With a GroupKey, an unread row with the same (user, group) absorbs
// the entry instead: actor_count grows only for an actor not yet recorded.
func (r *NotificationRepository) Insert(ctx context.Context, e domain.Entry) (bool, error) {
	data := e.Data
	if data == nil {
		data = map[string]any{}
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return false, fmt.Errorf("marshal notification data: %w", err)
	}
	group := e.GroupKey
	if e.DedupeKey != "" {
		group = ""
	}
	args := []any{e.UserID, string(e.Type), e.OrganizationID, e.ActorUserID, e.TargetType, e.TargetID, group, e.DedupeKey, string(payload)}

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(context.Background())

	var id string
	var created bool
	if group != "" {
		// DO UPDATE takes the row lock, serializing concurrent actors of one group.
		err = tx.QueryRow(ctx, `
			INSERT INTO user_notifications (`+insertCols+`) VALUES (`+insertVals+`)
			ON CONFLICT (user_id, group_key) WHERE read_at IS NULL AND group_key IS NOT NULL
			DO UPDATE SET updated_at = now()
			RETURNING id::text, (xmax = 0)`, args...).Scan(&id, &created)
	} else {
		err = tx.QueryRow(ctx, `
			INSERT INTO user_notifications (`+insertCols+`) VALUES (`+insertVals+`)
			ON CONFLICT (user_id, dedupe_key) WHERE dedupe_key IS NOT NULL DO NOTHING
			RETURNING id::text`, args...).Scan(&id)
		created = true
		if err != nil && errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
	}
	if err != nil {
		return false, fmt.Errorf("insert notification: %w", err)
	}

	if e.ActorUserID != "" {
		tag, err := tx.Exec(ctx, `
			INSERT INTO user_notification_actors (notification_id, actor_user_id) VALUES ($1::uuid, $2::uuid)
			ON CONFLICT DO NOTHING`, id, e.ActorUserID)
		if err != nil {
			return false, fmt.Errorf("record notification actor: %w", err)
		}
		if !created && tag.RowsAffected() == 1 {
			if _, err := tx.Exec(ctx, `
				UPDATE user_notifications SET actor_count = actor_count + 1, actor_user_id = $2::uuid
				WHERE id = $1::uuid`, id, e.ActorUserID); err != nil {
				return false, fmt.Errorf("bump actor count: %w", err)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// List returns visible notifications of userID, newest first, after the cursor.
func (r *NotificationRepository) List(ctx context.Context, userID string, after *domain.Cursor, limit int) ([]domain.Notification, error) {
	q := `
		SELECT n.id::text, n.type, n.organization_id::text, n.actor_count, n.target_type, n.target_id::text,
		       n.data, n.read_at IS NOT NULL, n.created_at, n.updated_at,
		       a.id::text, a.name, a.username, up.avatar_url
		FROM user_notifications n
		LEFT JOIN users a ON a.id = n.actor_user_id
		LEFT JOIN user_profiles up ON up.user_id = a.id
		WHERE n.user_id = $1::uuid AND ` + visibleSQL
	args := []any{userID}
	if after != nil {
		q += ` AND (n.updated_at, n.id) < ($2, $3::uuid)`
		args = append(args, after.At, after.ID)
	}
	q += fmt.Sprintf(` ORDER BY n.updated_at DESC, n.id DESC LIMIT %d`, limit)
	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list notifications: %w", err)
	}
	defer rows.Close()
	out := []domain.Notification{}
	for rows.Next() {
		var n domain.Notification
		var raw []byte
		var targetType string
		var actorID, actorName, actorUsername *string
		var avatar *string
		if err := rows.Scan(&n.ID, &n.Type, &n.OrganizationID, &n.ActorCount, &targetType, &n.TargetID,
			&raw, &n.Read, &n.CreatedAt, &n.UpdatedAt, &actorID, &actorName, &actorUsername, &avatar); err != nil {
			return nil, err
		}
		n.TargetType = targetType
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &n.Data); err != nil {
				return nil, fmt.Errorf("decode notification data: %w", err)
			}
		}
		if actorID != nil {
			a := &domain.Actor{ID: *actorID, AvatarURL: avatar}
			if actorName != nil {
				a.Name = *actorName
			}
			if actorUsername != nil {
				a.Username = *actorUsername
			}
			n.Actor = a
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// UnreadCount counts visible unread notifications of userID.
func (r *NotificationRepository) UnreadCount(ctx context.Context, userID string) (int, error) {
	var n int
	err := r.db.QueryRow(ctx, `
		SELECT count(*) FROM user_notifications n
		WHERE n.user_id = $1::uuid AND n.read_at IS NULL AND `+visibleSQL, userID).Scan(&n)
	return n, err
}

// MarkRead marks the user's own unread rows read and returns how many changed.
// Empty ids means all; non-UUID ids are ignored.
func (r *NotificationRepository) MarkRead(ctx context.Context, userID string, ids []string) (int, error) {
	q := `UPDATE user_notifications SET read_at = now() WHERE user_id = $1::uuid AND read_at IS NULL`
	args := []any{userID}
	if len(ids) > 0 {
		valid := make([]string, 0, len(ids))
		for _, id := range ids {
			if domain.IsUUID(id) {
				valid = append(valid, id)
			}
		}
		if len(valid) == 0 {
			return 0, nil
		}
		q += ` AND id = ANY($2::uuid[])`
		args = append(args, valid)
	}
	tag, err := r.db.Exec(ctx, q, args...)
	if err != nil {
		return 0, fmt.Errorf("mark notifications read: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// FollowedBack returns the subset of actorIDs that userID follows.
func (r *NotificationRepository) FollowedBack(ctx context.Context, userID string, actorIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	valid := make([]string, 0, len(actorIDs))
	for _, id := range actorIDs {
		if domain.IsUUID(id) {
			valid = append(valid, id)
		}
	}
	if len(valid) == 0 {
		return out, nil
	}
	rows, err := r.db.Query(ctx, `
		SELECT followee_user_id::text FROM social_follows
		WHERE follower_user_id = $1::uuid AND followee_user_id = ANY($2::uuid[])`, userID, valid)
	if err != nil {
		return nil, fmt.Errorf("followed back: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
