//go:build integration

package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	"zyad.cloud/internal/modules/user/model"
	"zyad.cloud/internal/modules/user/service"
	"zyad.cloud/internal/platform/database/testutil"
)

func TestUserRepositoryCreateUserWithPlatformRoleCreatesPlatformMembershipIntegration(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewUserRepository(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var platformOrgID string
	if err := db.QueryRow(ctx, `
		SELECT id::text FROM organizations
		WHERE type = 'platform' AND deleted_at IS NULL
		ORDER BY created_at LIMIT 1
	`).Scan(&platformOrgID); err != nil {
		t.Skipf("platform organization not available in test database: %v", err)
	}
	var supportRoleID string
	if err := db.QueryRow(ctx, `SELECT id::text FROM roles WHERE slug = 'platform_support'`).Scan(&supportRoleID); err != nil {
		t.Fatalf("find platform_support role: %v", err)
	}

	suffix := time.Now().UnixNano()
	userID, err := repo.CreateUser(ctx, service.NewUser{
		Name:   "Platform Staff Invite",
		Email:  fmt.Sprintf("staff-invite-%d@example.test", suffix),
		Status: model.UserStatusInvited,
		Roles:  []service.NewUserRole{{RoleID: supportRoleID}},
	})
	if err != nil {
		t.Fatalf("CreateUser() error = %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID) })

	var count int
	if err := db.QueryRow(ctx, `
		SELECT count(*) FROM organization_memberships
		WHERE user_id = $1 AND organization_id = $2 AND status = 'active' AND removed_at IS NULL
	`, userID, platformOrgID).Scan(&count); err != nil {
		t.Fatalf("count memberships: %v", err)
	}
	if count != 1 {
		t.Fatalf("active platform memberships = %d, want 1", count)
	}
}

func TestUserRepositoryGlobalRoleSlugsFallsBackToRoleNameIntegration(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewUserRepository(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	suffix := time.Now().UnixNano()
	userID := insertListUser(t, ctx, db, fmt.Sprintf("global-slugs-%d@example.test", suffix), "Global Slugs", model.UserStatusActive, nil)
	roleName := fmt.Sprintf("legacy_role_%d", suffix)
	var roleID string
	if err := db.QueryRow(ctx, `
		INSERT INTO roles (role_name, slug, is_system)
		VALUES ($1, '', false)
		RETURNING id
	`, roleName).Scan(&roleID); err != nil {
		t.Fatalf("insert role: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
		_, _ = db.Exec(context.Background(), `DELETE FROM roles WHERE id = $1`, roleID)
	})
	if _, err := db.Exec(ctx, `INSERT INTO user_roles (user_id, role_id) VALUES ($1, $2)`, userID, roleID); err != nil {
		t.Fatalf("assign role: %v", err)
	}

	slugs, err := repo.GlobalRoleSlugs(ctx, userID)
	if err != nil {
		t.Fatalf("GlobalRoleSlugs() error = %v", err)
	}
	if len(slugs) != 1 || slugs[0] != roleName {
		t.Fatalf("GlobalRoleSlugs() = %v, want [%s]", slugs, roleName)
	}
}
