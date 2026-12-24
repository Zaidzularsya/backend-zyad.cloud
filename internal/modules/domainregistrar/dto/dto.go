package dto

import "time"

type CheckDomainsRequest struct {
	Query string   `json:"query"`
	Names []string `json:"names"`
	TLDs  []string `json:"tlds"`
}

type DocTypeItem struct {
	Code        string   `json:"code"`
	Label       string   `json:"label"`
	Category    string   `json:"category"`
	RequiredFor []string `json:"required_for"`
	MaxSizeMB   int      `json:"max_size_mb"`
}

type DomainCheckItem struct {
	Domain           string        `json:"domain"`
	TLD              string        `json:"tld"`
	Available        bool          `json:"available"`
	Purchasable      bool          `json:"purchasable"`
	IsPremium        bool          `json:"is_premium"`
	RequiresDocs     bool          `json:"requires_documents"`
	RequiredDocTypes []DocTypeItem `json:"required_doc_types,omitempty"`
	Reason           string        `json:"reason,omitempty"`
	Description      string        `json:"description,omitempty"`
	SellPriceIDR     int64         `json:"sell_price_idr,omitempty"`
	Currency         string        `json:"currency"`
	MinYears         int           `json:"min_years"`
	MaxYears         int           `json:"max_years"`
	CostSubtotalIDR  int64         `json:"-"`
	CostTaxIDR       int64         `json:"-"`
}

type TLDItem struct {
	TLD                   string        `json:"tld"`
	Enabled               bool          `json:"enabled"`
	RequiresDocuments     bool          `json:"requires_documents"`
	RequiredDocTypes      []DocTypeItem `json:"required_doc_types,omitempty"`
	MinSLDLength          int           `json:"min_sld_length"`
	MinYears              int           `json:"min_years"`
	MaxYears              int           `json:"max_years"`
	MarkupType            string        `json:"markup_type,omitempty"`
	MarkupValue           int64         `json:"markup_value,omitempty"`
	RoundingUnit          int64         `json:"rounding_unit,omitempty"`
	CachedRegisterCostIDR *int64        `json:"cached_register_cost_idr,omitempty"`
	CachedRenewCostIDR    *int64        `json:"cached_renew_cost_idr,omitempty"`
	EstimatedSellPriceIDR *int64        `json:"estimated_sell_price_idr,omitempty"`
	CostSyncedAt          *time.Time    `json:"cost_synced_at,omitempty"`
	DisplayOrder          int           `json:"display_order"`
}

type UpsertRegistrantProfileRequest struct {
	ContactType      string `json:"contact_type" binding:"required,oneof=individual organization"`
	Name             string `json:"name" binding:"required,min=2,max=120"`
	OrganizationName string `json:"organization_name" binding:"max=160"`
	Email            string `json:"email" binding:"required,email,max=160"`
	Phone            string `json:"phone" binding:"required,min=6,max=32"`
	Street           string `json:"street" binding:"required,min=3,max=240"`
	City             string `json:"city" binding:"required,min=2,max=120"`
	State            string `json:"state" binding:"max=120"`
	PostalCode       string `json:"postal_code" binding:"required,min=3,max=20"`
	CountryCode      string `json:"country_code" binding:"omitempty,len=2"`
	IsDefault        *bool  `json:"is_default"`
}

