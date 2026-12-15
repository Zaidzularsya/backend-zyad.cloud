package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"zyad.cloud/internal/modules/messaging/domain"
	"zyad.cloud/internal/platform/database"
)

const (
	defaultLimit = 20
	maxLimit     = 50
)

// DMRepo implements domain.DMRepository on dm_* tables (global tables, no RLS;
// every query is scoped by participant user id).
type DMRepo struct {
	db *database.Pool
}

var _ domain.DMRepository = (*DMRepo)(nil)

func NewDMRepo(db *database.Pool) *DMRepo { return &DMRepo{db: db} }

func clampLimit(n int) int {
	if n <= 0 {
		return defaultLimit
	}
	if n > maxLimit {
		return maxLimit
	}
	return n
}

// normIDs validates every id as a UUID and lowercases it in place, so string
// comparisons (pair ordering, self check, conversation match) agree with
// PostgreSQL's canonical lowercase uuid text.
func normIDs(ids ...*string) bool {
	for _, id := range ids {
		if !domain.IsUUID(*id) {
			return false
		}
		*id = strings.ToLower(*id)
	}
	return true
}

func (r *DMRepo) GetOrCreate(ctx context.Context, userA, userB string) (string, bool, error) {
	if !normIDs(&userA, &userB) {
		return "", false, domain.ErrNotFound
	}
	if userA == userB {
		return "", false, domain.ErrSelfConversation
	}
	low, high := userA, userB
	if low > high {
		low, high = high, low
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback(context.Background())

	var id string
	var created bool
	// DO UPDATE (no-op) so RETURNING yields the id on conflict too; xmax = 0
	// only for a freshly inserted row version.
	err = tx.QueryRow(ctx, `
		INSERT INTO dm_conversations (user_low_id, user_high_id) VALUES ($1::uuid, $2::uuid)
		ON CONFLICT (user_low_id, user_high_id) DO UPDATE SET user_low_id = EXCLUDED.user_low_id
		RETURNING id::text, (xmax = 0)`, low, high).Scan(&id, &created)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return "", false, domain.ErrNotFound
		}
		return "", false, fmt.Errorf("upsert conversation: %w", err)
	}
	// The peer (userB) stays hidden until the first message (Send unhides both).
	if _, err := tx.Exec(ctx, `
		INSERT INTO dm_participants (conversation_id, user_id, hidden)
		VALUES ($1::uuid, $2::uuid, false), ($1::uuid, $3::uuid, true)
		ON CONFLICT DO NOTHING`, id, userA, userB); err != nil {
		return "", false, fmt.Errorf("insert participants: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", false, err
	}
	return id, created, nil
}

func (r *DMRepo) IsParticipant(ctx context.Context, convID, userID string) (string, error) {
	return peerOf(ctx, r.db, convID, userID)
}

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func peerOf(ctx context.Context, q queryRower, convID, userID string) (string, error) {
	if !normIDs(&convID, &userID) {
		return "", domain.ErrNotFound
	}
	var peer string
	err := q.QueryRow(ctx, `
		SELECT CASE WHEN c.user_low_id = $2::uuid THEN c.user_high_id ELSE c.user_low_id END::text
		FROM dm_participants p
		JOIN dm_conversations c ON c.id = p.conversation_id
		WHERE p.conversation_id = $1::uuid AND p.user_id = $2::uuid`, convID, userID).Scan(&peer)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", domain.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("check participant: %w", err)
	}
	return peer, nil
}

// conversationSelect reads conversations from the viewpoint of p.user_id ($1).
// Sort key is coalesce(last_message_at, created_at) so a conversation with
// no message yet still has a total order for keyset paging.
const conversationSelect = `
		SELECT c.id::text, u.id::text, u.name, u.username, up.avatar_url,
		       p.unread_count, coalesce(c.last_message_at, c.created_at) AS sort_at,
		       EXISTS (SELECT 1 FROM social_blocks b
		               WHERE (b.blocker_user_id = p.user_id AND b.blocked_user_id = u.id)
		                  OR (b.blocker_user_id = u.id AND b.blocked_user_id = p.user_id)),
		       lm.id::text, lm.sender_user_id::text, lm.body, lm.media_id::text, lm.client_id::text, lm.created_at
		FROM dm_participants p
		JOIN dm_conversations c ON c.id = p.conversation_id
		JOIN users u ON u.id = CASE WHEN c.user_low_id = p.user_id THEN c.user_high_id ELSE c.user_low_id END
		LEFT JOIN user_profiles up ON up.user_id = u.id
		LEFT JOIN dm_messages lm ON lm.id = c.last_message_id AND lm.deleted_at IS NULL
		     AND (p.cleared_before IS NULL OR lm.created_at > p.cleared_before)
		WHERE p.user_id = $1::uuid`

