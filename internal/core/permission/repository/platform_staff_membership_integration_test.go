//go:build integration

package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/database/testutil"
)

func TestAssignUserRoleGlobalPlatformRoleCreatesPlatformMembershipIntegration(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	repo := New(db)

	platformOrgID := platformOrganizationID(t, ctx, db)
	salesRoleID := roleIDBySlug(t, ctx, db, "platform_sales")

	staffID := insertMembershipTestUser(t, ctx, db, "staff")
	if err := repo.AssignUserRole(ctx, staffID, salesRoleID, nil, ""); err != nil {
		t.Fatalf("AssignUserRole() error = %v", err)
	}
	if err := repo.AssignUserRole(ctx, staffID, salesRoleID, nil, ""); err != nil {
		t.Fatalf("AssignUserRole() second call error = %v", err)
	}
	if got := countActiveMemberships(t, ctx, db, staffID, platformOrgID); got != 1 {
		t.Fatalf("active platform memberships = %d, want 1", got)
	}

	var regularRoleID string
	if err := db.QueryRow(ctx, `
		INSERT INTO roles (role_name, slug, description)
		VALUES ($1, $1, 'non platform role')
		RETURNING id
	`, fmt.Sprintf("regular_role_%d", time.Now().UnixNano())).Scan(&regularRoleID); err != nil {
		t.Fatalf("create role: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec(context.Background(), `DELETE FROM roles WHERE id = $1`, regularRoleID) })

	regularID := insertMembershipTestUser(t, ctx, db, "regular")
	if err := repo.AssignUserRole(ctx, regularID, regularRoleID, nil, ""); err != nil {
		t.Fatalf("AssignUserRole() regular error = %v", err)
	}
	if got := countActiveMemberships(t, ctx, db, regularID, platformOrgID); got != 0 {
		t.Fatalf("regular user platform memberships = %d, want 0", got)
	}

	bulkID := insertMembershipTestUser(t, ctx, db, "bulk")
	if err := repo.AssignUserRoles(ctx, bulkID, []string{salesRoleID}); err != nil {
		t.Fatalf("AssignUserRoles() error = %v", err)
	}
	if got := countActiveMemberships(t, ctx, db, bulkID, platformOrgID); got != 1 {
		t.Fatalf("bulk platform memberships = %d, want 1", got)
	}
}

func platformOrganizationID(t *testing.T, ctx context.Context, db *database.Pool) string {
	t.Helper()
	var id string
	if err := db.QueryRow(ctx, `
		SELECT id::text FROM organizations
		WHERE type = 'platform' AND deleted_at IS NULL
		ORDER BY created_at LIMIT 1
	`).Scan(&id); err != nil {
		t.Skipf("platform organization not available in test database: %v", err)
	}
	return id
}

func roleIDBySlug(t *testing.T, ctx context.Context, db *database.Pool, slug string) string {
	t.Helper()
	var id string
	if err := db.QueryRow(ctx, `SELECT id::text FROM roles WHERE slug = $1`, slug).Scan(&id); err != nil {
		t.Fatalf("find role %s: %v", slug, err)
	}
	return id
}

func insertMembershipTestUser(t *testing.T, ctx context.Context, db *database.Pool, label string) string {
	t.Helper()
	var id string
	if err := db.QueryRow(ctx, `
		INSERT INTO users (name, email, status)
		VALUES ($1, $2, 'active')
		RETURNING id
	`, "Membership "+label, fmt.Sprintf("membership-%s-%d@example.test", label, time.Now().UnixNano())).Scan(&id); err != nil {
		t.Fatalf("create user: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, id) })
	return id
}

func countActiveMemberships(t *testing.T, ctx context.Context, db *database.Pool, userID, orgID string) int {
	t.Helper()
	var count int
	if err := db.QueryRow(ctx, `
		SELECT count(*) FROM organization_memberships
		WHERE user_id = $1 AND organization_id = $2 AND status = 'active' AND removed_at IS NULL
	`, userID, orgID).Scan(&count); err != nil {
		t.Fatalf("count memberships: %v", err)
	}
	return count
}
