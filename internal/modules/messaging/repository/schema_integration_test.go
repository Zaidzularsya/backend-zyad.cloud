//go:build integration

package repository

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"zyad.cloud/internal/platform/database/testutil"
)

func sqlState(err error) string {
	if pgErr, ok := err.(*pgconn.PgError); ok {
		return pgErr.Code
	}
	return ""
}

func TestMessagingSchema(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	suffix := strings.ReplaceAll(testutil.UniqueCode("msg"), ".", "-")
	var a, b string
	for i, dst := range []*string{&a, &b} {
		if err := db.QueryRow(ctx, `
			INSERT INTO users (name, email, status) VALUES ('Msg Test', $1, 'active') RETURNING id
		`, fmt.Sprintf("msg%d-%s@x.test", i, suffix)).Scan(dst); err != nil {
			t.Fatalf("insert user: %v", err)
		}
	}
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_, _ = db.Exec(c, `DELETE FROM social_media_objects WHERE owner_user_id = ANY($1::uuid[])`, []string{a, b})
		_, _ = db.Exec(c, `DELETE FROM users WHERE id = ANY($1::uuid[])`, []string{a, b})
	})
	low, high := a, b
	if low > high {
		low, high = high, low
	}

	t.Run("conversation pair must be ordered", func(t *testing.T) {
		_, err := db.Exec(ctx, `INSERT INTO dm_conversations (user_low_id, user_high_id) VALUES ($1, $2)`, high, low)
		if sqlState(err) != "23514" {
			t.Fatalf("expected check violation, got %v", err)
		}
	})

	var convID string
	if err := db.QueryRow(ctx, `
		INSERT INTO dm_conversations (user_low_id, user_high_id) VALUES ($1, $2) RETURNING id
	`, low, high).Scan(&convID); err != nil {
		t.Fatalf("insert conversation: %v", err)
	}

	t.Run("client_id is unique per sender", func(t *testing.T) {
		const clientID = "11111111-1111-1111-1111-111111111111"
		q := `INSERT INTO dm_messages (conversation_id, sender_user_id, body, client_id) VALUES ($1, $2, 'hi', $3)`
		if _, err := db.Exec(ctx, q, convID, a, clientID); err != nil {
			t.Fatalf("first message: %v", err)
		}
		if _, err := db.Exec(ctx, q, convID, a, clientID); sqlState(err) != "23505" {
			t.Fatalf("expected unique violation, got %v", err)
		}
		if _, err := db.Exec(ctx, q, convID, b, clientID); err != nil {
			t.Fatalf("same client_id from other sender should pass: %v", err)
		}
	})

	t.Run("one unread notification per group_key", func(t *testing.T) {
		q := `INSERT INTO user_notifications (user_id, type, group_key) VALUES ($1, 'social.like', 'like:post:1')`
		if _, err := db.Exec(ctx, q, a); err != nil {
			t.Fatalf("first notification: %v", err)
		}
		if _, err := db.Exec(ctx, q, a); sqlState(err) != "23505" {
			t.Fatalf("expected unique violation, got %v", err)
		}
		if _, err := db.Exec(ctx, `UPDATE user_notifications SET read_at = now() WHERE user_id = $1`, a); err != nil {
			t.Fatalf("mark read: %v", err)
		}
		if _, err := db.Exec(ctx, q, a); err != nil {
			t.Fatalf("insert after read should pass: %v", err)
		}
	})

	t.Run("social_media_objects accepts dm_photo", func(t *testing.T) {
		if _, err := db.Exec(ctx, `
			INSERT INTO social_media_objects (owner_user_id, kind, status, source_key, content_type, declared_bytes)
			VALUES ($1, 'dm_photo', 'queued', 'dm/x.jpg', 'image/jpeg', 100)
		`, a); err != nil {
			t.Fatalf("insert dm_photo: %v", err)
		}
	})
}