type RegistrantProfileResponse struct {
	ID               string    `json:"id"`
	ContactType      string    `json:"contact_type"`
	Name             string    `json:"name"`
	OrganizationName string    `json:"organization_name"`
	Email            string    `json:"email"`
	Phone            string    `json:"phone"`
	Street           string    `json:"street"`
	City             string    `json:"city"`
	State            string    `json:"state"`
	PostalCode       string    `json:"postal_code"`
	CountryCode      string    `json:"country_code"`
	IsDefault        bool      `json:"is_default"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type CreateRegisterOrderRequest struct {
	DomainName               string                          `json:"domain_name" binding:"required"`
	PeriodYears              int                             `json:"period_years" binding:"required,min=1,max=5"`
	DNSMode                  string                          `json:"dns_mode" binding:"omitempty,oneof=zyad_cloudflare custom_ns"`
	CustomNameservers        []string                        `json:"custom_nameservers"`
	RegistrantProfileID      string                          `json:"registrant_profile_id"`
	RegistrantProfile        *UpsertRegistrantProfileRequest `json:"registrant_profile"`
	AcceptedNonRefundable    bool                            `json:"accepted_non_refundable"`
	AutoConnectToLandingPage *bool                           `json:"auto_connect_to_landing_page"`
}

type CreateRenewOrderRequest struct {
	PeriodYears           int  `json:"period_years" binding:"required,min=1,max=5"`
	AcceptedNonRefundable bool `json:"accepted_non_refundable"`
}

type UpdateNameserversRequest struct {
	DNSMode     string   `json:"dns_mode" binding:"required,oneof=zyad_cloudflare custom_ns"`
	Nameservers []string `json:"nameservers"`
}

type DomainOrderResponse struct {
	ID                  string     `json:"id"`
	OrganizationID      string     `json:"organization_id"`
	OrganizationName    string     `json:"organization_name,omitempty"`
	RegistrationID      *string    `json:"registration_id,omitempty"`
	Action              string     `json:"action"`
	DomainName          string     `json:"domain_name"`
	TLD                 string     `json:"tld"`
	PeriodYears         int        `json:"period_years"`
	DNSMode             string     `json:"dns_mode"`
	CostGrandTotalIDR   int64      `json:"cost_grand_total_idr,omitempty"`
	MarkupIDR           int64      `json:"markup_idr,omitempty"`
	SellPriceIDR        int64      `json:"sell_price_idr"`
	ReceivableInvoiceID *string    `json:"receivable_invoice_id,omitempty"`
	PaymentURL          string     `json:"payment_url,omitempty"`
	PaidAt              *time.Time `json:"paid_at,omitempty"`
	Status              string     `json:"status"`
	ProviderOrderID     string     `json:"provider_order_id,omitempty"`
	Attempts            int        `json:"attempts"`
	LastError           string     `json:"last_error,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

type DomainRegistrationResponse struct {
	ID                   string     `json:"id"`
	OrganizationID       string     `json:"organization_id"`
	OrganizationDomainID *string    `json:"organization_domain_id,omitempty"`
	DomainName           string     `json:"domain_name"`
	TLD                  string     `json:"tld"`
	Status               string     `json:"status"`
	DNSMode              string     `json:"dns_mode"`
	Nameservers          []string   `json:"nameservers"`
	AutoRenew            bool       `json:"auto_renew"`
	RegisteredAt         *time.Time `json:"registered_at,omitempty"`
	ExpiresAt            *time.Time `json:"expires_at,omitempty"`
	LastSyncedAt         *time.Time `json:"last_synced_at,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

type AuthCodeResponse struct {
	Domain    string     `json:"domain"`
	AuthCode  string     `json:"auth_code"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type KYCDocumentResponse struct {
	ID                 string     `json:"id"`
	RegistrationID     string     `json:"registration_id"`
	DomainName         string     `json:"domain_name"`
	DocType            string     `json:"doc_type"`
	DocLabel           string     `json:"doc_label"`
	Filename           string     `json:"filename"`
	ContentType        string     `json:"content_type"`
	SizeBytes          int64      `json:"size_bytes"`
	ProviderDocumentID string     `json:"provider_document_id,omitempty"`
	Status             string     `json:"status"`
	RejectReason       string     `json:"reject_reason,omitempty"`
	ReviewedAt         *time.Time `json:"reviewed_at,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

type RegistrationDocumentsResponse struct {
	RegistrationID   string                `json:"registration_id"`
	DomainName       string                `json:"domain_name"`
	TLD              string                `json:"tld"`
	Status           string                `json:"status"`
	RequiredDocTypes []DocTypeItem         `json:"required_doc_types"`
	Documents        []KYCDocumentResponse `json:"documents"`
}

type PlatformOverviewResponse struct {
	Driver                   string `json:"driver"`
	DNSDriver                string `json:"dns_driver"`
	BalanceIDR               int64  `json:"balance_idr"`
	AvailableBalanceIDR      int64  `json:"available_balance_idr"`
	HeldBalanceIDR           int64  `json:"held_balance_idr"`
	MinBalanceAlertIDR       int64  `json:"min_balance_alert_idr"`
	BalanceLow               bool   `json:"balance_low"`
	BalanceError             string `json:"balance_error,omitempty"`
	AwaitingBalanceCount     int64  `json:"awaiting_balance_count"`
	ProvisioningFailedCount  int64  `json:"provisioning_failed_count"`
	PendingPaymentCount      int64  `json:"pending_payment_count"`
	PendingDocsCount         int64  `json:"pending_docs_count"`
	ActiveRegistrationsCount int64  `json:"active_registrations_count"`
	ExpiringSoonCount        int64  `json:"expiring_soon_count"`
}

type UpdateTLDConfigRequest struct {
	Enabled       *bool   `json:"enabled"`
	MinSLDLength  *int    `json:"min_sld_length"`
	MinYears      *int    `json:"min_years"`
	MaxYears      *int    `json:"max_years"`
	MarkupType    *string `json:"markup_type"`
	MarkupValue   *int64  `json:"markup_value"`
	RoundingUnit  *int64  `json:"rounding_unit"`
	DisplayOrder  *int    `json:"display_order"`
}

type PlatformOrderListQuery struct {
	Status  string `form:"status"`
	Search  string `form:"search"`
	Page    int    `form:"page"`
	PerPage int    `form:"per_page"`
}

type TenantCancelOrderRequest struct {
	Reason string `json:"reason" binding:"max=300"`
}

type PlatformCancelOrderRequest struct {
	Reason          string `json:"reason" binding:"required,min=3,max=300"`
	RefundMethod    string `json:"refund_method" binding:"omitempty,oneof=settlement_balance manual_transfer"`
	RefundReference string `json:"refund_reference" binding:"max=120"`
}
