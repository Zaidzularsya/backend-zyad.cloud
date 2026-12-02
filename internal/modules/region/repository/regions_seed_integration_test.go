//go:build integration

package repository

import (
	"context"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/platform/database/testutil"
)

func TestRegionsSeedCounts(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := db.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatalf("query %q: %v", query, err)
		}
		return n
	}

	if n := count(`SELECT count(*) FROM regions WHERE level = 'province'`); n != 38 {
		t.Fatalf("provinces = %d, want 38", n)
	}
	if n := count(`SELECT count(*) FROM regions WHERE level = 'regency'`); n < 510 || n > 520 {
		t.Fatalf("regencies = %d, want 510..520", n)
	}
	if n := count(`SELECT count(*) FROM regions WHERE level = 'district'`); n < 7200 || n > 7350 {
		t.Fatalf("districts = %d, want 7200..7350", n)
	}

	if n := count(`SELECT count(*) FROM regions d LEFT JOIN regions p ON p.code = d.parent_code
		WHERE d.level = 'district' AND (p.code IS NULL OR p.level <> 'regency')`); n != 0 {
		t.Fatalf("%d districts without a regency parent", n)
	}
	if n := count(`SELECT count(*) FROM regions r LEFT JOIN regions p ON p.code = r.parent_code
		WHERE r.level = 'regency' AND (p.code IS NULL OR p.level <> 'province')`); n != 0 {
		t.Fatalf("%d regencies without a province parent", n)
	}
	if n := count(`SELECT count(*) FROM regions WHERE level = 'regency' AND regency_kind IS NULL`); n != 0 {
		t.Fatalf("%d regencies without regency_kind", n)
	}
	if n := count(`SELECT count(*) FROM regions WHERE NOT active`); n != 0 {
		t.Fatalf("%d seeded regions inactive, want 0", n)
	}

	// Real district named "Kota Baru" must keep its "kota" word after normalization.
	var normalized string
	if err := db.QueryRow(ctx, `SELECT name_normalized FROM regions WHERE code = '32.15.25' AND level = 'district'`).Scan(&normalized); err != nil {
		t.Fatalf("lookup Kota Baru (32.15.25): %v", err)
	}
	if !strings.HasPrefix(normalized, "kota ") {
		t.Fatalf("name_normalized = %q, want prefix %q", normalized, "kota ")
	}

	// Cikarang Utara is 32.16.09 in this dataset (32.16.04 is Tambelang).
	var name, parent string
	if err := db.QueryRow(ctx, `SELECT name, parent_code FROM regions WHERE code = '32.16.09'`).Scan(&name, &parent); err != nil {
		t.Fatalf("lookup 32.16.09: %v", err)
	}
	if name != "Cikarang Utara" || parent != "32.16" {
		t.Fatalf("32.16.09 = %q parent %q, want Cikarang Utara / 32.16", name, parent)
	}

	// Regency normalization drops the kabupaten/kota prefix; kind comes from the official name.
	var kind string
	if err := db.QueryRow(ctx, `SELECT regency_kind, name_normalized FROM regions WHERE code = '32.16'`).Scan(&kind, &normalized); err != nil {
		t.Fatalf("lookup 32.16: %v", err)
	}
	if kind != "kabupaten" || normalized != "bekasi" {
		t.Fatalf("32.16 = kind %q normalized %q, want kabupaten / bekasi", kind, normalized)
	}
}
