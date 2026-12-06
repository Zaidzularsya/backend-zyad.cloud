package dto

import (
	"time"

	"zyad.cloud/internal/modules/receivable/repository"
	"zyad.cloud/internal/modules/receivable/service"
)

type SettlementBalanceResponse struct {
	PaidIn   string `json:"paid_in"`
	Settled  string `json:"settled"`
	Adjusted string `json:"adjusted"`
	// Balance = paid_in - settled + adjusted (sisa yang masih menjadi hak organisasi).
	Balance string `json:"balance"`
}

type SettlementOrgBalanceResponse struct {
	OrganizationID   string `json:"organization_id"`
	OrganizationName string `json:"organization_name"`
	SettlementBalanceResponse
	// PayoutAccount: rekening verified (nil bila belum ada); HasPendingPayoutAccount: ada pengajuan menunggu.
	PayoutAccount           *PayoutAccountResponse `json:"payout_account"`
	HasPendingPayoutAccount bool                   `json:"has_pending_payout_account"`
}

type SettlementEntryResponse struct {
	ID                string    `json:"id"`
	OrganizationID    string    `json:"organization_id"`
	Kind              string    `json:"kind"`
	Amount            string    `json:"amount"`
	InvoiceID         string    `json:"invoice_id,omitempty"`
	ProviderReference string    `json:"provider_reference,omitempty"`
	Note              string    `json:"note"`
	OccurredAt        time.Time `json:"occurred_at"`
	CreatedAt         time.Time `json:"created_at"`
	// PayoutAccount: rekening tujuan (nomor dimask) untuk settlement yang dicatat dengan rekening; selain itu null.
	PayoutAccount *SettlementPayoutRef `json:"payout_account"`
}

// SettlementEntryRequest: occurred_at opsional (RFC 3339); kosong = sekarang.
type SettlementEntryRequest struct {
	Kind       string     `json:"kind"`
	Amount     string     `json:"amount"`
	Note       string     `json:"note"`
	OccurredAt *time.Time `json:"occurred_at"`
}

type SettlementListQuery struct {
	Search  string `form:"search"`
	Page    int    `form:"page"`
	PerPage int    `form:"per_page"`
	// Kind: payment|settlement|adjustment (kosong = semua). From/To: tanggal bisnis WIB
	// YYYY-MM-DD, keduanya inklusif.
	Kind string `form:"kind"`
	From string `form:"from"`
	To   string `form:"to"`
}

// SettlementOwnBalanceResponse: saldo owner + ringkasan aktivitas (aditif terhadap SettlementBalanceResponse).
type SettlementOwnBalanceResponse struct {
	SettlementBalanceResponse
	PaymentCount    int64                        `json:"payment_count"`
	SettlementCount int64                        `json:"settlement_count"`
	LastSettlement  *SettlementLastSettlementDTO `json:"last_settlement"`
}

type SettlementLastSettlementDTO struct {
	Amount     string    `json:"amount"`
	OccurredAt time.Time `json:"occurred_at"`
}

func SettlementOwnBalanceFromService(b service.SettlementBalance, a service.SettlementActivity) SettlementOwnBalanceResponse {
	out := SettlementOwnBalanceResponse{
		SettlementBalanceResponse: SettlementBalanceFromService(b),
		PaymentCount:              a.PaymentCount,
		SettlementCount:           a.SettlementCount,
	}
	if a.LastSettlement != nil {
		out.LastSettlement = &SettlementLastSettlementDTO{Amount: a.LastSettlement.Amount, OccurredAt: a.LastSettlement.OccurredAt}
	}
	return out
}

func SettlementBalanceFromService(b service.SettlementBalance) SettlementBalanceResponse {
	return SettlementBalanceResponse{PaidIn: b.PaidIn, Settled: b.Settled, Adjusted: b.Adjusted, Balance: b.Remaining}
}

func SettlementOrgBalanceFromService(b service.OrgBalance) SettlementOrgBalanceResponse {
	return SettlementOrgBalanceResponse{OrganizationID: b.OrganizationID, OrganizationName: b.OrganizationName, SettlementBalanceResponse: SettlementBalanceFromService(b.SettlementBalance)}
}

func SettlementEntryFromRepo(e repository.SettlementEntry) SettlementEntryResponse {
	var ref *SettlementPayoutRef
	if e.PayoutAccountID != "" {
		ref = &SettlementPayoutRef{BankName: e.PayoutBankName, AccountNumberMasked: service.MaskAccountNumber(e.PayoutAccountNumber)}
	}
	return SettlementEntryResponse{PayoutAccount: ref, ID: e.ID, OrganizationID: e.OrganizationID, Kind: e.Kind, Amount: e.Amount, InvoiceID: e.InvoiceID,
		ProviderReference: e.ProviderReference, Note: e.Note, OccurredAt: e.OccurredAt, CreatedAt: e.CreatedAt}
}

// WithPayoutSummary mengisi rekening verified dan flag pending pada baris saldo.
func (r SettlementOrgBalanceResponse) WithPayoutSummary(s repository.PayoutSummary) SettlementOrgBalanceResponse {
	r.PayoutAccount = payoutAccountPtr(s.Verified)
	r.HasPendingPayoutAccount = s.HasPending
	return r
}
