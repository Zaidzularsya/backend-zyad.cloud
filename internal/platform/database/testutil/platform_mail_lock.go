//go:build integration

package testutil

import (
	"context"
	"testing"
	"time"

	"zyad.cloud/internal/platform/database"
)

// platformMailLockKey adalah kunci advisory lock bersama untuk semua tes yang
// menyentuh tabel platform_mail_* / audit_logs module platform_mail. Paket tes
// berjalan paralel di database yang sama, jadi tes tersebut harus diserialkan.
const platformMailLockKey int64 = 7204010

// Catatan: semua paket integration berbagi satu database zyad_test, sehingga
// `go test -tags=integration ./...` tanpa -p 1 bisa saling mengganggu. Gate yang
// deterministik: `go test -tags=integration -p 1 ./...`.
//
// LockPlatformMail mengambil advisory lock pada satu koneksi khusus sampai tes
// selesai. Panggil tepat setelah OpenTestDatabase, sebelum membersihkan/menulis data.
func LockPlatformMail(t *testing.T, db *database.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	conn, err := db.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire lock connection: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, platformMailLockKey); err != nil {
		conn.Release()
		t.Fatalf("pg_advisory_lock: %v", err)
	}
	t.Cleanup(func() {
		c, cn := context.WithTimeout(context.Background(), 10*time.Second)
		defer cn()
		_, _ = conn.Exec(c, `SELECT pg_advisory_unlock($1)`, platformMailLockKey)
		conn.Release()
	})
}
