//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	"zyad.cloud/internal/platform/database/testutil"
)

func TestPlatformMailMigrationCategories(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	testutil.LockPlatformMail(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	want := map[string]string{
		"auth.email_verification":          "account",
		"auth.password_reset":              "account",
		"auth.password_changed":            "account",
		"security.new_login":               "account",
		"user.invitation":                  "account",
		"permission.updated":               "account",
		"social.customer_claim_invite":     "account",
		"payment.paid":                     "billing",
		"landing.activation_paid":          "billing",
		"receivable.invoice_send_failed":   "billing",
		"self_serve.workspace_suspended":   "billing",
		"self_serve.workspace_reactivated": "billing",
		"whatsapp.session_disconnected":    "support",
		"mikrotik.isolation_task_failed":   "support",
		"social.moderation_post_hidden":    "support",
		"social.media_storage_warning":     "support",
		"crm.quotation_approved":           "support",
		"crm.quotation_revision_requested": "support",
		"crm.sales_order_created":          "support",
		"lead.created":                     "support",
	}
	for _, code := range []string{"receivable.payout_account_submitted", "receivable.payout_account_verified", "receivable.payout_account_rejected", "receivable.payout_account_assigned"} {
		want[code] = "billing"
	}

	for code, category := range want {
		var got string
		var n int
		if err := db.QueryRow(ctx, `
			SELECT COALESCE(MIN(category), ''), COUNT(*) FROM notification_templates WHERE code = $1
		`, code).Scan(&got, &n); err != nil {
			t.Fatalf("query category for %s: %v", code, err)
		}
		if n == 0 {
			t.Errorf("template %s tidak ditemukan", code)
			continue
		}
		if got != category {
			t.Errorf("code %s: category = %q, want %q", code, got, category)
		}
	}

	var info int
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM notification_templates WHERE category = 'info'`).Scan(&info); err != nil {
		t.Fatalf("count info: %v", err)
	}
	if info != 0 {
		t.Errorf("rows with category info = %d, want 0", info)
	}
}

func TestPlatformMailPermissionsGrantedToSuperAdmin(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	testutil.LockPlatformMail(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for _, name := range []string{"platform.mail.sender.read", "platform.mail.sender.manage"} {
		var module string
		if err := db.QueryRow(ctx, `SELECT module FROM permissions WHERE permission_name = $1`, name).Scan(&module); err != nil {
			t.Fatalf("permission %s: %v", name, err)
		}
		if module != "platform_mail" {
			t.Errorf("permission %s module = %q", name, module)
		}
		var granted int
		if err := db.QueryRow(ctx, `
			SELECT COUNT(*) FROM role_permissions rp
			JOIN roles r ON r.id = rp.role_id
			JOIN permissions p ON p.id = rp.permission_id
			WHERE r.slug = 'super_admin' AND p.permission_name = $1
		`, name).Scan(&granted); err != nil {
			t.Fatalf("grant %s: %v", name, err)
		}
		if granted != 1 {
			t.Errorf("super_admin grants for %s = %d, want 1", name, granted)
		}
	}
}

func TestPlatformMailSendersCategoryUnique(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	testutil.LockPlatformMail(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var transportID string
	if err := db.QueryRow(ctx, `
		INSERT INTO platform_mail_transports (name, host, port, security, username, password_encrypted)
		VALUES ('uji', 'smtp.example.test', 587, 'starttls', 'user', 'enc')
		RETURNING id
	`).Scan(&transportID); err != nil {
		t.Fatalf("insert transport: %v", err)
	}
	t.Cleanup(func() {
		c, cn := context.WithTimeout(context.Background(), 10*time.Second)
		defer cn()
		_, _ = db.Exec(c, `DELETE FROM platform_mail_senders WHERE transport_id = $1`, transportID)
		_, _ = db.Exec(c, `DELETE FROM platform_mail_transports WHERE id = $1`, transportID)
	})

	insert := `INSERT INTO platform_mail_senders (category, from_email, from_name, transport_id) VALUES ('billing', 'billing@example.test', 'Billing', $1)`
	if _, err := db.Exec(ctx, insert, transportID); err != nil {
		t.Fatalf("first sender: %v", err)
	}
	if _, err := db.Exec(ctx, insert, transportID); err == nil {
		t.Fatal("second sender with same category: want unique violation, got nil")
	}
	if _, err := db.Exec(ctx, `INSERT INTO platform_mail_senders (category, from_email, from_name, transport_id) VALUES ('bogus', 'a@example.test', 'A', $1)`, transportID); err == nil {
		t.Fatal("invalid category: want check violation, got nil")
	}
}
