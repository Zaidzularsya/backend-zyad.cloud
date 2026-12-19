//go:build integration

package seeder

import (
	"context"
	"testing"

	"zyad.cloud/internal/platform/database/testutil"
)

func TestSeedPlatformStaffCreatesAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	db := testutil.OpenTestDatabase(t)

	var orgID string
	createdOrg := false
	err := db.QueryRow(ctx, `SELECT id::text FROM organizations WHERE type = 'platform' AND deleted_at IS NULL LIMIT 1`).Scan(&orgID)
	if err != nil {
		if err := db.QueryRow(ctx, `
			INSERT INTO organizations (name, slug, type, status, created_at, updated_at)
			VALUES ('Staff Seed Test Platform', 'staff-seed-test-platform', 'platform', 'active', now(), now())
			RETURNING id::text`).Scan(&orgID); err != nil {
			t.Fatalf("create platform org: %v", err)
		}
		createdOrg = true
	}

	emails := []string{"staf.support@zyad.test", "staf.sales@zyad.test", "staf.finance@zyad.test", "staf.marketing@zyad.test"}
	cleanup := func() {
		c := context.Background()
		_, _ = db.Exec(c, `DELETE FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE email = ANY($1))`, emails)
		_, _ = db.Exec(c, `DELETE FROM organization_memberships WHERE user_id IN (SELECT id FROM users WHERE email = ANY($1))`, emails)
		_, _ = db.Exec(c, `DELETE FROM auth_identities WHERE user_id IN (SELECT id FROM users WHERE email = ANY($1))`, emails)
		_, _ = db.Exec(c, `DELETE FROM user_profiles WHERE user_id IN (SELECT id FROM users WHERE email = ANY($1))`, emails)
		_, _ = db.Exec(c, `DELETE FROM users WHERE email = ANY($1)`, emails)
		if createdOrg {
			_, _ = db.Exec(c, `DELETE FROM organizations WHERE id = $1::uuid`, orgID)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	hashes := func() map[string]string {
		out := map[string]string{}
		rows, err := db.Query(ctx, `SELECT email, password_hash FROM users WHERE email = ANY($1)`, emails)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var e, h string
			if err := rows.Scan(&e, &h); err != nil {
				t.Fatal(err)
			}
			out[e] = h
		}
		return out
	}
	count := func(q string) int {
		var n int
		if err := db.QueryRow(ctx, q, emails).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	res, err := SeedPlatformStaff(ctx, db, PlatformStaffSeedConfig{Password: "first-password-123", AppEnv: "development"})
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	if len(res) != 4 {
		t.Fatalf("expected 4 results, got %d", len(res))
	}
	wantRoles := []string{"platform_support", "platform_sales", "platform_finance", "platform_marketing"}
	for i, r := range res {
		if !r.Created || r.Email != emails[i] || r.RoleSlug != wantRoles[i] {
			t.Fatalf("unexpected result %d: %+v", i, r)
		}
		var verified, active bool
		if err := db.QueryRow(ctx, `SELECT email_verified_at IS NOT NULL, status = 'active' FROM users WHERE id = $1::uuid`, r.UserID).Scan(&verified, &active); err != nil || !verified || !active {
			t.Fatalf("user %s verified=%v active=%v err=%v", r.Email, verified, active, err)
		}
		var m int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM organization_memberships WHERE user_id = $1::uuid AND organization_id = $2::uuid AND status = 'active'`, r.UserID, orgID).Scan(&m); err != nil || m != 1 {
			t.Fatalf("membership %s count=%d err=%v", r.Email, m, err)
		}
		var ur int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM user_roles ur JOIN roles ro ON ro.id = ur.role_id WHERE ur.user_id = $1::uuid AND ur.organization_id IS NULL AND ro.slug = $2`, r.UserID, r.RoleSlug).Scan(&ur); err != nil || ur != 1 {
			t.Fatalf("user_roles %s count=%d err=%v", r.Email, ur, err)
		}
	}
	h1 := hashes()

	res, err = SeedPlatformStaff(ctx, db, PlatformStaffSeedConfig{Password: "second-password-123", AppEnv: "development"})
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	for _, r := range res {
		if r.Created {
			t.Fatalf("second run should not create: %+v", r)
		}
	}
	if count(`SELECT count(*) FROM users WHERE email = ANY($1)`) != 4 ||
		count(`SELECT count(*) FROM organization_memberships WHERE user_id IN (SELECT id FROM users WHERE email = ANY($1))`) != 4 ||
		count(`SELECT count(*) FROM user_roles WHERE user_id IN (SELECT id FROM users WHERE email = ANY($1))`) != 4 {
		t.Fatal("row counts changed on second run")
	}
	for e, h := range hashes() {
		if h != h1[e] {
			t.Fatalf("hash for %s changed without ResetPassword", e)
		}
	}

	if _, err := SeedPlatformStaff(ctx, db, PlatformStaffSeedConfig{Password: "third-password-123", AppEnv: "development", ResetPassword: true}); err != nil {
		t.Fatalf("third run: %v", err)
	}
	for e, h := range hashes() {
		if h == h1[e] {
			t.Fatalf("hash for %s not changed with ResetPassword", e)
		}
	}
}
