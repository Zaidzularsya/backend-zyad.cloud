//go:build integration

package repository

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/platform/database/testutil"
)

func TestModerationSchema(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	suffix := strings.ReplaceAll(testutil.UniqueCode("mod"), ".", "-")
	var reporterID, authorID string
	for i, dst := range []*string{&reporterID, &authorID} {
		if err := db.QueryRow(ctx, `
			INSERT INTO users (name, email, status) VALUES ('Moderation Test', $1, 'active') RETURNING id::text
		`, fmt.Sprintf("mod%d-%s@x.test", i, suffix)).Scan(dst); err != nil {
			t.Fatalf("insert user: %v", err)
		}
	}
	var postID, deletedPostID string
	if err := db.QueryRow(ctx, `
		INSERT INTO social_posts (author_user_id, body, status, published_at)
		VALUES ($1, 'halo', 'published', now()) RETURNING id::text
	`, authorID).Scan(&postID); err != nil {
		t.Fatalf("insert post: %v", err)
	}
	if err := db.QueryRow(ctx, `
		INSERT INTO social_posts (author_user_id, body, status, published_at, deleted_at)
		VALUES ($1, 'dihapus', 'published', now(), now()) RETURNING id::text
	`, authorID).Scan(&deletedPostID); err != nil {
		t.Fatalf("insert deleted post: %v", err)
	}
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_, _ = db.Exec(c, `DELETE FROM social_posts WHERE author_user_id = $1::uuid`, authorID)
		_, _ = db.Exec(c, `DELETE FROM users WHERE id IN ($1::uuid, $2::uuid)`, reporterID, authorID)
	})

	const insertReport = `
		INSERT INTO social_reports (reporter_user_id, target_type, target_id, reason)
		VALUES ($1, 'post', $2, $3)`
	if _, err := db.Exec(ctx, insertReport, reporterID, postID, "bogus"); err == nil {
		t.Fatal("expected check violation for reason 'bogus'")
	}
	if _, err := db.Exec(ctx, insertReport, reporterID, postID, "spam"); err != nil {
		t.Fatalf("insert report: %v", err)
	}
	if _, err := db.Exec(ctx, insertReport, reporterID, postID, "fraud"); err == nil {
		t.Fatal("expected unique violation for duplicate open report")
	}
	if _, err := db.Exec(ctx, `UPDATE social_reports SET status = 'resolved' WHERE reporter_user_id = $1`, reporterID); err != nil {
		t.Fatalf("resolve report: %v", err)
	}
	if _, err := db.Exec(ctx, insertReport, reporterID, postID, "fraud"); err != nil {
		t.Fatalf("re-report after resolve: %v", err)
	}

	var state string
	if err := db.QueryRow(ctx, `SELECT moderation_state FROM social_posts WHERE id = $1`, postID).Scan(&state); err != nil || state != "visible" {
		t.Fatalf("post moderation_state = %q, err = %v; want visible", state, err)
	}
	if _, err := db.Exec(ctx, `UPDATE social_posts SET moderation_state = 'hidden_pending_review' WHERE id = $1`, postID); err != nil {
		t.Fatalf("set hidden_pending_review: %v", err)
	}
	if _, err := db.Exec(ctx, `UPDATE social_posts SET moderation_state = 'bogus' WHERE id = $1`, postID); err == nil {
		t.Fatal("expected check violation for post moderation_state 'bogus'")
	}
	var commentID string
	if err := db.QueryRow(ctx, `
		INSERT INTO social_comments (post_id, author_user_id, body) VALUES ($1, $2, 'komentar') RETURNING id::text
	`, postID, authorID).Scan(&commentID); err != nil {
		t.Fatalf("insert comment: %v", err)
	}
	if err := db.QueryRow(ctx, `SELECT moderation_state FROM social_comments WHERE id = $1`, commentID).Scan(&state); err != nil || state != "visible" {
		t.Fatalf("comment moderation_state = %q, err = %v; want visible", state, err)
	}
	if _, err := db.Exec(ctx, `UPDATE social_comments SET moderation_state = 'hidden_pending_review' WHERE id = $1`, commentID); err == nil {
		t.Fatal("expected check violation: comment cannot be hidden_pending_review")
	}

	if _, err := db.Exec(ctx, `INSERT INTO social_user_states (user_id) VALUES ($1)`, authorID); err != nil {
		t.Fatalf("insert user state: %v", err)
	}
	if err := db.QueryRow(ctx, `SELECT state FROM social_user_states WHERE user_id = $1`, authorID).Scan(&state); err != nil || state != "active" {
		t.Fatalf("user state default = %q, err = %v; want active", state, err)
	}
	if _, err := db.Exec(ctx, `UPDATE social_user_states SET state = 'bogus' WHERE user_id = $1`, authorID); err == nil {
		t.Fatal("expected check violation for user state 'bogus'")
	}

	// Media: quarantine_state defaults to none; backfill moves purge_after media of deleted posts to pending
	// (rows the old janitor already purged, status 'deleted', are left alone).
	var mediaID, failedMediaID string
	if err := db.QueryRow(ctx, `
		INSERT INTO social_media_objects (owner_user_id, kind, status, post_id, position, purge_after)
		VALUES ($1, 'photo', 'ready', $2, 0, now() + interval '7 days') RETURNING id::text
	`, authorID, deletedPostID).Scan(&mediaID); err != nil {
		t.Fatalf("insert media: %v", err)
	}
	if err := db.QueryRow(ctx, `
		INSERT INTO social_media_objects (owner_user_id, kind, status, purge_after)
		VALUES ($1, 'photo', 'failed', now() + interval '7 days') RETURNING id::text
	`, authorID).Scan(&failedMediaID); err != nil {
		t.Fatalf("insert failed media: %v", err)
	}
	if err := db.QueryRow(ctx, `SELECT quarantine_state FROM social_media_objects WHERE id = $1`, mediaID).Scan(&state); err != nil || state != "none" {
		t.Fatalf("quarantine_state default = %q, err = %v; want none", state, err)
	}
	if _, err := db.Exec(ctx, `UPDATE social_media_objects SET quarantine_state = 'bogus' WHERE id = $1`, mediaID); err == nil {
		t.Fatal("expected check violation for quarantine_state 'bogus'")
	}

	// Re-run the (idempotent) backfill statement straight from the migration file.
	raw, err := os.ReadFile("../../../../migrations/000199_social_moderation.up.sql")
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	backfill := regexp.MustCompile(`(?s)UPDATE social_media_objects.*?;`).FindString(string(raw))
	if backfill == "" {
		t.Fatal("backfill statement not found in migration")
	}
	if _, err := db.Exec(ctx, backfill); err != nil {
		t.Fatalf("run backfill: %v", err)
	}
	var purgeAfterNull, nextAtSet bool
	if err := db.QueryRow(ctx, `SELECT quarantine_state, purge_after IS NULL, quarantine_next_at IS NOT NULL FROM social_media_objects WHERE id = $1`, mediaID).Scan(&state, &purgeAfterNull, &nextAtSet); err != nil {
		t.Fatal(err)
	}
	if state != "pending" || !purgeAfterNull || !nextAtSet {
		t.Fatalf("deleted-post media after backfill: state = %q, purge_after null = %v, quarantine_next_at set = %v; want pending/true/true", state, purgeAfterNull, nextAtSet)
	}
	if err := db.QueryRow(ctx, `SELECT quarantine_state, purge_after IS NULL FROM social_media_objects WHERE id = $1`, failedMediaID).Scan(&state, &purgeAfterNull); err != nil {
		t.Fatal(err)
	}
	if state != "none" || purgeAfterNull {
		t.Fatalf("failed media after backfill: state = %q, purge_after null = %v; want none/false", state, purgeAfterNull)
	}

	// Storage alert dedup key.
	const insertAlert = `INSERT INTO social_storage_alerts (threshold, alert_date) VALUES (80, DATE '2099-01-01')`
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_, _ = db.Exec(c, `DELETE FROM social_storage_alerts WHERE alert_date = DATE '2099-01-01'`)
	})
	if _, err := db.Exec(ctx, insertAlert); err != nil {
		t.Fatalf("insert alert: %v", err)
	}
	if _, err := db.Exec(ctx, insertAlert); err == nil {
		t.Fatal("expected primary key violation on duplicate storage alert")
	}

	grants := func(permission string) []string {
		rows, err := db.Query(ctx, `
			SELECT r.slug FROM role_permissions rp
			JOIN permissions p ON p.id = rp.permission_id
			JOIN roles r ON r.id = rp.role_id
			WHERE p.permission_name = $1 ORDER BY r.slug`, permission)
		if err != nil {
			t.Fatalf("query grants %s: %v", permission, err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	if got := grants("platform.social.purge"); len(got) != 1 || got[0] != "super_admin" {
		t.Fatalf("platform.social.purge roles = %v, want [super_admin]", got)
	}
	if got := grants("platform.social.moderate"); len(got) != 1 || got[0] != "super_admin" {
		t.Fatalf("platform.social.moderate roles = %v, want [super_admin]", got)
	}
	has := func(list []string, slug string) bool {
		for _, s := range list {
			if s == slug {
				return true
			}
		}
		return false
	}
	if got := grants("social.moderate"); !has(got, "organization_owner") {
		t.Fatalf("social.moderate roles = %v, want organization_owner included", got)
	}

	var templates int
	if err := db.QueryRow(ctx, `
		SELECT count(*) FROM notification_templates
		WHERE code IN ('social.moderation_post_hidden', 'social.media_storage_warning')
			AND channel = 'email' AND locale = 'id-ID' AND is_active
	`).Scan(&templates); err != nil || templates != 2 {
		t.Fatalf("moderation templates = %d, err = %v; want 2", templates, err)
	}
}
