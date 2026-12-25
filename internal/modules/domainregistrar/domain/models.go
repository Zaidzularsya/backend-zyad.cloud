package domain

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
)

const (
	ProviderIDCloudHost = "idcloudhost"

	MarkupTypeFlat    = "flat"
	MarkupTypePercent = "percent"

	DNSModeZyadCloudflare = "zyad_cloudflare"
	DNSModeCustomNS       = "custom_ns"

	OrderActionRegister = "register"
	OrderActionRenew    = "renew"
)

type OrderStatus string

const (
	OrderPendingPayment     OrderStatus = "pending_payment"
	OrderPaid               OrderStatus = "paid"
	OrderProvisioning       OrderStatus = "provisioning"
	OrderAwaitingBalance    OrderStatus = "awaiting_balance"
	OrderPendingDocs        OrderStatus = "pending_docs"
	OrderCompleted          OrderStatus = "completed"
	OrderProvisioningFailed OrderStatus = "provisioning_failed"
	OrderCancelled          OrderStatus = "cancelled"
	OrderRefunded           OrderStatus = "refunded"
)

type RegistrationStatus string

const (
	RegProvisioning   RegistrationStatus = "provisioning"
	RegPendingDocs    RegistrationStatus = "pending_docs"
	RegActive         RegistrationStatus = "active"
	RegExpiringSoon   RegistrationStatus = "expiring_soon"
	RegExpired        RegistrationStatus = "expired"
	RegRedemption     RegistrationStatus = "redemption"
	RegTransferredOut RegistrationStatus = "transferred_out"
	RegDeleted        RegistrationStatus = "deleted"
	RegFailed         RegistrationStatus = "failed"
)

type TLDConfig struct {
	TLD                   string
	Enabled               bool
	RequiresDocuments     bool
	MinSLDLength          int
	MinYears              int
	MaxYears              int
	MarkupType            string // "flat" | "percent"
	MarkupValue           int64  // IDR if flat; basis points (100 = 1%) if percent
	RoundingUnit          int64
	CachedRegisterCostIDR *int64
	CachedRenewCostIDR    *int64
	CostSyncedAt          *time.Time
	DisplayOrder          int
	UpdatedBy             *string
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// CalculateSellPrice computes markup and final IDR sell price (rounded up to RoundingUnit)
// on top of the registrar's grand_total cost (already including registrar PPN).
func (c TLDConfig) CalculateSellPrice(costGrandTotalIDR int64) (markupIDR int64, sellPriceIDR int64) {
	if costGrandTotalIDR <= 0 {
		return 0, 0
	}
	var rawMarkup int64
	switch c.MarkupType {
	case MarkupTypePercent:
		rawMarkup = int64(math.Ceil(float64(costGrandTotalIDR) * float64(c.MarkupValue) / 10000.0))
	default:
		rawMarkup = c.MarkupValue
	}
	if rawMarkup < 0 {
		rawMarkup = 0
	}
	rawSell := costGrandTotalIDR + rawMarkup
	unit := c.RoundingUnit
	if unit <= 1 {
		return rawMarkup, rawSell
	}
	rem := rawSell % unit
	if rem > 0 {
		rawSell += unit - rem
	}
	return rawSell - costGrandTotalIDR, rawSell
}

type RegistrantProfile struct {
	ID               string
	OrganizationID   string
	Provider         string
	ProviderHandleID string
	ContactType      string // "individual" | "organization"
	Name             string
	OrganizationName string
	Email            string
	Phone            string
	Street           string
	City             string
	State            string
	PostalCode       string
	CountryCode      string
	IsDefault        bool
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type DomainRegistration struct {
	ID                   string
	OrganizationID       string
	OrganizationDomainID *string
	Provider             string
	DomainName           string
	TLD                  string
	Status               RegistrationStatus
	RegistrantProfileID  *string
	ProviderHandleID     string
	ProviderDomainID     string
	DNSMode              string
	CloudflareZoneID     string
	Nameservers          []string
	AutoRenew            bool
	RegisteredAt         *time.Time
	ExpiresAt            *time.Time
	LastSyncedAt         *time.Time
	CreatedAt            time.Time
	UpdatedAt            time.Time
	DeletedAt            *time.Time
}

type DomainOrder struct {
	ID                  string
	OrganizationID      string
	RegistrationID      *string
	Action              string // "register" | "renew"
	DomainName          string
	TLD                 string
	PeriodYears         int
	RegistrantProfileID *string
	DNSMode             string
	CustomNameservers   []string
	CostSubtotalIDR     int64
	CostTaxIDR          int64
	CostGrandTotalIDR   int64
	MarkupIDR           int64
	SellPriceIDR        int64
	ReceivableInvoiceID *string
	PaymentURL          string
	PaidAt              *time.Time
	Status              OrderStatus
	ProviderOrderID     string
	ProviderChargedIDR  int64
	IdempotencyKey      string
	Attempts            int
	LastError           string
	NextRetryAt         *time.Time
	CreatedBy           *string
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

type WebhookEvent struct {
	ID             string
	Provider       string
	WebhookEventID string
	EventType      string
	DomainName     string
	Payload        []byte
	Status         string
	ErrorMessage   string
	ProcessedAt    *time.Time
	ReceivedAt     time.Time
}

type KYCDocumentStatus string

const (
	KYCDocPendingVerification KYCDocumentStatus = "pending_verification"
	KYCDocRequestInfo         KYCDocumentStatus = "request_info"
	KYCDocApproved            KYCDocumentStatus = "approved"
	KYCDocRejected            KYCDocumentStatus = "rejected"
	KYCDocSuperseded          KYCDocumentStatus = "superseded"
)

type KYCDocument struct {
	ID                 string
	OrganizationID     string
	RegistrationID     string
	OrderID            *string
	DomainName         string
	DocType            string
	DocLabel           string
	Filename           string
	ContentType        string
	SizeBytes          int64
	ProviderDocumentID string
	ProviderObjectKey  string
	Status             KYCDocumentStatus
	RejectReason       string
	UploadedBy         *string
	ReviewedAt         *time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

var sldPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// ParseDomainName normalizes a domain string and extracts its SLD and TLD
// against the configured TLD catalog (longest TLD suffix match first so .my.id
// beats .id).
func ParseDomainName(raw string, knownTLDs []string) (domainName, sld, tld string, err error) {
	clean := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if clean == "" || len(clean) > 253 {
		return "", "", "", fmt.Errorf("nama domain tidak valid")
	}
	var bestTLD string
	for _, candidate := range knownTLDs {
		norm := NormalizeTLD(candidate)
		if norm == "" {
			continue
		}
		if strings.HasSuffix(clean, norm) && len(norm) > len(bestTLD) {
			bestTLD = norm
		}
	}
	if bestTLD == "" {
		return "", "", "", fmt.Errorf("ekstensi domain tidak didukung")
	}
	sldPart := strings.TrimSuffix(clean, bestTLD)
	if sldPart == "" || strings.Contains(sldPart, ".") || !sldPattern.MatchString(sldPart) {
		return "", "", "", fmt.Errorf("nama domain hanya boleh huruf, angka, dan tanda hubung (tanpa subdomain)")
	}
	return sldPart + bestTLD, sldPart, bestTLD, nil
}

func NormalizeTLD(raw string) string {
	t := strings.ToLower(strings.TrimSpace(raw))
	if t == "" {
		return ""
	}
	if !strings.HasPrefix(t, ".") {
		t = "." + t
	}
	return t
}

func NormalizeLabelQuery(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "www.")
	if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[:idx]
	}
	return strings.TrimSuffix(strings.TrimSpace(s), ".")
}
