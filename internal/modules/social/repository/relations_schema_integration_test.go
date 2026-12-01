//go:build integration

package repository

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/platform/database/testutil"
)

func TestRelationsSchema(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	suffix := strings.ReplaceAll(testutil.UniqueCode("rel"), ".", "-")
	var userID, otherUserID string
	for i, dst := range []*string{&userID, &otherUserID} {
		if err := db.QueryRow(ctx, `
			INSERT INTO users (name, email, status) VALUES ('Relations Test', $1, 'active') RETURNING id
		`, fmt.Sprintf("rel%d-%s@x.test", i, suffix)).Scan(dst); err != nil {
			t.Fatalf("insert user: %v", err)
		}
	}
	var postID string
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_, _ = db.Exec(c, `DELETE FROM social_posts WHERE author_user_id = $1::uuid`, otherUserID)
		_, _ = db.Exec(c, `DELETE FROM users WHERE id = ANY($1::uuid[])`, []string{userID, otherUserID})
	})
	if err := db.QueryRow(ctx, `
		INSERT INTO social_posts (author_user_id, body, status) VALUES ($1, 'halo', 'published') RETURNING id
	`, otherUserID).Scan(&postID); err != nil {
		t.Fatalf("insert post: %v", err)
	}

	tables := []struct{ name, insert string }{
		{"social_follows", `INSERT INTO social_follows (follower_user_id, followee_user_id) VALUES ($1, $2)`},
		{"social_blocks", `INSERT INTO social_blocks (blocker_user_id, blocked_user_id) VALUES ($1, $2)`},
		{"social_mutes", `INSERT INTO social_mutes (muter_user_id, muted_user_id) VALUES ($1, $2)`},
	}
	for _, tc := range tables {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			if _, err := db.Exec(ctx, tc.insert, userID, otherUserID); err != nil {
				t.Fatalf("valid insert: %v", err)
			}
			if _, err := db.Exec(ctx, tc.insert, userID, otherUserID); err == nil {
				t.Fatal("expected primary key violation on duplicate")
			}
			if _, err := db.Exec(ctx, tc.insert, userID, userID); err == nil {
				t.Fatal("expected check violation on self relation")
			}
		})
	}

	t.Run("social_saves", func(t *testing.T) {
		const q = `INSERT INTO social_saves (user_id, post_id) VALUES ($1, $2)`
		if _, err := db.Exec(ctx, q, userID, postID); err != nil {
			t.Fatalf("valid insert: %v", err)
		}
		if _, err := db.Exec(ctx, q, userID, postID); err == nil {
			t.Fatal("expected primary key violation on duplicate")
		}
		if _, err := db.Exec(ctx, `DELETE FROM social_posts WHERE id = $1`, postID); err != nil {
			t.Fatalf("delete post: %v", err)
		}
		var n int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM social_saves WHERE post_id = $1`, postID).Scan(&n); err != nil {
			t.Fatalf("count saves: %v", err)
		}
		if n != 0 {
			t.Fatalf("saves after post delete = %d, want 0 (cascade)", n)
		}
	})
}