func (r *DMRepo) ListConversations(ctx context.Context, userID string, after *domain.Cursor, limit int) ([]domain.Conversation, error) {
	if !normIDs(&userID) {
		return nil, domain.ErrNotFound
	}
	q := conversationSelect + ` AND NOT p.hidden`
	args := []any{userID}
	if after != nil {
		q += ` AND (coalesce(c.last_message_at, c.created_at), c.id) < ($2, $3::uuid)`
		args = append(args, after.CreatedAt, after.ID)
	}
	q += fmt.Sprintf(` ORDER BY sort_at DESC, c.id DESC LIMIT %d`, clampLimit(limit))

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	defer rows.Close()
	out := []domain.Conversation{}
	for rows.Next() {
		cv, err := scanConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, cv)
	}
	return out, rows.Err()
}

func (r *DMRepo) GetConversation(ctx context.Context, convID, userID string) (domain.Conversation, error) {
	if !normIDs(&convID, &userID) {
		return domain.Conversation{}, domain.ErrNotFound
	}
	cv, err := scanConversation(r.db.QueryRow(ctx, conversationSelect+` AND c.id = $2::uuid`, userID, convID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Conversation{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Conversation{}, fmt.Errorf("get conversation: %w", err)
	}
	return cv, nil
}

func scanConversation(row pgx.Row) (domain.Conversation, error) {
	var cv domain.Conversation
	var name, username *string
	var mID, mSender, mBody, mMedia, mClient *string
	var mAt *time.Time
	if err := row.Scan(&cv.ID, &cv.Peer.ID, &name, &username, &cv.Peer.AvatarURL,
		&cv.UnreadCount, &cv.UpdatedAt, &cv.Blocked,
		&mID, &mSender, &mBody, &mMedia, &mClient, &mAt); err != nil {
		return domain.Conversation{}, err
	}
	if name != nil {
		cv.Peer.Name = *name
	}
	if username != nil {
		cv.Peer.Username = *username
	}
	if mID != nil {
		m := &domain.Message{ID: *mID, ConversationID: cv.ID, MediaID: mMedia}
		if mSender != nil {
			m.SenderUserID = *mSender
		}
		if mBody != nil {
			m.Body = *mBody
		}
		if mClient != nil {
			m.ClientID = *mClient
		}
		if mAt != nil {
			m.CreatedAt = *mAt
		}
		cv.LastMessage = m
	}
	return cv, nil
}

const messageCols = `m.id::text, m.conversation_id::text, m.sender_user_id::text, m.body, m.media_id::text, m.client_id::text, m.created_at`

func scanMessage(row pgx.Row) (domain.Message, error) {
	var m domain.Message
	err := row.Scan(&m.ID, &m.ConversationID, &m.SenderUserID, &m.Body, &m.MediaID, &m.ClientID, &m.CreatedAt)
	return m, err
}

func (r *DMRepo) ListMessages(ctx context.Context, convID, userID string, before, after *domain.Cursor, limit int) ([]domain.Message, error) {
	if !normIDs(&convID, &userID) {
		return nil, domain.ErrNotFound
	}
	q := `
		SELECT ` + messageCols + `
		FROM dm_messages m
		JOIN dm_participants p ON p.conversation_id = m.conversation_id AND p.user_id = $2::uuid
		WHERE m.conversation_id = $1::uuid AND m.deleted_at IS NULL
		  AND (p.cleared_before IS NULL OR m.created_at > p.cleared_before)`
	args := []any{convID, userID}
	order := `DESC`
	switch {
	case after != nil:
		q += ` AND (m.created_at, m.id) > ($3, $4::uuid)`
		args = append(args, after.CreatedAt, after.ID)
		order = `ASC`
	case before != nil:
		q += ` AND (m.created_at, m.id) < ($3, $4::uuid)`
		args = append(args, before.CreatedAt, before.ID)
	}
	q += fmt.Sprintf(` ORDER BY m.created_at %[1]s, m.id %[1]s LIMIT %[2]d`, order, clampLimit(limit))

	// Non-participants produce no rows from the join; distinguish them from an
	// empty history so callers get ErrNotFound.
	if _, err := peerOf(ctx, r.db, convID, userID); err != nil {
		return nil, err
	}
	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	defer rows.Close()
	out := []domain.Message{}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (r *DMRepo) Send(ctx context.Context, convID, senderID string, m domain.Message) (domain.Message, bool, error) {
	if !normIDs(&convID, &senderID, &m.ClientID) {
		return domain.Message{}, false, domain.ErrNotFound
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return domain.Message{}, false, err
	}
	defer tx.Rollback(context.Background())

	peerID, err := peerOf(ctx, tx, convID, senderID)
	if err != nil {
		return domain.Message{}, false, err
	}

	var mediaID any
	if m.MediaID != nil && *m.MediaID != "" {
		mediaID = *m.MediaID
	}
	row := tx.QueryRow(ctx, `
		INSERT INTO dm_messages AS m (conversation_id, sender_user_id, body, media_id, client_id)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid)
		ON CONFLICT (sender_user_id, client_id) DO NOTHING
		RETURNING `+messageCols, convID, senderID, m.Body, mediaID, m.ClientID)
	msg, err := scanMessage(row)
	if errors.Is(err, pgx.ErrNoRows) {
		existing, err := scanMessage(tx.QueryRow(ctx, `
			SELECT `+messageCols+` FROM dm_messages m
			WHERE m.sender_user_id = $1::uuid AND m.client_id = $2::uuid`, senderID, m.ClientID))
		if err != nil {
			return domain.Message{}, false, fmt.Errorf("load existing message: %w", err)
		}
		if existing.ConversationID != convID {
			return domain.Message{}, false, domain.ErrClientIDConflict
		}
		return existing, false, nil
	}
	if err != nil {
		// A retry with the same client_id never gets here: the (sender, client_id)
		// arbiter is checked first and returns the stored row above.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uq_dm_messages_media" {
			return domain.Message{}, false, domain.ErrMediaInUse
		}
		return domain.Message{}, false, fmt.Errorf("insert message: %w", err)
	}

	// Guarded so a concurrent, older send committing later cannot move the
	// last message backwards.
	if _, err := tx.Exec(ctx, `
		UPDATE dm_conversations SET last_message_id = $2::uuid, last_message_at = $3
		WHERE id = $1::uuid
		  AND (last_message_at IS NULL OR (last_message_at, last_message_id) < ($3, $2::uuid))`,
		convID, msg.ID, msg.CreatedAt); err != nil {
		return domain.Message{}, false, fmt.Errorf("update conversation: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE dm_participants
		SET hidden = false,
		    unread_count = unread_count + CASE WHEN user_id = $2::uuid THEN 1 ELSE 0 END
		WHERE conversation_id = $1::uuid`, convID, peerID); err != nil {
		return domain.Message{}, false, fmt.Errorf("update participants: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Message{}, false, err
	}
	return msg, true, nil
}

func (r *DMRepo) MarkRead(ctx context.Context, convID, userID, messageID string) (int, error) {
	if !normIDs(&convID, &userID, &messageID) {
		return 0, domain.ErrNotFound
	}
	tag, err := r.db.Exec(ctx, `
		UPDATE dm_participants p
		SET last_read_message_id = $3::uuid, last_read_at = now(), unread_count = 0
		WHERE p.conversation_id = $1::uuid AND p.user_id = $2::uuid
		  AND EXISTS (SELECT 1 FROM dm_messages m WHERE m.id = $3::uuid AND m.conversation_id = p.conversation_id)`,
		convID, userID, messageID)
	if err != nil {
		return 0, fmt.Errorf("mark read: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return 0, domain.ErrNotFound
	}
	return r.UnreadTotal(ctx, userID)
}

// Clear uses clock_timestamp(), the same clock as dm_messages.created_at, so
// app/database clock skew cannot hide a newer message or keep an older one.
func (r *DMRepo) Clear(ctx context.Context, convID, userID string) error {
	if !normIDs(&convID, &userID) {
		return domain.ErrNotFound
	}
	tag, err := r.db.Exec(ctx, `
		UPDATE dm_participants SET cleared_before = clock_timestamp(), hidden = true, unread_count = 0
		WHERE conversation_id = $1::uuid AND user_id = $2::uuid`, convID, userID)
	if err != nil {
		return fmt.Errorf("clear conversation: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (r *DMRepo) UnreadTotal(ctx context.Context, userID string) (int, error) {
	if !normIDs(&userID) {
		return 0, domain.ErrNotFound
	}
	var n int
	err := r.db.QueryRow(ctx, `
		SELECT coalesce(sum(unread_count), 0)::int FROM dm_participants
		WHERE user_id = $1::uuid AND NOT hidden`, userID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("unread total: %w", err)
	}
	return n, nil
}

func (r *DMRepo) MediaUsedByOtherMessage(ctx context.Context, mediaID, senderID, clientID string) (bool, error) {
	if !normIDs(&mediaID, &senderID, &clientID) {
		return false, domain.ErrNotFound
	}
	var used bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM dm_messages
		               WHERE media_id = $1::uuid AND NOT (sender_user_id = $2::uuid AND client_id = $3::uuid))`,
		mediaID, senderID, clientID).Scan(&used)
	if err != nil {
		return false, fmt.Errorf("check media use: %w", err)
	}
	return used, nil
}

func (r *DMRepo) CanAccessMedia(ctx context.Context, mediaID, userID string) error {
	if !normIDs(&mediaID, &userID) {
		return domain.ErrNotFound
	}
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM dm_messages m
			JOIN dm_participants p ON p.conversation_id = m.conversation_id AND p.user_id = $2::uuid
			WHERE m.media_id = $1::uuid AND m.deleted_at IS NULL
			  AND (p.cleared_before IS NULL OR m.created_at > p.cleared_before))`, mediaID, userID).Scan(&ok)
	if err != nil {
		return fmt.Errorf("check media access: %w", err)
	}
	if !ok {
		return domain.ErrNotFound
	}
	return nil
}
