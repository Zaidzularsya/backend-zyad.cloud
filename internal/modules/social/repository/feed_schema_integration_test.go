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

func TestFeedSchema(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	suffix := strings.ReplaceAll(testutil.UniqueCode("feed"), ".", "-")
	var userID, otherUserID string
	for i, dst := range []*string{&userID, &otherUserID} {
		if err := db.QueryRow(ctx, `
			INSERT INTO users (name, email, status) VALUES ('Feed Test', $1, 'active') RETURNING id
		`, fmt.Sprintf("feed%d-%s@x.test", i, suffix)).Scan(dst); err != nil {
			t.Fatalf("insert user: %v", err)
		}
	}
	var regionCode string
	if err := db.QueryRow(ctx, `SELECT code FROM regions LIMIT 1`).Scan(&regionCode); err != nil {
		t.Fatalf("pick region: %v", err)
	}
	var postID, commentID string
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_, _ = db.Exec(c, `DELETE FROM social_events WHERE user_id = $1::uuid`, userID)
		_, _ = db.Exec(c, `DELETE FROM social_media_objects WHERE owner_user_id = $1::uuid`, userID)
		_, _ = db.Exec(c, `DELETE FROM social_posts WHERE author_user_id = $1::uuid`, userID)
		_, _ = db.Exec(c, `DELETE FROM users WHERE id = ANY($1::uuid[])`, []string{userID, otherUserID})
	})

	if err := db.QueryRow(ctx, `
		INSERT INTO social_posts (author_user_id, body, status) VALUES ($1, 'halo', 'processing') RETURNING id
	`, userID).Scan(&postID); err != nil {
		t.Fatalf("insert post: %v", err)
	}
	insertMedia := func(pos int) error {
		_, err := db.Exec(ctx, `
			INSERT INTO social_media_objects (owner_user_id, kind, status, source_key, content_type, declared_bytes, post_id, position)
			VALUES ($1, 'photo', 'queued', 'upload/2026/11/x.jpg', 'image/jpeg', 100, $2, $3)
		`, userID, postID, pos)
		return err
	}
	if err := insertMedia(0); err != nil {
		t.Fatalf("insert media: %v", err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO social_post_regions (post_id, region_code) VALUES ($1, $2)`, postID, regionCode); err != nil {
		t.Fatalf("insert region: %v", err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO social_post_likes (post_id, user_id) VALUES ($1, $2)`, postID, otherUserID); err != nil {
		t.Fatalf("insert like: %v", err)
	}
	if err := db.QueryRow(ctx, `
		INSERT INTO social_comments (post_id, author_user_id, body) VALUES ($1, $2, 'komentar') RETURNING id
	`, postID, otherUserID).Scan(&commentID); err != nil {
		t.Fatalf("insert comment: %v", err)
	}

	t.Run("reply references an existing comment", func(t *testing.T) {
		if _, err := db.Exec(ctx, `
			INSERT INTO social_comments (post_id, author_user_id, parent_comment_id, body) VALUES ($1, $2, $3, 'balasan')
		`, postID, userID, commentID); err != nil {
			t.Fatalf("insert reply: %v", err)
		}
		if _, err := db.Exec(ctx, `
			INSERT INTO social_comments (post_id, author_user_id, parent_comment_id, body)
			VALUES ($1, $2, '00000000-0000-0000-0000-000000000001', 'yatim')
		`, postID, userID); err == nil {
			t.Fatal("expected FK violation for unknown parent_comment_id")
		}
	})

	t.Run("check constraints", func(t *testing.T) {
		if _, err := db.Exec(ctx, `INSERT INTO social_posts (author_user_id, status) VALUES ($1, 'bogus')`, userID); err == nil {
			t.Fatal("expected status check violation")
		}
		if err := insertMedia(0); err == nil {
			t.Fatal("expected unique (post_id, position) violation")
		}
		if err := insertMedia(4); err == nil {
			t.Fatal("expected position range check violation")
		}
	})

	t.Run("events are partitioned by month with a default partition", func(t *testing.T) {
		partition := func(at time.Time) string {
			var name string
			if err := db.QueryRow(ctx, `
				INSERT INTO social_events (user_id, post_id, type, created_at) VALUES ($1, $2, 'view', $3)
				RETURNING tableoid::regclass::text
			`, userID, postID, at).Scan(&name); err != nil {
				t.Fatalf("insert event: %v", err)
			}
			return name
		}
		if got := partition(time.Now().AddDate(-5, 0, 0)); got != "social_events_default" {
			t.Fatalf("old event partition = %s, want social_events_default", got)
		}
		now := time.Now().UTC()
		if got, want := partition(now), "social_events_"+now.Format("200601"); got != want {
			t.Fatalf("current event partition = %s, want %s", got, want)
		}
	})
}
