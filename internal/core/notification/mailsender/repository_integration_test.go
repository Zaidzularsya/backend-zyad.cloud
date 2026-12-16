//go:build integration

package mailsender

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/database/testutil"
)

const testCipher = "enc:test-ciphertext"

func clean(ctx context.Context, db *database.Pool) {
	_, _ = db.Exec(ctx, `DELETE FROM audit_logs WHERE module = 'platform_mail'`)
	_, _ = db.Exec(ctx, `DELETE FROM platform_mail_senders`)
	_, _ = db.Exec(ctx, `DELETE FROM platform_mail_transports`)
}

func setup(t *testing.T) (*Repository, *database.Pool, context.Context) {
	t.Helper()
	db := testutil.OpenTestDatabaseKeepNotificationData(t)
	testutil.LockPlatformMail(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	clean(ctx, db)
	t.Cleanup(func() { clean(context.Background(), db) })
	return NewRepository(db.Pool), db, ctx
}

func newTransport() *Transport {
	return &Transport{Name: "Utama", Host: "smtp.example.test", Port: 587, Security: "starttls",
		Username: "user@example.test", PasswordEncrypted: testCipher, IsActive: true}
}

func TestCreateTransportRejectsSecond(t *testing.T) {
	repo, _, ctx := setup(t)
	if err := repo.CreateTransport(ctx, newTransport(), AuditContext{}); err != nil {
		t.Fatalf("create first: %v", err)
	}
	if err := repo.CreateTransport(ctx, newTransport(), AuditContext{}); !errors.Is(err, ErrTransportExists) {
		t.Fatalf("want ErrTransportExists, got %v", err)
	}
}

func TestUpdateTransportKeepsPasswordWhenEmpty(t *testing.T) {
	repo, _, ctx := setup(t)
	tr := newTransport()
	if err := repo.CreateTransport(ctx, tr, AuditContext{}); err != nil {
		t.Fatal(err)
	}
	upd := *tr
	upd.Host = "smtp2.example.test"
	if err := repo.UpdateTransport(ctx, upd, "", AuditContext{}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.FindTransport(ctx, tr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != "smtp2.example.test" || got.PasswordEncrypted != testCipher || !got.HasPassword() {
		t.Fatalf("unexpected: %+v", got)
	}
	if err := repo.UpdateTransport(ctx, upd, "enc:new", AuditContext{}); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.FindTransport(ctx, tr.ID)
	if got.PasswordEncrypted != "enc:new" {
		t.Fatalf("password not replaced: %q", got.PasswordEncrypted)
	}
}

func TestUpsertSenderCreatesThenUpdates(t *testing.T) {
	repo, _, ctx := setup(t)
	tr := newTransport()
	if err := repo.CreateTransport(ctx, tr, AuditContext{}); err != nil {
		t.Fatal(err)
	}
	s := &Sender{Category: CategoryBilling, FromEmail: "billing@example.test", FromName: "Billing",
		ReplyToEmail: "reply@example.test", TransportID: tr.ID, IsActive: true}
	if err := repo.UpsertSender(ctx, s, AuditContext{}); err != nil {
		t.Fatal(err)
	}
	firstID := s.ID
	if firstID == "" {
		t.Fatal("id not set")
	}
	s2 := &Sender{Category: CategoryBilling, FromEmail: "tagihan@example.test", TransportID: tr.ID, IsActive: true}
	if err := repo.UpsertSender(ctx, s2, AuditContext{}); err != nil {
		t.Fatal(err)
	}
	if s2.ID != firstID {
		t.Fatalf("upsert created new row: %s vs %s", s2.ID, firstID)
	}
	list, err := repo.ListSenders(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	if list[0].FromEmail != "tagihan@example.test" || list[0].ReplyToEmail != "" {
		t.Fatalf("unexpected: %+v", list[0])
	}
}

func TestFindActiveSenderWithTransportIgnoresInactive(t *testing.T) {
	repo, _, ctx := setup(t)
	tr := newTransport()
	if err := repo.CreateTransport(ctx, tr, AuditContext{}); err != nil {
		t.Fatal(err)
	}
	s := &Sender{Category: CategoryAccount, FromEmail: "a@example.test", TransportID: tr.ID, IsActive: true}
	if err := repo.UpsertSender(ctx, s, AuditContext{}); err != nil {
		t.Fatal(err)
	}
	gs, gt, err := repo.FindActiveSenderWithTransport(ctx, CategoryAccount)
	if err != nil || gs.ID != s.ID || gt.ID != tr.ID {
		t.Fatalf("active: %v %+v %+v", err, gs, gt)
	}
	if _, _, err := repo.FindActiveSenderWithTransport(ctx, CategoryInfo); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing category: %v", err)
	}
	s.IsActive = false
	if err := repo.UpsertSender(ctx, s, AuditContext{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := repo.FindActiveSenderWithTransport(ctx, CategoryAccount); !errors.Is(err, ErrNotFound) {
		t.Fatalf("inactive sender: %v", err)
	}
	s.IsActive = true
	if err := repo.UpsertSender(ctx, s, AuditContext{}); err != nil {
		t.Fatal(err)
	}
	upd := *tr
	upd.IsActive = false
	if err := repo.UpdateTransport(ctx, upd, "", AuditContext{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := repo.FindActiveSenderWithTransport(ctx, CategoryAccount); !errors.Is(err, ErrNotFound) {
		t.Fatalf("inactive transport: %v", err)
	}
}

func TestRecordTransportTest(t *testing.T) {
	repo, _, ctx := setup(t)
	tr := newTransport()
	if err := repo.CreateTransport(ctx, tr, AuditContext{}); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Second)
	if err := repo.RecordTransportTest(ctx, tr.ID, "failed", "boom", at); err != nil {
		t.Fatal(err)
	}
	got, _ := repo.FindTransport(ctx, tr.ID)
	if got.LastTestStatus != "failed" || got.LastTestError != "boom" || got.LastTestAt == nil {
		t.Fatalf("unexpected: %+v", got)
	}
}

func TestAuditLogWithoutPassword(t *testing.T) {
	repo, db, ctx := setup(t)
	a := AuditContext{IPAddress: "127.0.0.1", UserAgent: "test"}
	tr := newTransport()
	tr.PasswordEncrypted = testCipher
	if err := repo.CreateTransport(ctx, tr, a); err != nil {
		t.Fatal(err)
	}
	upd := *tr
	upd.Host = "smtp2.example.test"
	if err := repo.UpdateTransport(ctx, upd, "enc:rotated-secret", a); err != nil {
		t.Fatal(err)
	}
	s := &Sender{Category: CategorySupport, FromEmail: "s@example.test", TransportID: tr.ID, IsActive: true}
	if err := repo.UpsertSender(ctx, s, a); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(ctx, `SELECT event, metadata::text FROM audit_logs WHERE module='platform_mail' ORDER BY created_at`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var events []string
	for rows.Next() {
		var ev, md string
		if err := rows.Scan(&ev, &md); err != nil {
			t.Fatal(err)
		}
		events = append(events, ev)
		for _, bad := range []string{testCipher, "rotated-secret", "password_encrypted", "\"password\""} {
			if strings.Contains(md, bad) {
				t.Fatalf("metadata %s leaks %q: %s", ev, bad, md)
			}
		}
	}
	want := []string{"transport_created", "transport_updated", "sender_saved"}
	if strings.Join(events, ",") != strings.Join(want, ",") {
		t.Fatalf("events = %v", events)
	}
}

func TestCountTemplatesByCategory(t *testing.T) {
	repo, db, ctx := setup(t)
	before, err := repo.CountTemplatesByCategory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	code := testutil.UniqueCode("mailsender.count")
	// is_system=true agar CleanupNotificationTables paket lain tidak menghapusnya.
	ins := func(suffix, channel, category, status string, active bool, version int, deleted bool) {
		del := "NULL"
		if deleted {
			del = "now()"
		}
		if _, err := db.Exec(ctx, `INSERT INTO notification_templates (code, name, channel, body_template, category, status, is_active, version, is_system, deleted_at)
			VALUES ($1, 'x', $2, 'b', $3, $4, $5, $6, true, `+del+`)`, code+suffix, channel, category, status, active, version); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `DELETE FROM notification_templates WHERE code LIKE $1`, code+"%")
	})
	ins(".a", "email", "info", "active", true, 1, false)
	ins(".a", "email", "info", "active", true, 2, false) // versi lain, kode sama: dihitung sekali
	ins(".b", "email", "info", "active", true, 1, false)
	ins(".c", "email", "info", "active", true, 1, true)     // soft-deleted
	ins(".d", "whatsapp", "info", "active", true, 1, false) // bukan email
	ins(".e", "email", "info", "draft", true, 1, false)     // belum aktif
	ins(".f", "email", "info", "active", false, 1, false)   // dinonaktifkan
	after, err := repo.CountTemplatesByCategory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after[CategoryInfo]-before[CategoryInfo] != 2 {
		t.Fatalf("info delta = %d", after[CategoryInfo]-before[CategoryInfo])
	}
}

func TestUpdateAndRecordUnknownIDReturnNotFound(t *testing.T) {
	repo, _, ctx := setup(t)
	const id = "00000000-0000-0000-0000-000000000001"
	if err := repo.UpdateTransport(ctx, Transport{ID: id, Name: "x", Host: "smtp.example.test", Port: 587, Security: "none"}, "", AuditContext{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateTransport: %v", err)
	}
	if err := repo.RecordTransportTest(ctx, id, "ok", "", time.Now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RecordTransportTest: %v", err)
	}
	if _, err := repo.FindTransport(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("FindTransport: %v", err)
	}
}

func TestUpdateTransportResetsLastTestOnlyWhenConnectionChanges(t *testing.T) {
	repo, _, ctx := setup(t)
	tr := newTransport()
	if err := repo.CreateTransport(ctx, tr, AuditContext{}); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordTransportTest(ctx, tr.ID, "ok", "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	// Hanya nama berubah: hasil uji dipertahankan.
	upd := *tr
	upd.Name = "Nama Baru"
	if err := repo.UpdateTransport(ctx, upd, "", AuditContext{}); err != nil {
		t.Fatal(err)
	}
	got, _ := repo.FindTransport(ctx, tr.ID)
	if got.LastTestStatus != "ok" || got.LastTestAt == nil {
		t.Fatalf("last test should be kept: %+v", got)
	}
	// Host berubah: hasil uji direset.
	upd.Host = "smtp2.example.test"
	if err := repo.UpdateTransport(ctx, upd, "", AuditContext{}); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.FindTransport(ctx, tr.ID)
	if got.LastTestStatus != "" || got.LastTestError != "" || got.LastTestAt != nil {
		t.Fatalf("last test should be reset: %+v", got)
	}
}
