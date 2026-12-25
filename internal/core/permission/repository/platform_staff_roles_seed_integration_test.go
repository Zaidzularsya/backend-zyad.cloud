//go:build integration

package repository

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/database/migration"
	"zyad.cloud/internal/platform/database/testutil"
)

var platformStaffRoleNames = map[string]string{
	"platform_support":   "Support",
	"platform_sales":     "Sales",
	"platform_finance":   "Finance",
	"platform_marketing": "Marketing",
}

// Daftar literal (bukan wildcard) sesuai spec console platform bagian 10.1.
var expectedPlatformStaffPermissions = map[string][]string{
	"platform_support": {
		"platform.console.access",
		"platform.organization.read",
		"platform.organization.impersonate",
		"user.read",
		"user.update_status",
		"user.session.read",
		"user.session.revoke",
		"platform.social.moderate",
		"notification_log.read",
		"notification_log.retry",
		"audit.read",
	},
	"platform_sales": {
		"platform.console.access",
		"lead.assign",
		"lead.convert",
		"lead.create",
		"lead.delete",
		"lead.read",
		"lead.restore",
		"lead.update",
		"contact.create",
		"contact.delete",
		"contact.read",
		"contact.restore",
		"contact.update",
		"company.create",
		"company.delete",
		"company.link_workspace",
		"company.read",
		"company.restore",
		"company.update",
		"deal.approve_discount",
		"deal.close_lost",
		"deal.close_won",
		"deal.create",
		"deal.delete",
		"deal.move_stage",
		"deal.read",
		"deal.update",
		"pipeline.read",
		"activity.assign",
		"activity.cancel",
		"activity.complete",
		"activity.create",
		"activity.delete",
		"activity.read",
		"activity.update",
		"quotation.approve",
		"quotation.create",
		"quotation.delete",
		"quotation.read",
		"quotation.reject",
		"quotation.send",
		"quotation.update",
		"sales_order.confirm",
		"sales_order.manage",
		"sales_order.read",
		"contract.read",
		"catalog_product.read",
	},
	"platform_finance": {
		"platform.console.access",
		"invoice.cancel",
		"invoice.create",
		"invoice.isolir_flag",
		"invoice.mark_paid",
		"invoice.read",
		"invoice.record_arrears",
		"invoice.send",
		"invoice.update",
		"invoice.void",
		"contract.read",
		"settlement.read",
		"settlement.manage",
		"payout_account.manage",
		"platform.finance.arap.manage",
		"platform.finance.arap.read",
		"platform.finance.asset.manage",
		"platform.finance.asset.read",
		"platform.finance.cashbank.manage",
		"platform.finance.cashbank.read",
		"platform.finance.coa.manage",
		"platform.finance.coa.read",
		"platform.finance.journal.manage",
		"platform.finance.journal.read",
		"platform.finance.tax.manage",
		"platform.finance.tax.read",
		"platform.finance.reports.view",
	},
	"platform_marketing": {
		"platform.console.access",
		"landing.page.archive",
		"landing.page.create",
		"landing.page.delete",
		"landing.page.publish",
		"landing.page.read",
		"landing.page.restore",
		"landing.page.update",
		"landing.section.manage",
		"landing.media.manage",
		"landing.seo.manage",
		"landing.menu.manage",
		"landing.branding.read",
		"landing.branding.update",
		"landing.theme.manage",
		"landing.cta.manage",
		"landing.form.manage",
		"landing.domain.read",
		"landing.submission.read",
		"landing.submission.update",
		"landing.submission.export",
		"landing.preview",
	}}

// Permission yang dipakai menu console dan harus dimiliki super_admin.
var superAdminConsolePermissions = []string{
	"platform.console.access",
	"settlement.read",
	"service_area.manage",
	"catalog_product.update",
	"pipeline.update",
	"landing.page_template.manage",
	"receivable.settings",
}

func rolePermissionNames(t *testing.T, ctx context.Context, db *database.Pool, roleSlug string) []string {
	t.Helper()
	return rolePermissionNamesByScope(t, ctx, db, roleSlug, "all")
}

