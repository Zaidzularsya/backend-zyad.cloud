package service

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"zyad.cloud/internal/core/businesstime"
	"zyad.cloud/internal/modules/receivable/repository"
)

// ErrInvalidSettlementFilter: jenis tidak dikenal, rentang tanggal terbalik, atau kata kunci terlalu panjang.
var ErrInvalidSettlementFilter = errors.New("invalid settlement entry filter")

const (
	settlementKindPayment     = "payment"
	settlementSearchMax       = 100
	settlementExportPage      = 200
	MaxSettlementExportRows   = 10000
	settlementExportTimestamp = "2006-01-02 15:04"
)

// SettlementEntryFilter: filter daftar/ekspor entri. From inklusif, To eksklusif (instan UTC);
// zero = tanpa batas. Kind kosong = semua jenis.
type SettlementEntryFilter struct {
	Kind, Search  string
	From, To      time.Time
	Limit, Offset int
}

// LastSettlement: setoran terakhir yang diterima org.
type LastSettlement struct {
	Amount     string
	OccurredAt time.Time
}

// SettlementActivity: LastSettlement nil bila org belum pernah menerima setoran.
type SettlementActivity struct {
	PaymentCount, SettlementCount int64
	LastSettlement                *LastSettlement
}

func (f SettlementEntryFilter) repositoryFilter() (repository.SettlementEntryFilter, error) {
	kind, search := strings.TrimSpace(f.Kind), strings.TrimSpace(f.Search)
	switch kind {
	case "", settlementKindPayment, settlementKindSettlement, settlementKindAdjustment:
	default:
		return repository.SettlementEntryFilter{}, ErrInvalidSettlementFilter
	}
	if utf8.RuneCountInString(search) > settlementSearchMax {
		return repository.SettlementEntryFilter{}, ErrInvalidSettlementFilter
	}
	if !f.From.IsZero() && !f.To.IsZero() && !f.From.Before(f.To) {
		return repository.SettlementEntryFilter{}, ErrInvalidSettlementFilter
	}
	return repository.SettlementEntryFilter{Kind: kind, Search: search, From: f.From, To: f.To, Limit: f.Limit, Offset: f.Offset}, nil
}

var settlementCSVHeader = []string{"Tanggal (WIB)", "Jenis", "Jumlah", "Catatan", "Referensi", "ID Invoice", "Rekening tujuan"}

var settlementKindLabels = map[string]string{
	settlementKindPayment:    "Pembayaran",
	settlementKindSettlement: "Setoran",
	settlementKindAdjustment: "Penyesuaian",
}

// settlementCSVRecord: Jumlah bertanda dari sudut pandang saldo org (setoran mengurangi saldo).
func settlementCSVRecord(e repository.SettlementEntry) []string {
	amount := e.Amount
	if e.Kind == settlementKindSettlement && !strings.HasPrefix(amount, "-") {
		amount = "-" + amount
	}
	label := settlementKindLabels[e.Kind]
	if label == "" {
		label = e.Kind
	}
	account := ""
	if e.PayoutAccountID != "" {
		account = strings.TrimSpace(e.PayoutBankName + " " + MaskAccountNumber(e.PayoutAccountNumber))
	}
	return []string{
		e.OccurredAt.In(businesstime.Location()).Format(settlementExportTimestamp),
		label, amount, csvText(e.Note), csvText(e.ProviderReference), e.InvoiceID, csvText(account),
	}
}

// csvText mencegah formula injection saat CSV dibuka di spreadsheet: sel teks yang diawali
// =, +, -, @, tab, atau CR diberi prefiks apostrof.
func csvText(v string) string {
	if v == "" {
		return v
	}
	if v[0] == '\t' || v[0] == '\r' {
		return "'" + v
	}
	if t := strings.TrimLeftFunc(v, unicode.IsSpace); t != "" && strings.ContainsRune("=+-@", rune(t[0])) {
		return "'" + v
	}
	return v
}

func (s *settlementService) ExportEntriesCSV(ctx context.Context, orgID string, f SettlementEntryFilter, w io.Writer, begin func(total int64)) error {
	rf, err := f.repositoryFilter()
	if err != nil {
		return err
	}
	rf.Limit, rf.Offset = settlementExportPage, 0
	rows, total, err := s.repo.ListEntries(ctx, orgID, rf)
	if err != nil {
		return err
	}
	begin(min(total, MaxSettlementExportRows))
	cw := csv.NewWriter(w)
	if err := cw.Write(settlementCSVHeader); err != nil {
		return err
	}
	written := 0
	for {
		for _, r := range rows {
			if written >= MaxSettlementExportRows {
				break
			}
			if err := cw.Write(settlementCSVRecord(r)); err != nil {
				return err
			}
			written++
		}
		cw.Flush()
		if err := cw.Error(); err != nil {
			return err
		}
		if len(rows) < settlementExportPage || written >= MaxSettlementExportRows {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rf.Offset += settlementExportPage
		if rows, _, err = s.repo.ListEntries(ctx, orgID, rf); err != nil {
			return err
		}
	}
}
