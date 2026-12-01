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

func TestPagesSchema(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	suffix := strings.ReplaceAll(testutil.UniqueCode("pg"), ".", "-")
	var orgID, userID string
	if err := db.QueryRow(ctx, `
		INSERT INTO organizations (type, slug, name, status, data_placement)
		VALUES ('customer', $1, $1, 'active', 'shared') RETURNING id::text
	`, "page-"+suffix).Scan(&orgID); err != nil {
		t.Fatalf("insert organization: %v", err)
	}
	if err := db.QueryRow(ctx, `
		INSERT INTO users (name, email, status) VALUES ('Pages Test', $1, 'active') RETURNING id::text
	`, fmt.Sprintf("pg-%s@x.test", suffix)).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_, _ = db.Exec(c, `DELETE FROM social_posts WHERE author_user_id = $1::uuid`, userID)
		_, _ = db.Exec(c, `DELETE FROM social_pages WHERE organization_id = $1::uuid`, orgID)
		_, _ = db.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, userID)
		_, _ = db.Exec(c, `DELETE FROM organizations WHERE id = $1::uuid`, orgID)
	})

	const insertPage = `
		INSERT INTO social_pages (organization_id, status, display_name, activated_by, activated_at, refreshed_at)
		VALUES ($1, $2, 'Page Test', $3, now(), now())`

	if _, err := db.Exec(ctx, insertPage, orgID, "bogus", userID); err == nil {
		t.Fatal("expected check violation for status 'bogus'")
	}
	if _, err := db.Exec(ctx, insertPage, orgID, "active", userID); err != nil {
		t.Fatalf("insert page: %v", err)
	}
	var areas int
	if err := db.QueryRow(ctx, `SELECT cardinality(service_area_codes) FROM social_pages WHERE organization_id = $1`, orgID).Scan(&areas); err != nil || areas != 0 {
		t.Fatalf("default service_area_codes cardinality = %d, err = %v; want 0", areas, err)
	}

	const follow = `INSERT INTO social_page_follows (user_id, organization_id) VALUES ($1, $2)`
	if _, err := db.Exec(ctx, follow, userID, orgID); err != nil {
		t.Fatalf("insert follow: %v", err)
	}
	if _, err := db.Exec(ctx, follow, userID, orgID); err == nil {
		t.Fatal("expected primary key violation on duplicate follow")
	}

	var postID string
	if err := db.QueryRow(ctx, `
		INSERT INTO social_posts (author_user_id, body, status, page_organization_id)
		VALUES ($1, 'halo halaman', 'published', $2) RETURNING id::text
	`, userID, orgID).Scan(&postID); err != nil {
		t.Fatalf("insert page post: %v", err)
	}

	// Page post must reference an existing page.
	if _, err := db.Exec(ctx, `
		INSERT INTO social_posts (author_user_id, body, status, page_organization_id)
		VALUES ($1, 'x', 'published', gen_random_uuid())
	`, userID); err == nil {
		t.Fatal("expected fk violation for unknown page_organization_id")
	}

	rows, err := db.Query(ctx, `
		SELECT r.slug
		FROM role_permissions rp
		JOIN permissions p ON p.id = rp.permission_id
		JOIN roles r ON r.id = rp.role_id
		WHERE p.permission_name = $1
		ORDER BY r.slug`, "social.page.manage")
	if err != nil {
		t.Fatalf("query grants: %v", err)
	}
	var manage []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		manage = append(manage, s)
	}
	rows.Close()
	if len(manage) != 1 || manage[0] != "organization_owner" {
		t.Fatalf("social.page.manage roles = %v, want [organization_owner]", manage)
	}

	var ownerHasPost bool
	if err := db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM role_permissions rp
			JOIN permissions p ON p.id = rp.permission_id
			JOIN roles r ON r.id = rp.role_id
			WHERE p.permission_name = 'social.post' AND r.slug = 'organization_owner')
	`).Scan(&ownerHasPost); err != nil || !ownerHasPost {
		t.Fatalf("social.post granted to organization_owner = %v, err = %v", ownerHasPost, err)
	}
}