// scope kosong = semua scope (grant lama super_admin memakai scope organization).
func rolePermissionNamesByScope(t *testing.T, ctx context.Context, db *database.Pool, roleSlug, scope string) []string {
	t.Helper()
	rows, err := db.Query(ctx, `
		SELECT p.permission_name
		FROM role_permissions rp
		JOIN roles r ON r.id = rp.role_id
		JOIN permissions p ON p.id = rp.permission_id
		WHERE r.slug = $1 AND ($2 = '' OR rp.scope = $2)
		ORDER BY p.permission_name
	`, roleSlug, scope)
	if err != nil {
		t.Fatalf("query permissions of %s: %v", roleSlug, err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatalf("scan: %v", err)
		}
		names = append(names, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return names
}

func TestPlatformStaffRolesSeed(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	for slug, wantName := range platformStaffRoleNames {
		var roleName string
		var isSystem bool
		if err := db.QueryRow(ctx, `SELECT role_name, is_system FROM roles WHERE slug = $1`, slug).Scan(&roleName, &isSystem); err != nil {
			t.Fatalf("role %s: %v", slug, err)
		}
		if roleName != wantName || !isSystem {
			t.Fatalf("role %s = (%q, system=%v), want (%q, true)", slug, roleName, isSystem, wantName)
		}

		want := append([]string(nil), expectedPlatformStaffPermissions[slug]...)
		sort.Strings(want)
		got := rolePermissionNames(t, ctx, db, slug)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("permissions of %s mismatch\n got: %v\nwant: %v", slug, got, want)
		}
	}

	var module, action string
	if err := db.QueryRow(ctx, `SELECT module, action FROM permissions WHERE permission_name = 'platform.console.access' AND slug = 'platform.console.access'`).Scan(&module, &action); err != nil {
		t.Fatalf("platform.console.access permission: %v", err)
	}
	if module != "platform" || action != "console_access" {
		t.Fatalf("platform.console.access = (%s, %s)", module, action)
	}

	superAdmin := rolePermissionNamesByScope(t, ctx, db, "super_admin", "")
	have := map[string]bool{}
	for _, n := range superAdmin {
		have[n] = true
	}
	for _, p := range superAdminConsolePermissions {
		if !have[p] {
			t.Errorf("super_admin missing %s", p)
		}
	}
}

func TestPlatformStaffRolesSeedDown(t *testing.T) {
	db := testutil.OpenTestDatabaseKeepNotificationData(t)
	// Migrasi turun menghapus tabel pengirim email; cegah tabrakan dengan tes paket notification.
	testutil.LockPlatformMail(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	dir := findMigrationsDir(t)
	// Selalu kembalikan DB uji ke versi terbaru, juga bila tes gagal.
	t.Cleanup(func() {
		if _, err := migration.Run(context.Background(), db, dir, migration.DirectionUp, 0); err != nil {
			t.Errorf("restore migrations: %v", err)
		}
	})

	before := len(rolePermissionNamesByScope(t, ctx, db, "super_admin", ""))

	// 2 langkah: 000204 (pengirim email platform) berada di atas 000203 (seed role staf).
	if _, err := migration.Run(ctx, db, dir, migration.DirectionDown, 2); err != nil {
		t.Fatalf("migrate down: %v", err)
	}

	var count int
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM roles WHERE slug LIKE 'platform\_%' ESCAPE '\'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("platform roles after down = %d, err=%v", count, err)
	}
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM permissions WHERE permission_name = 'platform.console.access'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("console permission after down = %d, err=%v", count, err)
	}
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM roles WHERE slug = 'super_admin'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("super_admin after down = %d, err=%v", count, err)
	}
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM permissions WHERE permission_name IN ('lead.read','invoice.read','landing.page.read')`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("other permissions after down = %d, err=%v", count, err)
	}
	if after := len(rolePermissionNamesByScope(t, ctx, db, "super_admin", "")); after >= before {
		t.Fatalf("super_admin permissions after down = %d, before = %d; want fewer (console access removed)", after, before)
	}
}

func findMigrationsDir(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		candidate := filepath.Join(dir, "migrations")
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("migrations directory not found")
		}
		dir = parent
	}
}
