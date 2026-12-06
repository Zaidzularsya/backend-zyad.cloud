package service

import (
	"context"
	"encoding/csv"
	"errors"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/modules/receivable/repository"
)

func TestListEntriesValidatesFilter(t *testing.T) {
	_, svc := newLedger()
	day := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for name, f := range map[string]SettlementEntryFilter{
		"kind tidak dikenal": {Kind: "refund"},
		"rentang terbalik":   {From: day, To: day.Add(-time.Hour)},
		"rentang kosong":     {From: day, To: day},
		"kata kunci panjang": {Search: strings.Repeat("a", 101)},
	} {
		if _, _, err := svc.ListEntries(context.Background(), orgA, f); !errors.Is(err, ErrInvalidSettlementFilter) {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
}

func TestListEntriesForwardsTrimmedFilter(t *testing.T) {
	f, svc := newLedger()
	f.add(orgA, "payment", "1.00")
	f.add(orgA, "settlement", "1.00")
	from, to := time.Date(2026, 10, 31, 17, 0, 0, 0, time.UTC), time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC)
	rows, total, err := svc.ListEntries(context.Background(), orgA, SettlementEntryFilter{Kind: " payment ", Search: "  inv ", From: from, To: to, Limit: 20, Offset: 40})
	if err != nil {
		t.Fatal(err)
	}
	got := f.listFilters[len(f.listFilters)-1]
	want := repository.SettlementEntryFilter{Kind: "payment", Search: "inv", From: from, To: to, Limit: 20, Offset: 40}
	if got != want {
		t.Fatalf("filter = %+v, want %+v", got, want)
	}
	if total != 1 || len(rows) != 0 { // offset 40 melewati satu-satunya baris payment
		t.Fatalf("rows=%d total=%d", len(rows), total)
	}
}

func TestActivityMapsLastSettlement(t *testing.T) {
	f, svc := newLedger()
	a, err := svc.Activity(context.Background(), orgA)
	if err != nil || a.LastSettlement != nil || a.PaymentCount != 0 {
		t.Fatalf("kosong: %+v err=%v", a, err)
	}
	at := time.Date(2026, 11, 17, 3, 5, 0, 0, time.UTC)
	f.add(orgA, "payment", "804000.00")
	f.add(orgA, "payment", "1.00")
	f.entries = append(f.entries, repository.SettlementEntry{OrganizationID: orgA, Kind: "settlement", Amount: "692000.00", OccurredAt: at})
	f.add(orgB, "settlement", "5.00")
	a, err = svc.Activity(context.Background(), orgA)
	if err != nil || a.PaymentCount != 2 || a.SettlementCount != 1 || a.LastSettlement == nil ||
		a.LastSettlement.Amount != "692000.00" || !a.LastSettlement.OccurredAt.Equal(at) {
		t.Fatalf("activity = %+v err=%v", a, err)
	}
}

func TestExportEntriesCSV(t *testing.T) {
	f, svc := newLedger()
	at := time.Date(2026, 11, 17, 3, 5, 0, 0, time.UTC) // 10:05 WIB
	f.entries = append(f.entries,
		repository.SettlementEntry{OrganizationID: orgA, Kind: "payment", Amount: "112000.00", InvoiceID: "inv-1", ProviderReference: "REF-1", OccurredAt: at},
		repository.SettlementEntry{OrganizationID: orgA, Kind: "settlement", Amount: "692000.00", Note: "=HYPERLINK(\"x\")", OccurredAt: at,
			PayoutAccountID: "p1", PayoutBankName: "Bank Mandiri", PayoutAccountNumber: "1370019289834"},
		repository.SettlementEntry{OrganizationID: orgA, Kind: "adjustment", Amount: "-500.00", Note: "koreksi", OccurredAt: at},
		repository.SettlementEntry{OrganizationID: orgB, Kind: "payment", Amount: "9.00", OccurredAt: at},
	)
	var buf strings.Builder
	var began int64 = -1
	if err := svc.ExportEntriesCSV(context.Background(), orgA, SettlementEntryFilter{}, &buf, func(n int64) { began = n }); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(buf.String())).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if began != 3 || len(rows) != 4 || rows[0][0] != "Tanggal (WIB)" {
		t.Fatalf("began=%d rows=%v", began, rows)
	}
	if got := strings.Join(rows[1], "|"); got != "2026-11-17 10:05|Pembayaran|112000.00||REF-1|inv-1|" {
		t.Fatalf("payment row = %s", got)
	}
	if rows[2][1] != "Setoran" || rows[2][2] != "-692000.00" || rows[2][3] != `'=HYPERLINK("x")` || strings.Contains(rows[2][6], "1370019289834") || !strings.HasPrefix(rows[2][6], "Bank Mandiri ") {
		t.Fatalf("settlement row = %v", rows[2])
	}
	if rows[3][1] != "Penyesuaian" || rows[3][2] != "-500.00" {
		t.Fatalf("adjustment row = %v", rows[3])
	}
}

func TestExportEntriesCSVPagesAndRejectsBadFilter(t *testing.T) {
	f, svc := newLedger()
	for i := 0; i < settlementExportPage+5; i++ {
		f.add(orgA, "payment", "1.00")
	}
	var buf strings.Builder
	if err := svc.ExportEntriesCSV(context.Background(), orgA, SettlementEntryFilter{}, &buf, func(int64) {}); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(buf.String(), "\n"); lines != settlementExportPage+6 {
		t.Fatalf("lines = %d", lines)
	}
	called := false
	err := svc.ExportEntriesCSV(context.Background(), orgA, SettlementEntryFilter{Kind: "x"}, &buf, func(int64) { called = true })
	if !errors.Is(err, ErrInvalidSettlementFilter) || called {
		t.Fatalf("err=%v begin dipanggil=%v", err, called)
	}
}
