package idcloudhost

import (
	"context"
	"fmt"
	"time"
)

const DefaultBaseURL = "https://api.srs.idch.co.id/v1"

// Client defines the subset of IDCloudHost Reseller SRS REST API v1 used by Zyad Cloud.
type Client interface {
	ListPublicTLDs(ctx context.Context) ([]PublicTLD, error)
	ListDocTypes(ctx context.Context) ([]DocType, error)
	RequestDocumentUploadURL(ctx context.Context, req DocumentUploadURLRequest) (DocumentUploadURLResponse, error)
	UploadDocumentToPresignedURL(ctx context.Context, uploadURL string, headers map[string]string, contentType string, data []byte) error
	ConfirmDocumentUpload(ctx context.Context, req ConfirmDocumentRequest) (DocumentRecord, error)
	ListDocuments(ctx context.Context, domainName string) ([]DocumentRecord, error)
	CheckAvailability(ctx context.Context, names []string) ([]AvailabilityResult, error)
	GetPricingQuote(ctx context.Context, domain string, years int, action string) (PricingQuote, error)
	CreateContact(ctx context.Context, req CreateContactRequest) (ContactResponse, error)
	RegisterDomain(ctx context.Context, idempotencyKey string, req RegisterDomainRequest) (RegisterDomainResponse, error)
	GetDomain(ctx context.Context, name string) (DomainDetail, error)
	UpdateDomain(ctx context.Context, name string, req UpdateDomainRequest) error
	RenewDomain(ctx context.Context, idempotencyKey string, name string, req RenewDomainRequest) (RenewDomainResponse, error)
	GenerateAuthInfo(ctx context.Context, name string) (AuthInfoResponse, error)
	GetBalance(ctx context.Context) (AccountBalance, error)
}

type Config struct {
	BaseURL        string
	APIKey         string
	WebhookSecret  string
	TimeoutSeconds int
}

