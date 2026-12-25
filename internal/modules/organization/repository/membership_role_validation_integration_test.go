//go:build integration

package repository

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"zyad.cloud/internal/platform/database/testutil"
)

func TestValidateRoleIDsRejectsPlatformRolesIntegration(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var tenantRoleID string
	if err := db.QueryRow(ctx, `
		INSERT INTO roles (role_name, slug, description)
		VALUES ($1, $1, 'tenant role')
		RETURNING id
	`, fmt.Sprintf("tenant_role_%d", time.Now().UnixNano())).Scan(&tenantRoleID); err != nil {
		t.Fatalf("create role: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec(context.Background(), `DELETE FROM roles WHERE id = $1`, tenantRoleID) })

	for _, slug := range []string{"super_admin", "platform_sales", "platform_support"} {
		var roleID string
		if err := db.QueryRow(ctx, `SELECT id::text FROM roles WHERE slug = $1`, slug).Scan(&roleID); err != nil {
			t.Fatalf("find role %s: %v", slug, err)
		}
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		err = validateRoleIDs(ctx, tx, []string{tenantRoleID, roleID})
		_ = tx.Rollback(ctx)
		if !errors.Is(err, ErrRoleNotAssignable) {
			t.Fatalf("validateRoleIDs(%s) error = %v, want ErrRoleNotAssignable", slug, err)
		}
	}

	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(ctx)
	if err := validateRoleIDs(ctx, tx, []string{tenantRoleID}); err != nil {
		t.Fatalf("validateRoleIDs(tenant role) error = %v, want nil", err)
	}
}