type APIError struct {
	StatusCode int
	Code       string
	Message    string
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("idcloudhost api error (%d %s): %s", e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("idcloudhost api error (%d): %s", e.StatusCode, e.Message)
}

func (e *APIError) IsInsufficientBalance() bool {
	return e != nil && (e.Code == "insufficient_balance" || e.StatusCode == 402)
}

type AvailabilityPricing struct {
	Retail     int64   `json:"retail"`
	Effective  int64   `json:"effective"`
	Tax        int64   `json:"tax"`
	GrandTotal int64   `json:"grand_total"`
	TaxPct     float64 `json:"tax_pct"`
	TaxLabel   string  `json:"tax_label"`
	Source     string  `json:"source"`
	Currency   string  `json:"currency"`
}

type AvailabilityResult struct {
	Name          string               `json:"name"`
	Available     bool                 `json:"available"`
	IsPremium     bool                 `json:"is_premium"`
	IsLengthBased bool                 `json:"is_length_based"`
	Registry      string               `json:"registry"`
	Description   string               `json:"description"`
	Reason        string               `json:"reason"`
	Pricing       *AvailabilityPricing `json:"pricing,omitempty"`
}

type PricingQuote struct {
	Domain        string  `json:"domain"`
	TLD           string  `json:"tld"`
	SLDLength     int     `json:"sld_length"`
	Action        string  `json:"action"`
	Years         int     `json:"years"`
	Tier          string  `json:"tier"`
	Source        string  `json:"source"`
	IsPremium     bool    `json:"is_premium"`
	UnitPriceIDR  int64   `json:"unit_price_idr"`
	TotalPriceIDR int64   `json:"total_price_idr"`
	SubtotalIDR   int64   `json:"subtotal_idr"`
	TaxIDR        int64   `json:"tax_idr"`
	TaxPct        float64 `json:"tax_pct"`
	TaxLabel      string  `json:"tax_label"`
	TaxInclusive  bool    `json:"tax_inclusive"`
	GrandTotalIDR int64   `json:"grand_total_idr"`
	Currency      string  `json:"currency"`
	Active        bool    `json:"active"`
}

type ContactAddress struct {
	Street      string `json:"street"`
	City        string `json:"city"`
	State       string `json:"state,omitempty"`
	PostalCode  string `json:"postal_code"`
	CountryCode string `json:"country_code"`
}

type CreateContactRequest struct {
	HandleID     string         `json:"handle_id"`
	Type         string         `json:"type"`
	Name         string         `json:"name"`
	Organization string         `json:"organization,omitempty"`
	Email        string         `json:"email"`
	Phone        string         `json:"phone"`
	Address      ContactAddress `json:"address"`
}

type ContactResponse struct {
	HandleID         string `json:"handle_id"`
	Type             string `json:"type"`
	Name             string `json:"name"`
	RegistryHandleID string `json:"registry_handle_id"`
	RegistryName     string `json:"registry_name"`
	RegistryStatus   string `json:"registry_status"`
}

type RegisterDomainRequest struct {
	Name               string   `json:"name"`
	PeriodYears        int      `json:"period_years"`
	Nameservers        []string `json:"nameservers"`
	RegistrantHandleID string   `json:"registrant_handle_id"`
	AdminHandleID      string   `json:"admin_handle_id,omitempty"`
	TechHandleID       string   `json:"tech_handle_id,omitempty"`
	BillingHandleID    string   `json:"billing_handle_id,omitempty"`
	AutoRenew          bool     `json:"auto_renew"`
	PremiumPriceIDRAck int64    `json:"premium_price_idr_ack,omitempty"`
}

type RegisterDomainResponse struct {
	OrderID      string    `json:"order_id"`
	Domain       string    `json:"domain"`
	Status       string    `json:"status"`
	ExpiresAt    time.Time `json:"expires_at"`
	Charged      int64     `json:"charged"`
	BalanceAfter int64     `json:"balance_after"`
}

type DomainDetail struct {
	Name               string     `json:"name"`
	Registry           string     `json:"registry"`
	RegistryDomainID   string     `json:"registry_domain_id"`
	RegistrarCode      string     `json:"registrar_code"`
	StatusCodes        []string   `json:"status_codes"`
	RegistrantHandleID string     `json:"registrant_handle_id"`
	Nameservers        []string   `json:"nameservers"`
	DNSSECSigned       bool       `json:"dnssec_signed"`
	AutoRenew          bool       `json:"auto_renew"`
	RegisteredAt       *time.Time `json:"registered_at"`
	ExpiresAt          *time.Time `json:"expires_at"`
	TransferLockUntil  *time.Time `json:"transfer_lock_until"`
	AuthInfoExpiresAt  *time.Time `json:"auth_info_expires_at"`
}

type UpdateDomainRequest struct {
	Nameservers        []string `json:"nameservers,omitempty"`
	RegistrantHandleID string   `json:"registrant_handle_id,omitempty"`
	AutoRenew          *bool    `json:"auto_renew,omitempty"`
}

type RenewDomainRequest struct {
	PeriodYears        int   `json:"period_years"`
	PremiumPriceIDRAck int64 `json:"premium_price_idr_ack,omitempty"`
}

type RenewDomainResponse struct {
	OrderID      string    `json:"order_id"`
	Domain       string    `json:"domain"`
	NewExpiresAt time.Time `json:"new_expires_at"`
	Charged      int64     `json:"charged"`
	BalanceAfter int64     `json:"balance_after"`
}

type AuthInfoResponse struct {
	Domain    string     `json:"domain"`
	AuthInfo  string     `json:"auth_info"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type AccountBalance struct {
	Balance   int64 `json:"balance"`
	Available int64 `json:"available"`
	Held      int64 `json:"held"`
}

type PublicTLD struct {
	TLD            string `json:"tld"`
	Registry       string `json:"registry"`
	Category       string `json:"category"`
	RegisterPrice  int64  `json:"register_price"`
	RenewPrice     int64  `json:"renew_price"`
	TransferPrice  int64  `json:"transfer_price"`
	RestorePrice   int64  `json:"restore_price"`
	Currency       string `json:"currency"`
	MinPeriodYears int    `json:"min_period_years"`
	MaxPeriodYears int    `json:"max_period_years"`
	IsPremium      bool   `json:"is_premium"`
}

type DocType struct {
	Code        string   `json:"code"`
	Label       string   `json:"label"`
	Category    string   `json:"category"`
	AppliesTo   string   `json:"applies_to"`
	RequiredFor []string `json:"required_for"`
	MaxSizeMB   int      `json:"max_size_mb"`
}

type DocumentUploadURLRequest struct {
	DocType     string `json:"doc_type"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
}

type DocumentUploadURLResponse struct {
	Key       string            `json:"key"`
	UploadURL string            `json:"upload_url"`
	Headers   map[string]string `json:"headers"`
	ExpiresAt *time.Time        `json:"expires_at,omitempty"`
}

type ConfirmDocumentRequest struct {
	Key                string `json:"key"`
	DocType            string `json:"doc_type"`
	Filename           string `json:"filename"`
	SizeBytes          int64  `json:"size_bytes"`
	ContentType        string `json:"content_type"`
	DomainName         string `json:"domain_name,omitempty"`
	OrderID            string `json:"order_id,omitempty"`
	RegistrantHandleID string `json:"registrant_handle_id,omitempty"`
}

type DocumentRecord struct {
	ID           string     `json:"id"`
	DocType      string     `json:"doc_type"`
	Filename     string     `json:"filename"`
	SizeBytes    int64      `json:"size_bytes"`
	ContentType  string     `json:"content_type"`
	DomainName   string     `json:"domain_name"`
	Status       string     `json:"status"`
	RejectReason string     `json:"reject_reason"`
	AVScanStatus string     `json:"av_scan_status"`
	CreatedAt    *time.Time `json:"created_at,omitempty"`
	UpdatedAt    *time.Time `json:"updated_at,omitempty"`
}
