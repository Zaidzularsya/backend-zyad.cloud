package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/modules/domainregistrar/domain"
	"zyad.cloud/internal/modules/domainregistrar/dto"
	"zyad.cloud/internal/modules/domainregistrar/repository"
	"zyad.cloud/internal/platform/cloudflaredns"
	"zyad.cloud/internal/platform/idcloudhost"
)

// InvoiceRequest describes the DOKU/receivable invoice issued by the platform
// organization to the purchasing tenant.
type InvoiceRequest struct {
	OrderID        string
	OrganizationID string
	BuyerName      string
	BuyerEmail     string
	BuyerPhone     string
	Description    string
	AmountIDR      int64
	DueAt          time.Time
}

type IssuedInvoice struct {
	InvoiceID  string
	PaymentURL string
}

type InvoiceIssuer interface {
	IssueInvoice(ctx context.Context, req InvoiceRequest, actorUserID string) (IssuedInvoice, error)
}

// BillingAdjuster handles unpaid invoice voiding on order cancellation and
// crediting a tenant's settlement balance when a paid order is rejected.
type BillingAdjuster interface {
	VoidInvoice(ctx context.Context, invoiceID, reason, actorUserID string) error
	CreditTenantBalance(ctx context.Context, tenantOrgID string, amountIDR int64, note, actorUserID string) (entryID string, err error)
}

// CustomDomainAttacher activates a newly registered domain directly inside
// organization_domains (type=custom, status=active, ssl_status=provisioning)
// so Caddy On-Demand TLS serves HTTPS without manual TXT verification.
type CustomDomainAttacher interface {
	AttachProvisionedDomain(ctx context.Context, orgID, host, actorUserID string) (orgDomainID string, err error)
}

type Config struct {
	Driver             string
	DNSDriver          string
	WebhookSecret      string
	MinBalanceAlertIDR int64
	AutoDNSTargetIPv4  string
}

type Service struct {
	repo      repository.Repository
	registrar idcloudhost.Client
	dns       cloudflaredns.Client
	invoices  InvoiceIssuer
	adjuster  BillingAdjuster
	attacher  CustomDomainAttacher
	cfg       Config
	logger    *slog.Logger
	now       func() time.Time

	docTypesMu       sync.Mutex
	docTypesCache    []dto.DocTypeItem
	docTypesCachedAt time.Time
}

func New(
	repo repository.Repository,
	registrar idcloudhost.Client,
	dns cloudflaredns.Client,
	invoices InvoiceIssuer,
	attacher CustomDomainAttacher,
	cfg Config,
	logger *slog.Logger,
) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		repo:      repo,
		registrar: registrar,
		dns:       dns,
		invoices:  invoices,
		attacher:  attacher,
		cfg:       cfg,
		logger:    logger,
		now:       func() time.Time { return time.Now().UTC() },
	}
}

func (s *Service) WithBillingAdjuster(adjuster BillingAdjuster) *Service {
	s.adjuster = adjuster
	return s
}

func (s *Service) ListTenantTLDs(ctx context.Context) ([]dto.TLDItem, error) {
	tlds, err := s.repo.ListTLDs(ctx, true)
	if err != nil {
		return nil, err
	}
	docTypes := s.getRegistrantDocTypes(ctx)
	out := make([]dto.TLDItem, 0, len(tlds))
	for _, t := range tlds {
		item := dto.TLDItem{
			TLD:               t.TLD,
			Enabled:           t.Enabled,
			RequiresDocuments: t.RequiresDocuments,
			MinSLDLength:      t.MinSLDLength,
			MinYears:          t.MinYears,
			MaxYears:          t.MaxYears,
			DisplayOrder:      t.DisplayOrder,
		}
		if t.RequiresDocuments {
			item.RequiredDocTypes = docTypesForTLD(docTypes, t.TLD)
		}
		if t.CachedRegisterCostIDR != nil && *t.CachedRegisterCostIDR > 0 {
			_, sell := t.CalculateSellPrice(*t.CachedRegisterCostIDR)
			item.EstimatedSellPriceIDR = &sell
		}
		out = append(out, item)
	}
	return out, nil
}

func (s *Service) ListDocTypes(ctx context.Context) ([]dto.DocTypeItem, error) {
	return s.getRegistrantDocTypes(ctx), nil
}

func (s *Service) CheckDomains(ctx context.Context, req dto.CheckDomainsRequest) ([]dto.DomainCheckItem, error) {
	tlds, err := s.repo.ListTLDs(ctx, true)
	if err != nil {
		return nil, err
	}
	docTypes := s.getRegistrantDocTypes(ctx)
	tldMap := make(map[string]domain.TLDConfig, len(tlds))
	knownTLDs := make([]string, 0, len(tlds))
	for _, t := range tlds {
		tldMap[t.TLD] = t
		knownTLDs = append(knownTLDs, t.TLD)
	}
	if len(knownTLDs) == 0 {
		return nil, coreerrors.New("NO_ACTIVE_TLDS", "Belum ada ekstensi domain yang aktif untuk pembelian.", http.StatusServiceUnavailable)
	}

	candidates := buildCheckCandidates(req, knownTLDs)
	if len(candidates) == 0 {
		return nil, coreerrors.New("VALIDATION_ERROR", "Masukkan nama domain yang ingin dicari.", http.StatusBadRequest)
	}
	if len(candidates) > 20 {
		candidates = candidates[:20]
	}

	apiResults, err := s.registrar.CheckAvailability(ctx, candidates)
	if err != nil {
		return nil, coreerrors.Wrap("REGISTRAR_CHECK_FAILED", "Gagal memeriksa ketersediaan domain ke registrar.", http.StatusBadGateway, err)
	}

	out := make([]dto.DomainCheckItem, 0, len(apiResults))
	for _, r := range apiResults {
		name, sld, tld, parseErr := domain.ParseDomainName(r.Name, knownTLDs)
		if parseErr != nil {
			continue
		}
		cfg, ok := tldMap[tld]
		if !ok {
			continue
		}

		item := dto.DomainCheckItem{
			Domain:       name,
			TLD:          tld,
			Available:    r.Available,
			IsPremium:    r.IsPremium || r.IsLengthBased,
			RequiresDocs: cfg.RequiresDocuments,
			Reason:       r.Reason,
			Description:  r.Description,
			Currency:     "IDR",
			MinYears:     cfg.MinYears,
			MaxYears:     cfg.MaxYears,
		}
		if cfg.RequiresDocuments {
			item.RequiredDocTypes = docTypesForTLD(docTypes, tld)
		}

		if !r.Available {
			if r.Reason == "unsupported_tld" || r.Reason == "tld_disabled" {
				continue
			}
			item.Purchasable = false
			if item.Description == "" {
				item.Description = "Domain sudah terdaftar"
			}
			out = append(out, item)
			continue
		}

		if len(sld) < cfg.MinSLDLength {
			item.IsPremium = true
			item.Purchasable = false
			item.Reason = "min_sld_length"
			item.Description = fmt.Sprintf("Domain %s minimal %d karakter (domain pendek masuk kategori premium)", tld, cfg.MinSLDLength)
			out = append(out, item)
			continue
		}

		if item.IsPremium {
			item.Purchasable = false
			item.Reason = "premium_not_supported"
			item.Description = "Domain premium — hubungi tim Zyad untuk penawaran khusus"
			out = append(out, item)
			continue
		}

		if r.Pricing != nil && r.Pricing.GrandTotal > 0 {
			_, sell := cfg.CalculateSellPrice(r.Pricing.GrandTotal)
			item.SellPriceIDR = sell
			item.Purchasable = true
			// Best-effort refresh cached register cost.
			cost := r.Pricing.GrandTotal
			_ = s.repo.UpdateTLDCachedCosts(ctx, tld, &cost, nil, s.now())
		} else {
			item.Purchasable = false
			item.Reason = "pricing_unavailable"
			item.Description = "Harga domain sementara tidak tersedia"
		}
		out = append(out, item)
	}
	return out, nil
}

func buildCheckCandidates(req dto.CheckDomainsRequest, knownTLDs []string) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(name string) {
		n := domain.NormalizeLabelQuery(name)
		if n == "" {
			return
		}
		if _, ok := seen[n]; ok {
			return
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}

	for _, n := range req.Names {
		if parsed, _, _, err := domain.ParseDomainName(n, knownTLDs); err == nil {
			add(parsed)
		}
	}

	q := domain.NormalizeLabelQuery(req.Query)
	if q != "" {
		// If user typed a full domain (e.g. "toko.id"), check that exact domain first,
		// then suggest the same SLD across other enabled TLDs.
		if parsed, sld, _, err := domain.ParseDomainName(q, knownTLDs); err == nil {
			add(parsed)
			for _, tld := range knownTLDs {
				add(sld + tld)
			}
		} else if !strings.Contains(q, ".") {
			targetTLDs := knownTLDs
			if len(req.TLDs) > 0 {
				var filtered []string
				for _, rt := range req.TLDs {
					norm := domain.NormalizeTLD(rt)
					for _, kt := range knownTLDs {
						if kt == norm {
							filtered = append(filtered, kt)
						}
					}
				}
				if len(filtered) > 0 {
					targetTLDs = filtered
				}
			}
			for _, tld := range targetTLDs {
				if parsed, _, _, err := domain.ParseDomainName(q+tld, knownTLDs); err == nil {
					add(parsed)
				}
			}
		}
	}
	return out
}

func (s *Service) ListRegistrantProfiles(ctx context.Context, orgID string) ([]dto.RegistrantProfileResponse, error) {
	items, err := s.repo.ListRegistrantProfiles(ctx, orgID)
	if err != nil {
		return nil, err
	}
	out := make([]dto.RegistrantProfileResponse, 0, len(items))
	for _, p := range items {
		out = append(out, mapProfileResponse(p))
	}
	return out, nil
}

func (s *Service) CreateRegistrantProfile(ctx context.Context, orgID string, req dto.UpsertRegistrantProfileRequest) (dto.RegistrantProfileResponse, error) {
	isDef := true
	if req.IsDefault != nil {
		isDef = *req.IsDefault
	}
	country := strings.ToUpper(strings.TrimSpace(req.CountryCode))
	if country == "" {
		country = "ID"
	}
	p, err := s.repo.CreateRegistrantProfile(ctx, domain.RegistrantProfile{
		OrganizationID:   orgID,
		Provider:         domain.ProviderIDCloudHost,
		ContactType:      strings.TrimSpace(req.ContactType),
		Name:             strings.TrimSpace(req.Name),
		OrganizationName: strings.TrimSpace(req.OrganizationName),
		Email:            strings.TrimSpace(strings.ToLower(req.Email)),
		Phone:            strings.TrimSpace(req.Phone),
		Street:           strings.TrimSpace(req.Street),
		City:             strings.TrimSpace(req.City),
		State:            strings.TrimSpace(req.State),
		PostalCode:       strings.TrimSpace(req.PostalCode),
		CountryCode:      country,
		IsDefault:        isDef,
	})
	if err != nil {
		return dto.RegistrantProfileResponse{}, err
	}
	return mapProfileResponse(p), nil
}

func (s *Service) CreateRegisterOrder(ctx context.Context, orgID, actorUserID string, req dto.CreateRegisterOrderRequest) (dto.DomainOrderResponse, error) {
	if !req.AcceptedNonRefundable {
		return dto.DomainOrderResponse{}, coreerrors.New(
			"NON_REFUNDABLE_ACK_REQUIRED",
			"Anda wajib menyetujui kebijakan bahwa registrasi domain tidak dapat dibatalkan atau di-refund setelah diproses.",
			http.StatusBadRequest,
		)
	}

	tlds, err := s.repo.ListTLDs(ctx, true)
	if err != nil {
		return dto.DomainOrderResponse{}, err
	}
	known := make([]string, 0, len(tlds))
	tldMap := make(map[string]domain.TLDConfig, len(tlds))
	for _, t := range tlds {
		known = append(known, t.TLD)
		tldMap[t.TLD] = t
	}

	domainName, sld, tld, err := domain.ParseDomainName(req.DomainName, known)
	if err != nil {
		return dto.DomainOrderResponse{}, coreerrors.New("INVALID_DOMAIN", err.Error(), http.StatusBadRequest)
	}
	cfg := tldMap[tld]
	if !cfg.Enabled {
		return dto.DomainOrderResponse{}, coreerrors.New("TLD_NOT_AVAILABLE", "Ekstensi domain ini belum tersedia untuk pembelian mandiri.", http.StatusUnprocessableEntity)
	}
	if len(sld) < cfg.MinSLDLength {
		return dto.DomainOrderResponse{}, coreerrors.New("DOMAIN_TOO_SHORT", fmt.Sprintf("Domain %s minimal %d karakter.", tld, cfg.MinSLDLength), http.StatusBadRequest)
	}
	if req.PeriodYears < cfg.MinYears || req.PeriodYears > cfg.MaxYears {
		return dto.DomainOrderResponse{}, coreerrors.New("INVALID_PERIOD", fmt.Sprintf("Durasi pendaftaran harus antara %d hingga %d tahun.", cfg.MinYears, cfg.MaxYears), http.StatusBadRequest)
	}

	dnsMode := strings.TrimSpace(req.DNSMode)
	if dnsMode == "" {
		dnsMode = domain.DNSModeZyadCloudflare
	}
	var customNS []string
	if dnsMode == domain.DNSModeCustomNS {
		customNS, err = validateNameservers(req.CustomNameservers)
		if err != nil {
			return dto.DomainOrderResponse{}, coreerrors.New("INVALID_NAMESERVERS", err.Error(), http.StatusBadRequest)
		}
	}

	// Resolve or create registrant profile.
	var profile domain.RegistrantProfile
	if strings.TrimSpace(req.RegistrantProfileID) != "" {
		profile, err = s.repo.FindRegistrantProfile(ctx, orgID, strings.TrimSpace(req.RegistrantProfileID))
		if err != nil {
			return dto.DomainOrderResponse{}, coreerrors.New("REGISTRANT_NOT_FOUND", "Profil pemilik domain tidak ditemukan.", http.StatusNotFound)
		}
	} else if req.RegistrantProfile != nil {
		created, err := s.CreateRegistrantProfile(ctx, orgID, *req.RegistrantProfile)
		if err != nil {
			return dto.DomainOrderResponse{}, err
		}
		profile, err = s.repo.FindRegistrantProfile(ctx, orgID, created.ID)
		if err != nil {
			return dto.DomainOrderResponse{}, err
		}
	} else {
		return dto.DomainOrderResponse{}, coreerrors.New("REGISTRANT_REQUIRED", "Lengkapi data pemilik domain (WHOIS) terlebih dahulu.", http.StatusBadRequest)
	}

	// Quote authoritative cost from registrar.
	quote, err := s.registrar.GetPricingQuote(ctx, domainName, req.PeriodYears, domain.OrderActionRegister)
	if err != nil {
		return dto.DomainOrderResponse{}, coreerrors.Wrap("PRICING_QUOTE_FAILED", "Gagal mengambil harga domain dari registrar.", http.StatusBadGateway, err)
	}
	if !quote.Active || quote.GrandTotalIDR <= 0 {
		return dto.DomainOrderResponse{}, coreerrors.New("PRICING_INACTIVE", "Harga ekstensi domain ini sedang tidak aktif.", http.StatusUnprocessableEntity)
	}
	if quote.IsPremium {
		return dto.DomainOrderResponse{}, coreerrors.New("PREMIUM_DOMAIN_NOT_SUPPORTED", "Domain ini termasuk kategori premium dan belum mendukung pembelian mandiri.", http.StatusUnprocessableEntity)
	}

	markupIDR, sellPriceIDR := cfg.CalculateSellPrice(quote.GrandTotalIDR)
	actor := nullIfEmpty(actorUserID)
	profID := profile.ID
	idemKey := "zyad-dom-" + randomHex(16)

	order, err := s.repo.CreateOrder(ctx, domain.DomainOrder{
		OrganizationID:      orgID,
		Action:              domain.OrderActionRegister,
		DomainName:          domainName,
		TLD:                 tld,
		PeriodYears:         req.PeriodYears,
		RegistrantProfileID: &profID,
		DNSMode:             dnsMode,
		CustomNameservers:   customNS,
		CostSubtotalIDR:     quote.SubtotalIDR,
		CostTaxIDR:          quote.TaxIDR,
		CostGrandTotalIDR:   quote.GrandTotalIDR,
		MarkupIDR:           markupIDR,
		SellPriceIDR:        sellPriceIDR,
		Status:              domain.OrderPendingPayment,
		IdempotencyKey:      idemKey,
		CreatedBy:           actor,
	})
	if err != nil {
		return dto.DomainOrderResponse{}, err
	}

	// Issue platform receivable / DOKU invoice.
	if s.invoices != nil {
		inv, err := s.invoices.IssueInvoice(ctx, InvoiceRequest{
			OrderID:        order.ID,
			OrganizationID: orgID,
			BuyerName:      profile.Name,
			BuyerEmail:     profile.Email,
			BuyerPhone:     profile.Phone,
			Description:    fmt.Sprintf("Registrasi domain %s (%d tahun)", domainName, req.PeriodYears),
			AmountIDR:      sellPriceIDR,
			DueAt:          s.now().Add(24 * time.Hour),
		}, actorUserID)
		if err != nil {
			_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderCancelled, nil, "", 0, err.Error(), nil)
			return dto.DomainOrderResponse{}, err
		}
		order, err = s.repo.SetOrderInvoice(ctx, orgID, order.ID, inv.InvoiceID, inv.PaymentURL)
		if err != nil {
			return dto.DomainOrderResponse{}, err
		}
	}

	return mapOrderResponse(order, false, ""), nil
}

func (s *Service) CreateRenewOrder(ctx context.Context, orgID, actorUserID, registrationID string, req dto.CreateRenewOrderRequest) (dto.DomainOrderResponse, error) {
	if !req.AcceptedNonRefundable {
		return dto.DomainOrderResponse{}, coreerrors.New(
			"NON_REFUNDABLE_ACK_REQUIRED",
			"Anda wajib menyetujui kebijakan bahwa perpanjangan domain tidak dapat dibatalkan setelah diproses.",
			http.StatusBadRequest,
		)
	}
	reg, err := s.repo.FindRegistration(ctx, orgID, registrationID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return dto.DomainOrderResponse{}, coreerrors.New("DOMAIN_NOT_FOUND", "Domain tidak ditemukan.", http.StatusNotFound)
		}
		return dto.DomainOrderResponse{}, err
	}
	if reg.Status == domain.RegDeleted || reg.Status == domain.RegTransferredOut {
		return dto.DomainOrderResponse{}, coreerrors.New("DOMAIN_NOT_RENEWABLE", "Status domain tidak dapat diperpanjang.", http.StatusConflict)
	}

	cfg, err := s.repo.FindTLD(ctx, reg.TLD)
	if err != nil {
		return dto.DomainOrderResponse{}, coreerrors.New("TLD_NOT_CONFIGURED", "Konfigurasi TLD tidak ditemukan.", http.StatusUnprocessableEntity)
	}
	if req.PeriodYears < cfg.MinYears || req.PeriodYears > cfg.MaxYears {
		return dto.DomainOrderResponse{}, coreerrors.New("INVALID_PERIOD", fmt.Sprintf("Durasi perpanjangan harus antara %d hingga %d tahun.", cfg.MinYears, cfg.MaxYears), http.StatusBadRequest)
	}

	quote, err := s.registrar.GetPricingQuote(ctx, reg.DomainName, req.PeriodYears, domain.OrderActionRenew)
	if err != nil {
		return dto.DomainOrderResponse{}, coreerrors.Wrap("PRICING_QUOTE_FAILED", "Gagal mengambil harga perpanjangan domain.", http.StatusBadGateway, err)
	}
	if !quote.Active || quote.GrandTotalIDR <= 0 {
		return dto.DomainOrderResponse{}, coreerrors.New("PRICING_INACTIVE", "Harga perpanjangan domain tidak tersedia.", http.StatusUnprocessableEntity)
	}

	markupIDR, sellPriceIDR := cfg.CalculateSellPrice(quote.GrandTotalIDR)
	actor := nullIfEmpty(actorUserID)
	regID := reg.ID
	order, err := s.repo.CreateOrder(ctx, domain.DomainOrder{
		OrganizationID:      orgID,
		RegistrationID:      &regID,
		Action:              domain.OrderActionRenew,
		DomainName:          reg.DomainName,
		TLD:                 reg.TLD,
		PeriodYears:         req.PeriodYears,
		RegistrantProfileID: reg.RegistrantProfileID,
		DNSMode:             reg.DNSMode,
		CostSubtotalIDR:     quote.SubtotalIDR,
		CostTaxIDR:          quote.TaxIDR,
		CostGrandTotalIDR:   quote.GrandTotalIDR,
		MarkupIDR:           markupIDR,
		SellPriceIDR:        sellPriceIDR,
		Status:              domain.OrderPendingPayment,
		IdempotencyKey:      "zyad-ren-" + randomHex(16),
		CreatedBy:           actor,
	})
	if err != nil {
		return dto.DomainOrderResponse{}, err
	}

	var buyerName, buyerEmail, buyerPhone string
	if reg.RegistrantProfileID != nil {
		if p, err := s.repo.FindRegistrantProfile(ctx, orgID, *reg.RegistrantProfileID); err == nil {
			buyerName, buyerEmail, buyerPhone = p.Name, p.Email, p.Phone
		}
	}
	if buyerName == "" {
		buyerName = "Pemilik Domain " + reg.DomainName
	}

	if s.invoices != nil {
		inv, err := s.invoices.IssueInvoice(ctx, InvoiceRequest{
			OrderID:        order.ID,
			OrganizationID: orgID,
			BuyerName:      buyerName,
			BuyerEmail:     buyerEmail,
			BuyerPhone:     buyerPhone,
			Description:    fmt.Sprintf("Perpanjangan domain %s (%d tahun)", reg.DomainName, req.PeriodYears),
			AmountIDR:      sellPriceIDR,
			DueAt:          s.now().Add(24 * time.Hour),
		}, actorUserID)
		if err != nil {
			_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderCancelled, nil, "", 0, err.Error(), nil)
			return dto.DomainOrderResponse{}, err
		}
		order, err = s.repo.SetOrderInvoice(ctx, orgID, order.ID, inv.InvoiceID, inv.PaymentURL)
		if err != nil {
			return dto.DomainOrderResponse{}, err
		}
	}

	return mapOrderResponse(order, false, ""), nil
}

// HandleInvoicePaid is invoked by the receivable InvoicePaid / InvoicePaidReplay
// listener. Non-domain invoices are silently ignored.
func (s *Service) HandleInvoicePaid(ctx context.Context, invoiceID string) error {
	order, err := s.repo.FindOrderByInvoiceID(ctx, invoiceID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil
		}
		return err
	}
	if order.Status == domain.OrderCompleted || order.Status == domain.OrderProvisioning {
		return nil
	}
	if order.Status == domain.OrderPendingPayment {
		if _, _, err := s.repo.MarkOrderPaid(ctx, order.ID, s.now()); err != nil {
			return err
		}
	}
	// Try provisioning immediately; any transient failure stays queued for the worker.
	return s.ProcessOrder(ctx, order.ID)
}

func (s *Service) ProcessOrder(ctx context.Context, orderID string) error {
	order, claimed, err := s.repo.ClaimOrderForProvisioning(ctx, orderID)
	if err != nil || !claimed {
		return err
	}

	// Preflight balance check so insufficient deposit enters awaiting_balance cleanly.
	bal, err := s.registrar.GetBalance(ctx)
	if err != nil {
		retryAt := s.now().Add(5 * time.Minute)
		_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderProvisioningFailed, nil, "", 0, "cek saldo registrar gagal: "+err.Error(), &retryAt)
		return err
	}
	if bal.Available < order.CostGrandTotalIDR {
		retryAt := s.now().Add(15 * time.Minute)
		msg := fmt.Sprintf("Saldo deposit registrar kurang: tersedia Rp%d, dibutuhkan Rp%d. Silakan top-up lalu klik Proses Ulang.", bal.Available, order.CostGrandTotalIDR)
		_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderAwaitingBalance, nil, "", 0, msg, &retryAt)
		return nil
	}

	switch order.Action {
	case domain.OrderActionRegister:
		return s.provisionRegister(ctx, order)
	case domain.OrderActionRenew:
		return s.provisionRenew(ctx, order)
	default:
		_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderProvisioningFailed, nil, "", 0, "aksi order tidak dikenal: "+order.Action, nil)
		return nil
	}
}

func (s *Service) provisionRegister(ctx context.Context, order domain.DomainOrder) error {
	if order.RegistrantProfileID == nil {
		_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderProvisioningFailed, nil, "", 0, "profil registrant tidak tersedia", nil)
		return nil
	}
	profile, err := s.repo.FindRegistrantProfile(ctx, order.OrganizationID, *order.RegistrantProfileID)
	if err != nil {
		_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderProvisioningFailed, nil, "", 0, "gagal memuat profil registrant: "+err.Error(), nil)
		return err
	}

	// 1. Ensure Cloudflare DNS zone + A records when dns_mode == zyad_cloudflare.
	nameservers := order.CustomNameservers
	var cfZoneID string
	if order.DNSMode == domain.DNSModeZyadCloudflare {
		if s.dns == nil {
			_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderProvisioningFailed, nil, "", 0, "Cloudflare DNS client belum terkonfigurasi", nil)
			return nil
		}
		zone, err := s.dns.EnsureZone(ctx, order.DomainName)
		if err != nil {
			retryAt := s.now().Add(5 * time.Minute)
			_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderProvisioningFailed, nil, "", 0, "gagal membuat zona DNS Cloudflare: "+err.Error(), &retryAt)
			return err
		}
		cfZoneID = zone.ID
		nameservers = zone.Nameservers
		if targetIP := strings.TrimSpace(s.cfg.AutoDNSTargetIPv4); targetIP != "" {
			if err := s.dns.UpsertARecord(ctx, zone.ID, order.DomainName, targetIP); err != nil {
				retryAt := s.now().Add(5 * time.Minute)
				_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderProvisioningFailed, nil, "", 0, "gagal membuat A record apex: "+err.Error(), &retryAt)
				return err
			}
			if err := s.dns.UpsertARecord(ctx, zone.ID, "www."+order.DomainName, targetIP); err != nil {
				s.logger.Warn("failed to upsert www A record", "domain", order.DomainName, "error", err)
			}
		}
	}
	if len(nameservers) < 2 {
		_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderProvisioningFailed, nil, "", 0, "nameserver minimal 2 host", nil)
		return nil
	}

	// 2. Ensure registrant contact handle on IDCloudHost.
	handleID := strings.TrimSpace(profile.ProviderHandleID)
	if handleID == "" {
		desired := "zyad-" + strings.ReplaceAll(profile.ID, "-", "")[:12]
		contactResp, err := s.registrar.CreateContact(ctx, idcloudhost.CreateContactRequest{
			HandleID:     desired,
			Type:         profile.ContactType,
			Name:         profile.Name,
			Organization: profile.OrganizationName,
			Email:        profile.Email,
			Phone:        profile.Phone,
			Address: idcloudhost.ContactAddress{
				Street:      profile.Street,
				City:        profile.City,
				State:       profile.State,
				PostalCode:  profile.PostalCode,
				CountryCode: profile.CountryCode,
			},
		})
		if err != nil {
			retryAt := s.now().Add(5 * time.Minute)
			_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderProvisioningFailed, nil, "", 0, "gagal membuat contact handle registrar: "+err.Error(), &retryAt)
			return err
		}
		handleID = contactResp.HandleID
		_ = s.repo.UpdateRegistrantHandle(ctx, order.OrganizationID, profile.ID, handleID)
	}

	// 3. Register domain at IDCloudHost using idempotency key.
	regResp, err := s.registrar.RegisterDomain(ctx, order.IdempotencyKey, idcloudhost.RegisterDomainRequest{
		Name:               order.DomainName,
		PeriodYears:        order.PeriodYears,
		Nameservers:        nameservers,
		RegistrantHandleID: handleID,
		AdminHandleID:      handleID,
		TechHandleID:       handleID,
		BillingHandleID:    handleID,
		AutoRenew:          false,
	})
	if err != nil {
		var apiErr *idcloudhost.APIError
		if errors.As(err, &apiErr) && apiErr.IsInsufficientBalance() {
			retryAt := s.now().Add(15 * time.Minute)
			_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderAwaitingBalance, nil, "", 0, apiErr.Error(), &retryAt)
			return nil
		}
		retryAt := s.now().Add(10 * time.Minute)
		_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderProvisioningFailed, nil, "", 0, err.Error(), &retryAt)
		return err
	}

	now := s.now()
	exp := regResp.ExpiresAt.UTC()
	regStatus := domain.RegActive
	orderStatus := domain.OrderCompleted
	if strings.EqualFold(regResp.Status, "pending_docs") {
		regStatus = domain.RegPendingDocs
		orderStatus = domain.OrderPendingDocs
	}

	// 4. Attach directly into organization_domains so Caddy On-Demand TLS serves HTTPS.
	var orgDomainID *string
	if s.attacher != nil && regStatus == domain.RegActive {
		actor := ""
		if order.CreatedBy != nil {
			actor = *order.CreatedBy
		}
		id, attachErr := s.attacher.AttachProvisionedDomain(ctx, order.OrganizationID, order.DomainName, actor)
		if attachErr != nil {
			s.logger.Warn("domain registered at registrar but failed to attach organization_domain", "domain", order.DomainName, "error", attachErr)
		} else if id != "" {
			orgDomainID = &id
		}
	}

	reg, err := s.repo.UpsertRegistration(ctx, domain.DomainRegistration{
		OrganizationID:       order.OrganizationID,
		OrganizationDomainID: orgDomainID,
		Provider:             domain.ProviderIDCloudHost,
		DomainName:           order.DomainName,
		TLD:                  order.TLD,
		Status:               regStatus,
		RegistrantProfileID:  order.RegistrantProfileID,
		ProviderHandleID:     handleID,
		ProviderDomainID:     regResp.Domain,
		DNSMode:              order.DNSMode,
		CloudflareZoneID:     cfZoneID,
		Nameservers:          nameservers,
		AutoRenew:            false,
		RegisteredAt:         &now,
		ExpiresAt:            &exp,
	})
	if err != nil {
		return err
	}

	regID := reg.ID
	return s.repo.UpdateOrderOutcome(ctx, order.ID, orderStatus, &regID, regResp.OrderID, regResp.Charged, "", nil)
}

func (s *Service) provisionRenew(ctx context.Context, order domain.DomainOrder) error {
	renResp, err := s.registrar.RenewDomain(ctx, order.IdempotencyKey, order.DomainName, idcloudhost.RenewDomainRequest{
		PeriodYears: order.PeriodYears,
	})
	if err != nil {
		var apiErr *idcloudhost.APIError
		if errors.As(err, &apiErr) && apiErr.IsInsufficientBalance() {
			retryAt := s.now().Add(15 * time.Minute)
			_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderAwaitingBalance, nil, "", 0, apiErr.Error(), &retryAt)
			return nil
		}
		retryAt := s.now().Add(10 * time.Minute)
		_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderProvisioningFailed, nil, "", 0, err.Error(), &retryAt)
		return err
	}

	newExp := renResp.NewExpiresAt.UTC()
	_ = s.repo.UpdateRegistrationLifecycle(ctx, order.DomainName, domain.RegActive, &newExp)
	return s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderCompleted, order.RegistrationID, renResp.OrderID, renResp.Charged, "", nil)
}

func (s *Service) RunProvisioningBatch(ctx context.Context, limit int) (int, error) {
	ids, err := s.repo.ListProvisionableOrderIDs(ctx, limit)
	if err != nil {
		return 0, err
	}
	processed := 0
	for _, id := range ids {
		if err := s.ProcessOrder(ctx, id); err != nil {
			s.logger.Warn("domain order provisioning attempt failed", "order_id", id, "error", err)
			continue
		}
		processed++
	}
	return processed, nil
}

func (s *Service) ListRegistrations(ctx context.Context, orgID string) ([]dto.DomainRegistrationResponse, error) {
	items, err := s.repo.ListRegistrations(ctx, orgID)
	if err != nil {
		return nil, err
	}
	out := make([]dto.DomainRegistrationResponse, 0, len(items))
	for _, item := range items {
		out = append(out, mapRegistrationResponse(item))
	}
	return out, nil
}

func (s *Service) ListTenantOrders(ctx context.Context, orgID string, page, perPage int) ([]dto.DomainOrderResponse, int64, error) {
	if page < 1 {
		page = 1
	}
	if perPage <= 0 || perPage > 50 {
		perPage = 20
	}
	items, total, err := s.repo.ListOrdersByOrg(ctx, orgID, perPage, (page-1)*perPage)
	if err != nil {
		return nil, 0, err
	}
	out := make([]dto.DomainOrderResponse, 0, len(items))
	for _, o := range items {
		out = append(out, mapOrderResponse(o, false, ""))
	}
	return out, total, nil
}

func (s *Service) UpdateNameservers(ctx context.Context, orgID, registrationID string, req dto.UpdateNameserversRequest) (dto.DomainRegistrationResponse, error) {
	reg, err := s.repo.FindRegistration(ctx, orgID, registrationID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return dto.DomainRegistrationResponse{}, coreerrors.New("DOMAIN_NOT_FOUND", "Domain tidak ditemukan.", http.StatusNotFound)
		}
		return dto.DomainRegistrationResponse{}, err
	}

	var targetNS []string
	cfZoneID := reg.CloudflareZoneID
	if req.DNSMode == domain.DNSModeZyadCloudflare {
		if s.dns == nil {
			return dto.DomainRegistrationResponse{}, coreerrors.New("DNS_NOT_CONFIGURED", "Auto-DNS Cloudflare belum aktif.", http.StatusServiceUnavailable)
		}
		zone, err := s.dns.EnsureZone(ctx, reg.DomainName)
		if err != nil {
			return dto.DomainRegistrationResponse{}, coreerrors.Wrap("DNS_PROVISION_FAILED", "Gagal menyiapkan zona DNS Cloudflare.", http.StatusBadGateway, err)
		}
		cfZoneID = zone.ID
		targetNS = zone.Nameservers
		if targetIP := strings.TrimSpace(s.cfg.AutoDNSTargetIPv4); targetIP != "" {
			_ = s.dns.UpsertARecord(ctx, zone.ID, reg.DomainName, targetIP)
			_ = s.dns.UpsertARecord(ctx, zone.ID, "www."+reg.DomainName, targetIP)
		}
	} else {
		targetNS, err = validateNameservers(req.Nameservers)
		if err != nil {
			return dto.DomainRegistrationResponse{}, coreerrors.New("INVALID_NAMESERVERS", err.Error(), http.StatusBadRequest)
		}
	}

	if err := s.registrar.UpdateDomain(ctx, reg.DomainName, idcloudhost.UpdateDomainRequest{
		Nameservers: targetNS,
	}); err != nil {
		return dto.DomainRegistrationResponse{}, coreerrors.Wrap("REGISTRAR_UPDATE_FAILED", "Gagal memperbarui nameserver di registrar.", http.StatusBadGateway, err)
	}

	updated, err := s.repo.UpdateRegistrationDNS(ctx, orgID, reg.ID, req.DNSMode, cfZoneID, targetNS)
	if err != nil {
		return dto.DomainRegistrationResponse{}, err
	}
	return mapRegistrationResponse(updated), nil
}

func (s *Service) GetAuthCode(ctx context.Context, orgID, registrationID string) (dto.AuthCodeResponse, error) {
	reg, err := s.repo.FindRegistration(ctx, orgID, registrationID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return dto.AuthCodeResponse{}, coreerrors.New("DOMAIN_NOT_FOUND", "Domain tidak ditemukan.", http.StatusNotFound)
		}
		return dto.AuthCodeResponse{}, err
	}
	resp, err := s.registrar.GenerateAuthInfo(ctx, reg.DomainName)
	if err != nil {
		return dto.AuthCodeResponse{}, coreerrors.Wrap("REGISTRAR_AUTH_CODE_FAILED", "Gagal mengambil EPP Auth Code dari registrar.", http.StatusBadGateway, err)
	}
	return dto.AuthCodeResponse{
		Domain:    reg.DomainName,
		AuthCode:  resp.AuthInfo,
		ExpiresAt: resp.ExpiresAt,
	}, nil
}

func (s *Service) ListRegistrationDocuments(ctx context.Context, orgID, registrationID string, syncFromProvider bool) (dto.RegistrationDocumentsResponse, error) {
	reg, err := s.repo.FindRegistration(ctx, orgID, registrationID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return dto.RegistrationDocumentsResponse{}, coreerrors.New("DOMAIN_NOT_FOUND", "Domain tidak ditemukan.", http.StatusNotFound)
		}
		return dto.RegistrationDocumentsResponse{}, err
	}

	if syncFromProvider {
		if remoteDocs, syncErr := s.registrar.ListDocuments(ctx, reg.DomainName); syncErr == nil {
			now := s.now()
			for _, rd := range remoteDocs {
				st := normalizeKYCDocStatus(rd.Status)
				var reviewedAt *time.Time
				if st == domain.KYCDocApproved || st == domain.KYCDocRejected || st == domain.KYCDocRequestInfo {
					reviewedAt = &now
				}
				updated, _ := s.repo.UpdateKYCDocumentStatusByProviderID(ctx, rd.ID, st, rd.RejectReason, reviewedAt)
				if !updated && rd.DocType != "" {
					_ = s.repo.UpdateKYCDocumentStatusByDomainAndType(ctx, reg.DomainName, rd.DocType, st, rd.RejectReason, reviewedAt)
				}
			}
		} else {
			s.logger.Warn("failed to sync KYC document statuses from registrar", "domain", reg.DomainName, "error", syncErr)
		}
	}

	docs, err := s.repo.ListKYCDocumentsByRegistration(ctx, orgID, reg.ID)
	if err != nil {
		return dto.RegistrationDocumentsResponse{}, err
	}
	reqTypes := docTypesForTLD(s.getRegistrantDocTypes(ctx), reg.TLD)
	docItems := make([]dto.KYCDocumentResponse, 0, len(docs))
	for _, d := range docs {
		docItems = append(docItems, mapKYCDocumentResponse(d))
	}
	return dto.RegistrationDocumentsResponse{
		RegistrationID:   reg.ID,
		DomainName:       reg.DomainName,
		TLD:              reg.TLD,
		Status:           string(reg.Status),
		RequiredDocTypes: reqTypes,
		Documents:        docItems,
	}, nil
}

func (s *Service) UploadRegistrationDocument(
	ctx context.Context,
	orgID, actorUserID, registrationID, docType, filename string,
	data []byte,
) (dto.KYCDocumentResponse, error) {
	reg, err := s.repo.FindRegistration(ctx, orgID, registrationID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return dto.KYCDocumentResponse{}, coreerrors.New("DOMAIN_NOT_FOUND", "Domain tidak ditemukan.", http.StatusNotFound)
		}
		return dto.KYCDocumentResponse{}, err
	}

	code := strings.ToUpper(strings.TrimSpace(docType))
	if code == "" {
		return dto.KYCDocumentResponse{}, coreerrors.New("INVALID_DOC_TYPE", "Jenis dokumen KYC wajib dipilih.", http.StatusBadRequest)
	}

	allTypes := s.getRegistrantDocTypes(ctx)
	reqTypes := docTypesForTLD(allTypes, reg.TLD)
	var matchedDocType *dto.DocTypeItem
	searchPool := reqTypes
	if len(searchPool) == 0 {
		searchPool = allTypes
	}
	for i := range searchPool {
		if strings.EqualFold(searchPool[i].Code, code) {
			matchedDocType = &searchPool[i]
			break
		}
	}
	if matchedDocType == nil {
		return dto.KYCDocumentResponse{}, coreerrors.New("INVALID_DOC_TYPE", fmt.Sprintf("Jenis dokumen %s tidak berlaku untuk ekstensi %s.", code, reg.TLD), http.StatusBadRequest)
	}

	maxMB := matchedDocType.MaxSizeMB
	if maxMB <= 0 {
		maxMB = 10
	}
	maxBytes := int64(maxMB) * 1024 * 1024
	if len(data) == 0 {
		return dto.KYCDocumentResponse{}, coreerrors.New("EMPTY_FILE", "File dokumen tidak boleh kosong.", http.StatusBadRequest)
	}
	if int64(len(data)) > maxBytes {
		return dto.KYCDocumentResponse{}, coreerrors.New("FILE_TOO_LARGE", fmt.Sprintf("Ukuran file melebihi batas maksimal %d MB.", maxMB), http.StatusBadRequest)
	}

	detectedType := detectAllowedDocumentMIME(data)
	if detectedType == "" {
		return dto.KYCDocumentResponse{}, coreerrors.New("UNSUPPORTED_FILE_TYPE", "Format dokumen harus berupa PDF, JPG, atau PNG.", http.StatusBadRequest)
	}

	safeName := sanitizeUploadFilename(filename, detectedType)

	// Step 1: Issue S3 presigned upload URL from IDCloudHost.
	uploadTicket, err := s.registrar.RequestDocumentUploadURL(ctx, idcloudhost.DocumentUploadURLRequest{
		DocType:     matchedDocType.Code,
		Filename:    safeName,
		ContentType: detectedType,
		SizeBytes:   int64(len(data)),
	})
	if err != nil {
		return dto.KYCDocumentResponse{}, coreerrors.Wrap("DOC_UPLOAD_URL_FAILED", "Gagal meminta tautan unggah dokumen ke registrar.", http.StatusBadGateway, err)
	}

	// Step 2: PUT binary file directly to S3 presigned URL.
	if err := s.registrar.UploadDocumentToPresignedURL(ctx, uploadTicket.UploadURL, uploadTicket.Headers, detectedType, data); err != nil {
		return dto.KYCDocumentResponse{}, coreerrors.Wrap("DOC_UPLOAD_FAILED", "Gagal mengunggah file dokumen ke penyimpanan registrar.", http.StatusBadGateway, err)
	}

	// Link latest register order (provider_order_id + local order_id) when available.
	var localOrderID *string
	var providerOrderID string
	if ord, ordErr := s.repo.FindLatestRegisterOrderByDomain(ctx, orgID, reg.DomainName); ordErr == nil {
		oid := ord.ID
		localOrderID = &oid
		providerOrderID = ord.ProviderOrderID
	}

	// Step 3: Confirm upload at IDCloudHost to trigger AV scan + OCR + admin review queue.
	confirmed, err := s.registrar.ConfirmDocumentUpload(ctx, idcloudhost.ConfirmDocumentRequest{
		Key:                uploadTicket.Key,
		DocType:            matchedDocType.Code,
		Filename:           safeName,
		SizeBytes:          int64(len(data)),
		ContentType:        detectedType,
		DomainName:         reg.DomainName,
		OrderID:            providerOrderID,
		RegistrantHandleID: reg.ProviderHandleID,
	})
	if err != nil {
		return dto.KYCDocumentResponse{}, coreerrors.Wrap("DOC_CONFIRM_FAILED", "Gagal mengonfirmasi dokumen KYC di registrar.", http.StatusBadGateway, err)
	}

	_ = s.repo.SupersedePendingKYCDocuments(ctx, orgID, reg.ID, matchedDocType.Code)

	saved, err := s.repo.CreateKYCDocument(ctx, domain.KYCDocument{
		OrganizationID:     orgID,
		RegistrationID:     reg.ID,
		OrderID:            localOrderID,
		DomainName:         reg.DomainName,
		DocType:            matchedDocType.Code,
		DocLabel:           matchedDocType.Label,
		Filename:           safeName,
		ContentType:        detectedType,
		SizeBytes:          int64(len(data)),
		ProviderDocumentID: confirmed.ID,
		ProviderObjectKey:  uploadTicket.Key,
		Status:             normalizeKYCDocStatus(confirmed.Status),
		RejectReason:       confirmed.RejectReason,
		UploadedBy:         nullIfEmpty(actorUserID),
	})
	if err != nil {
		return dto.KYCDocumentResponse{}, err
	}
	return mapKYCDocumentResponse(saved), nil
}

// HandleWebhook validates HMAC signature, deduplicates via X-Webhook-Id, and
// syncs domain/balance state from IDCloudHost events.
func (s *Service) HandleWebhook(ctx context.Context, rawBody []byte, eventType, webhookID, xSig, xWebSig string) error {
	if err := idcloudhost.VerifyWebhookSignature(s.cfg.WebhookSecret, rawBody, xSig, xWebSig, s.now()); err != nil {
		return coreerrors.Wrap("INVALID_WEBHOOK_SIGNATURE", "Tanda tangan webhook tidak valid.", http.StatusUnauthorized, err)
	}
	eventType = strings.TrimSpace(eventType)
	webhookID = strings.TrimSpace(webhookID)
	if webhookID == "" {
		webhookID = "gen-" + randomHex(16)
	}

	var payload map[string]any
	_ = json.Unmarshal(rawBody, &payload)
	domainName, _ := payload["domain"].(string)

	inserted, err := s.repo.InsertWebhookEventIfNew(ctx, domain.WebhookEvent{
		Provider:       domain.ProviderIDCloudHost,
		WebhookEventID: webhookID,
		EventType:      eventType,
		DomainName:     strings.ToLower(strings.TrimSpace(domainName)),
		Payload:        rawBody,
	})
	if err != nil {
		return err
	}
	if !inserted {
		// Duplicate delivery (at-least-once) — acknowledge cleanly.
		return nil
	}

	var expiresAt *time.Time
	if rawExp, ok := payload["expires_at"].(string); ok && rawExp != "" {
		if parsed, err := time.Parse(time.RFC3339, rawExp); err == nil {
			u := parsed.UTC()
			expiresAt = &u
		}
	}

	var procErr error
	switch eventType {
	case "domain.docs_required":
		if domainName != "" {
			procErr = s.repo.UpdateRegistrationLifecycle(ctx, domainName, domain.RegPendingDocs, expiresAt)
		}
	case "document.approved", "document.info_requested", "document.rejected":
		now := s.now()
		docID := firstNonEmptyString(payload, "document_id", "id")
		docType := firstNonEmptyString(payload, "doc_type", "document_type")
		reason := firstNonEmptyString(payload, "reject_reason", "reason", "note", "message")
		st := domain.KYCDocApproved
		if eventType == "document.info_requested" {
			st = domain.KYCDocRequestInfo
		} else if eventType == "document.rejected" {
			st = domain.KYCDocRejected
		}
		updated, err := s.repo.UpdateKYCDocumentStatusByProviderID(ctx, docID, st, reason, &now)
		if err != nil {
			procErr = err
		} else if !updated && domainName != "" && docType != "" {
			procErr = s.repo.UpdateKYCDocumentStatusByDomainAndType(ctx, domainName, docType, st, reason, &now)
		}
	case "domain.activated", "domain.renewed", "domain.restored":
		if domainName != "" {
			procErr = s.repo.UpdateRegistrationLifecycle(ctx, domainName, domain.RegActive, expiresAt)
			if procErr == nil && eventType == "domain.activated" {
				_ = s.repo.UpdatePendingDocsOrderStatusByDomain(ctx, domainName, domain.OrderCompleted, "")
				if s.attacher != nil {
					if reg, err := s.repo.FindRegistrationByDomain(ctx, domainName); err == nil && reg.OrganizationDomainID == nil {
						if id, err := s.attacher.AttachProvisionedDomain(ctx, reg.OrganizationID, reg.DomainName, ""); err == nil && id != "" {
							reg.OrganizationDomainID = &id
							reg.Status = domain.RegActive
							_, _ = s.repo.UpsertRegistration(ctx, reg)
						}
					}
				}
			}
		}
	case "domain.expiring_soon":
		if domainName != "" {
			procErr = s.repo.UpdateRegistrationLifecycle(ctx, domainName, domain.RegExpiringSoon, expiresAt)
		}
	case "domain.expired":
		if domainName != "" {
			procErr = s.repo.UpdateRegistrationLifecycle(ctx, domainName, domain.RegExpired, expiresAt)
		}
	case "domain.entered_redemption":
		if domainName != "" {
			procErr = s.repo.UpdateRegistrationLifecycle(ctx, domainName, domain.RegRedemption, expiresAt)
		}
	case "domain.deleted", "domain.deleted_after_expired":
		if domainName != "" {
			procErr = s.repo.UpdateRegistrationLifecycle(ctx, domainName, domain.RegDeleted, expiresAt)
			if procErr == nil && eventType == "domain.deleted" {
				_ = s.repo.UpdatePendingDocsOrderStatusByDomain(
					ctx,
					domainName,
					domain.OrderRefunded,
					"Verifikasi dokumen KYC ditolak; saldo deposit reseller telah dikembalikan otomatis oleh IDCloudHost.",
				)
			}
		}
	case "domain.transfer_out.completed":
		if domainName != "" {
			procErr = s.repo.UpdateRegistrationLifecycle(ctx, domainName, domain.RegTransferredOut, expiresAt)
		}
	case "topup.approved":
		// Deposit just arrived — retry awaiting_balance orders asynchronously.
		go func() {
			bgCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			ids, err := s.repo.ListAwaitingBalanceOrderIDs(bgCtx, 20)
			if err != nil {
				return
			}
			for _, id := range ids {
				_ = s.ProcessOrder(bgCtx, id)
			}
		}()
	case "webhook.test":
		// Acknowledge test ping.
	default:
		_ = s.repo.UpdateWebhookEventStatus(ctx, domain.ProviderIDCloudHost, webhookID, "ignored", "")
		return nil
	}

	if procErr != nil {
		_ = s.repo.UpdateWebhookEventStatus(ctx, domain.ProviderIDCloudHost, webhookID, "failed", procErr.Error())
		return procErr
	}
	_ = s.repo.UpdateWebhookEventStatus(ctx, domain.ProviderIDCloudHost, webhookID, "processed", "")
	return nil
}

// --- Platform Admin Operations ---

func (s *Service) PlatformOverview(ctx context.Context) (dto.PlatformOverviewResponse, error) {
	counts, err := s.repo.PlatformCounts(ctx)
	if err != nil {
		return dto.PlatformOverviewResponse{}, err
	}
	resp := dto.PlatformOverviewResponse{
		Driver:                   s.cfg.Driver,
		DNSDriver:                s.cfg.DNSDriver,
		MinBalanceAlertIDR:       s.cfg.MinBalanceAlertIDR,
		AwaitingBalanceCount:     counts.AwaitingBalance,
		ProvisioningFailedCount:  counts.ProvisioningFailed,
		PendingPaymentCount:      counts.PendingPayment,
		PendingDocsCount:         counts.PendingDocs,
		ActiveRegistrationsCount: counts.ActiveRegistrations,
		ExpiringSoonCount:        counts.ExpiringSoon,
	}
	bal, err := s.registrar.GetBalance(ctx)
	if err != nil {
		resp.BalanceError = err.Error()
		resp.BalanceLow = true
	} else {
		resp.BalanceIDR = bal.Balance
		resp.AvailableBalanceIDR = bal.Available
		resp.HeldBalanceIDR = bal.Held
		resp.BalanceLow = s.cfg.MinBalanceAlertIDR > 0 && bal.Available < s.cfg.MinBalanceAlertIDR
	}
	return resp, nil
}

func (s *Service) PlatformListTLDs(ctx context.Context) ([]dto.TLDItem, error) {
	tlds, err := s.repo.ListTLDs(ctx, false)
	if err != nil {
		return nil, err
	}
	out := make([]dto.TLDItem, 0, len(tlds))
	for _, t := range tlds {
		item := dto.TLDItem{
			TLD:                   t.TLD,
			Enabled:               t.Enabled,
			RequiresDocuments:     t.RequiresDocuments,
			MinSLDLength:          t.MinSLDLength,
			MinYears:              t.MinYears,
			MaxYears:              t.MaxYears,
			MarkupType:            t.MarkupType,
			MarkupValue:           t.MarkupValue,
			RoundingUnit:          t.RoundingUnit,
			CachedRegisterCostIDR: t.CachedRegisterCostIDR,
			CachedRenewCostIDR:    t.CachedRenewCostIDR,
			CostSyncedAt:          t.CostSyncedAt,
			DisplayOrder:          t.DisplayOrder,
		}
		if t.CachedRegisterCostIDR != nil && *t.CachedRegisterCostIDR > 0 {
			_, sell := t.CalculateSellPrice(*t.CachedRegisterCostIDR)
			item.EstimatedSellPriceIDR = &sell
		}
		out = append(out, item)
	}
	return out, nil
}

func (s *Service) PlatformUpdateTLD(ctx context.Context, actorUserID, tld string, req dto.UpdateTLDConfigRequest) (dto.TLDItem, error) {
	cfg, err := s.repo.FindTLD(ctx, tld)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return dto.TLDItem{}, coreerrors.New("TLD_NOT_FOUND", "Konfigurasi TLD tidak ditemukan.", http.StatusNotFound)
		}
		return dto.TLDItem{}, err
	}
	if req.Enabled != nil {
		cfg.Enabled = *req.Enabled
	}
	if req.MinSLDLength != nil && *req.MinSLDLength >= 1 {
		cfg.MinSLDLength = *req.MinSLDLength
	}
	if req.MinYears != nil && *req.MinYears >= 1 {
		cfg.MinYears = *req.MinYears
	}
	if req.MaxYears != nil && *req.MaxYears >= cfg.MinYears {
		cfg.MaxYears = *req.MaxYears
	}
	if req.MarkupType != nil {
		mt := strings.ToLower(strings.TrimSpace(*req.MarkupType))
		if mt != domain.MarkupTypeFlat && mt != domain.MarkupTypePercent {
			return dto.TLDItem{}, coreerrors.New("INVALID_MARKUP_TYPE", "markup_type harus 'flat' atau 'percent'.", http.StatusBadRequest)
		}
		cfg.MarkupType = mt
	}
	if req.MarkupValue != nil {
		if *req.MarkupValue < 0 {
			return dto.TLDItem{}, coreerrors.New("INVALID_MARKUP_VALUE", "markup_value tidak boleh negatif.", http.StatusBadRequest)
		}
		cfg.MarkupValue = *req.MarkupValue
	}
	if req.RoundingUnit != nil && *req.RoundingUnit >= 1 {
		cfg.RoundingUnit = *req.RoundingUnit
	}
	if req.DisplayOrder != nil {
		cfg.DisplayOrder = *req.DisplayOrder
	}
	cfg.UpdatedBy = nullIfEmpty(actorUserID)

	updated, err := s.repo.UpdateTLD(ctx, cfg)
	if err != nil {
		return dto.TLDItem{}, err
	}
	item := dto.TLDItem{
		TLD:                   updated.TLD,
		Enabled:               updated.Enabled,
		RequiresDocuments:     updated.RequiresDocuments,
		MinSLDLength:          updated.MinSLDLength,
		MinYears:              updated.MinYears,
		MaxYears:              updated.MaxYears,
		MarkupType:            updated.MarkupType,
		MarkupValue:           updated.MarkupValue,
		RoundingUnit:          updated.RoundingUnit,
		CachedRegisterCostIDR: updated.CachedRegisterCostIDR,
		CachedRenewCostIDR:    updated.CachedRenewCostIDR,
		CostSyncedAt:          updated.CostSyncedAt,
		DisplayOrder:          updated.DisplayOrder,
	}
	if updated.CachedRegisterCostIDR != nil && *updated.CachedRegisterCostIDR > 0 {
		_, sell := updated.CalculateSellPrice(*updated.CachedRegisterCostIDR)
		item.EstimatedSellPriceIDR = &sell
	}
	return item, nil
}

func (s *Service) PlatformSyncTLDCosts(ctx context.Context) (int, error) {
	// 1. Auto-discover active TLD catalog & KYC document requirements from registrar.
	supportedSet := make(map[string]bool)
	if publicTLDs, err := s.registrar.ListPublicTLDs(ctx); err != nil {
		s.logger.Warn("failed to discover public TLDs from registrar, falling back to existing catalog", "error", err)
	} else if len(publicTLDs) > 0 {
		docRequiredSet := map[string]bool{
			".co.id":     true,
			".or.id":     true,
			".sch.id":    true,
			".ac.id":     true,
			".ponpes.id": true,
		}
		if docTypes, docErr := s.registrar.ListDocTypes(ctx); docErr != nil {
			s.logger.Warn("failed to load doc-types from registrar, using default KYC TLD list", "error", docErr)
		} else {
			for _, dt := range docTypes {
				for _, reqTLD := range dt.RequiredFor {
					if norm := domain.NormalizeTLD(reqTLD); norm != "" {
						docRequiredSet[norm] = true
					}
				}
			}
		}

		supportedList := make([]string, 0, len(publicTLDs))
		for idx, pt := range publicTLDs {
			tld := domain.NormalizeTLD(pt.TLD)
			if tld == "" {
				continue
			}
			supportedSet[tld] = true
			supportedList = append(supportedList, tld)

			requiresDocs := docRequiredSet[tld]
			minSLD := 3
			if tld == ".id" {
				minSLD = 5
			}
			minYears := pt.MinPeriodYears
			if minYears < 1 {
				minYears = 1
			}
			maxYears := pt.MaxPeriodYears
			if maxYears < minYears {
				maxYears = 5
			}
			if maxYears > 5 {
				maxYears = 5
			}
			markup := int64(25000)
			if tld == ".id" {
				markup = 30000
			} else if pt.RegisterPrice > 0 && pt.RegisterPrice < 100000 {
				markup = 15000
			}
			displayOrder := 70 + idx
			if requiresDocs {
				displayOrder = 140 + idx
			}

			if err := s.repo.UpsertDiscoveredTLD(ctx, domain.TLDConfig{
				TLD:               tld,
				Enabled:           !requiresDocs,
				RequiresDocuments: requiresDocs,
				MinSLDLength:      minSLD,
				MinYears:          minYears,
				MaxYears:          maxYears,
				MarkupType:        domain.MarkupTypeFlat,
				MarkupValue:       markup,
				RoundingUnit:      1000,
				DisplayOrder:      displayOrder,
			}); err != nil {
				s.logger.Warn("failed to upsert discovered TLD", "tld", tld, "error", err)
			}
		}
		if err := s.repo.DisableUnsupportedTLDs(ctx, supportedList); err != nil {
			s.logger.Warn("failed to disable unsupported TLDs", "error", err)
		}
	}

	// 2. Refresh Silver-tier register & renew quotes (including PPN) for supported TLDs.
	tlds, err := s.repo.ListTLDs(ctx, false)
	if err != nil {
		return 0, err
	}
	synced := 0
	now := s.now()
	for _, t := range tlds {
		if len(supportedSet) > 0 && !supportedSet[t.TLD] {
			continue
		}
		sample := "zyadchecksample" + t.TLD
		regQ, err := s.registrar.GetPricingQuote(ctx, sample, 1, domain.OrderActionRegister)
		if err != nil || !regQ.Active {
			continue
		}
		regCost := regQ.GrandTotalIDR
		var renewPtr *int64
		if renQ, err := s.registrar.GetPricingQuote(ctx, sample, 1, domain.OrderActionRenew); err == nil && renQ.Active {
			rc := renQ.GrandTotalIDR
			renewPtr = &rc
		}
		if err := s.repo.UpdateTLDCachedCosts(ctx, t.TLD, &regCost, renewPtr, now); err == nil {
			synced++
		}
	}
	return synced, nil
}

func (s *Service) PlatformListOrders(ctx context.Context, q dto.PlatformOrderListQuery) ([]dto.DomainOrderResponse, int64, error) {
	page := q.Page
	if page < 1 {
		page = 1
	}
	perPage := q.PerPage
	if perPage <= 0 || perPage > 100 {
		perPage = 25
	}
	rows, total, err := s.repo.PlatformListOrders(ctx, repository.PlatformOrderFilter{
		Status: q.Status,
		Search: q.Search,
		Limit:  perPage,
		Offset: (page - 1) * perPage,
	})
	if err != nil {
		return nil, 0, err
	}
	out := make([]dto.DomainOrderResponse, 0, len(rows))
	for _, r := range rows {
		out = append(out, mapOrderResponse(r.Order, true, r.OrganizationName))
	}
	return out, total, nil
}

func (s *Service) PlatformRetryOrder(ctx context.Context, orderID string) (dto.DomainOrderResponse, error) {
	order, err := s.repo.FindOrderByID(ctx, orderID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return dto.DomainOrderResponse{}, coreerrors.New("ORDER_NOT_FOUND", "Order domain tidak ditemukan.", http.StatusNotFound)
		}
		return dto.DomainOrderResponse{}, err
	}
	if order.Status != domain.OrderPaid && order.Status != domain.OrderAwaitingBalance && order.Status != domain.OrderProvisioningFailed {
		return dto.DomainOrderResponse{}, coreerrors.New("ORDER_NOT_RETRYABLE", "Hanya order berstatus paid, awaiting_balance, atau provisioning_failed yang bisa diproses ulang.", http.StatusConflict)
	}
	_ = s.ProcessOrder(ctx, orderID)
	updated, err := s.repo.FindOrderByID(ctx, orderID)
	if err != nil {
		return dto.DomainOrderResponse{}, err
	}
	return mapOrderResponse(updated, true, ""), nil
}

// CancelTenantOrder cancels an unpaid (pending_payment) domain order on behalf of the tenant
// and voids its receivable invoice so the checkout link can no longer be paid.
func (s *Service) CancelTenantOrder(ctx context.Context, orgID, actorUserID, orderID string, req dto.TenantCancelOrderRequest) (dto.DomainOrderResponse, error) {
	order, err := s.repo.FindOrderByOrg(ctx, orgID, orderID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return dto.DomainOrderResponse{}, coreerrors.New("ORDER_NOT_FOUND", "Pesanan domain tidak ditemukan.", http.StatusNotFound)
		}
		return dto.DomainOrderResponse{}, err
	}
	if order.Status != domain.OrderPendingPayment {
		return dto.DomainOrderResponse{}, coreerrors.New(
			"ORDER_NOT_CANCELLABLE",
			"Hanya pesanan yang belum dibayar yang dapat dibatalkan langsung. Untuk pesanan yang sudah dibayar, hubungi admin Zyad.",
			http.StatusConflict,
		)
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "Dibatalkan oleh pemesan"
	}
	note := "Dibatalkan pemesan: " + reason
	updated, ok, err := s.repo.CancelOrderAtomic(ctx, order.ID, []domain.OrderStatus{domain.OrderPendingPayment}, domain.OrderCancelled, note)
	if err != nil {
		return dto.DomainOrderResponse{}, err
	}
	if !ok {
		return dto.DomainOrderResponse{}, coreerrors.New("ORDER_NOT_CANCELLABLE", "Status pesanan sudah berubah dan tidak dapat dibatalkan.", http.StatusConflict)
	}
	if s.adjuster != nil && order.ReceivableInvoiceID != nil && strings.TrimSpace(*order.ReceivableInvoiceID) != "" {
		if voidErr := s.adjuster.VoidInvoice(ctx, *order.ReceivableInvoiceID, note, actorUserID); voidErr != nil {
			s.logger.Warn("failed to void unpaid receivable invoice on tenant cancel", "order_id", order.ID, "invoice_id", *order.ReceivableInvoiceID, "error", voidErr)
		}
	}
	return mapOrderResponse(updated, false, ""), nil
}

// PlatformCancelOrder lets a platform admin cancel an unpaid order or reject & refund a paid
// order that has not yet been registered at IDCloudHost (provider_order_id == "").
func (s *Service) PlatformCancelOrder(ctx context.Context, actorUserID, orderID string, req dto.PlatformCancelOrderRequest) (dto.DomainOrderResponse, error) {
	order, err := s.repo.FindOrderByID(ctx, orderID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return dto.DomainOrderResponse{}, coreerrors.New("ORDER_NOT_FOUND", "Order domain tidak ditemukan.", http.StatusNotFound)
		}
		return dto.DomainOrderResponse{}, err
	}
	reason := strings.TrimSpace(req.Reason)
	if len(reason) < 3 {
		return dto.DomainOrderResponse{}, coreerrors.New("VALIDATION_ERROR", "Alasan penolakan atau pembatalan wajib diisi minimal 3 karakter.", http.StatusBadRequest)
	}
	if strings.TrimSpace(order.ProviderOrderID) != "" {
		return dto.DomainOrderResponse{}, coreerrors.New(
			"ORDER_ALREADY_REGISTERED",
			"Order ini sudah diproses di registrar IDCloudHost sehingga tidak dapat dibatalkan sepihak.",
			http.StatusConflict,
		)
	}

	// Case 1: Unpaid order -> cancelled + void invoice.
	if order.Status == domain.OrderPendingPayment {
		note := "Dibatalkan admin: " + reason
		updated, ok, err := s.repo.CancelOrderAtomic(ctx, order.ID, []domain.OrderStatus{domain.OrderPendingPayment}, domain.OrderCancelled, note)
		if err != nil {
			return dto.DomainOrderResponse{}, err
		}
		if !ok {
			return dto.DomainOrderResponse{}, coreerrors.New("ORDER_NOT_CANCELLABLE", "Status order berubah sebelum dibatalkan.", http.StatusConflict)
		}
		if s.adjuster != nil && order.ReceivableInvoiceID != nil && strings.TrimSpace(*order.ReceivableInvoiceID) != "" {
			if voidErr := s.adjuster.VoidInvoice(ctx, *order.ReceivableInvoiceID, note, actorUserID); voidErr != nil {
				s.logger.Warn("failed to void unpaid receivable invoice on admin cancel", "order_id", order.ID, "invoice_id", *order.ReceivableInvoiceID, "error", voidErr)
			}
		}
		return mapOrderResponse(updated, true, ""), nil
	}

	// Case 2: Paid but not yet registered at IDCloudHost -> rejected + refund.
	if order.Status != domain.OrderPaid && order.Status != domain.OrderAwaitingBalance && order.Status != domain.OrderProvisioningFailed {
		return dto.DomainOrderResponse{}, coreerrors.New(
			"ORDER_NOT_CANCELLABLE",
			"Hanya order berstatus pending_payment, paid, awaiting_balance, atau provisioning_failed yang belum terdaftar di registrar yang dapat ditolak.",
			http.StatusConflict,
		)
	}

	refundMethod := strings.TrimSpace(req.RefundMethod)
	if refundMethod == "" {
		refundMethod = "settlement_balance"
	}
	refundRef := strings.TrimSpace(req.RefundReference)

	allowedPaid := []domain.OrderStatus{domain.OrderPaid, domain.OrderAwaitingBalance, domain.OrderProvisioningFailed}
	note := "Ditolak admin (refund manual transfer bank): " + reason
	if refundRef != "" {
		note += " | Ref: " + refundRef
	}
	if refundMethod == "settlement_balance" {
		note = "Ditolak admin (kredit otomatis ke Saldo Organisasi): " + reason
	}

	// Atomically claim the order into refunded status first to prevent double-crediting.
	updated, ok, err := s.repo.CancelOrderAtomic(ctx, order.ID, allowedPaid, domain.OrderRefunded, note)
	if err != nil {
		return dto.DomainOrderResponse{}, err
	}
	if !ok {
		return dto.DomainOrderResponse{}, coreerrors.New("ORDER_NOT_CANCELLABLE", "Order sedang diproses atau sudah tidak dapat ditolak.", http.StatusConflict)
	}

	if refundMethod == "settlement_balance" {
		if s.adjuster == nil {
			_ = s.repo.UpdateOrderOutcome(ctx, order.ID, order.Status, order.RegistrationID, "", 0, order.LastError, order.NextRetryAt)
			return dto.DomainOrderResponse{}, coreerrors.New("REFUND_LEDGER_UNAVAILABLE", "Layanan kredit Saldo Organisasi belum terkonfigurasi. Gunakan metode Refund Manual.", http.StatusServiceUnavailable)
		}
		ledgerNote := fmt.Sprintf("Refund order domain %s (%s): %s", order.DomainName, order.ID[:8], reason)
		if len(ledgerNote) > 480 {
			ledgerNote = ledgerNote[:480]
		}
		entryID, creditErr := s.adjuster.CreditTenantBalance(ctx, order.OrganizationID, order.SellPriceIDR, ledgerNote, actorUserID)
		if creditErr != nil {
			// Restore previous status so admin can switch to manual transfer without losing the order.
			_ = s.repo.UpdateOrderOutcome(ctx, order.ID, order.Status, order.RegistrationID, "", 0, order.LastError, order.NextRetryAt)
			return dto.DomainOrderResponse{}, coreerrors.Wrap(
				"REFUND_CREDIT_FAILED",
				"Gagal mengkredit Saldo Organisasi tenant ("+creditErr.Error()+"). Coba gunakan metode Refund Manual.",
				http.StatusUnprocessableEntity,
				creditErr,
			)
		}
		if entryID != "" {
			finalNote := fmt.Sprintf("Ditolak admin (kredit otomatis ke Saldo Organisasi, entri %s): %s", entryID, reason)
			_ = s.repo.UpdateOrderOutcome(ctx, order.ID, domain.OrderRefunded, order.RegistrationID, "", 0, finalNote, nil)
			updated.LastError = finalNote
		}
	}

	return mapOrderResponse(updated, true, ""), nil
}

func validateNameservers(raw []string) ([]string, error) {
	seen := make(map[string]struct{})
	out := make([]string, 0, len(raw))
	for _, ns := range raw {
		clean := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(ns)), ".")
		if clean == "" {
			continue
		}
		if !strings.Contains(clean, ".") || strings.ContainsAny(clean, " /:@") || len(clean) > 253 {
			return nil, fmt.Errorf("nameserver tidak valid: %s", ns)
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	if len(out) < 2 || len(out) > 13 {
		return nil, fmt.Errorf("jumlah nameserver harus antara 2 hingga 13 host")
	}
	return out, nil
}

func mapProfileResponse(p domain.RegistrantProfile) dto.RegistrantProfileResponse {
	return dto.RegistrantProfileResponse{
		ID:               p.ID,
		ContactType:      p.ContactType,
		Name:             p.Name,
		OrganizationName: p.OrganizationName,
		Email:            p.Email,
		Phone:            p.Phone,
		Street:           p.Street,
		City:             p.City,
		State:            p.State,
		PostalCode:       p.PostalCode,
		CountryCode:      p.CountryCode,
		IsDefault:        p.IsDefault,
		CreatedAt:        p.CreatedAt,
		UpdatedAt:        p.UpdatedAt,
	}
}

func mapOrderResponse(o domain.DomainOrder, includeCosts bool, orgName string) dto.DomainOrderResponse {
	resp := dto.DomainOrderResponse{
		ID:                  o.ID,
		OrganizationID:      o.OrganizationID,
		OrganizationName:    orgName,
		RegistrationID:      o.RegistrationID,
		Action:              o.Action,
		DomainName:          o.DomainName,
		TLD:                 o.TLD,
		PeriodYears:         o.PeriodYears,
		DNSMode:             o.DNSMode,
		SellPriceIDR:        o.SellPriceIDR,
		ReceivableInvoiceID: o.ReceivableInvoiceID,
		PaymentURL:          o.PaymentURL,
		PaidAt:              o.PaidAt,
		Status:              string(o.Status),
		ProviderOrderID:     o.ProviderOrderID,
		Attempts:            o.Attempts,
		LastError:           o.LastError,
		CreatedAt:           o.CreatedAt,
		UpdatedAt:           o.UpdatedAt,
	}
	if includeCosts {
		resp.CostGrandTotalIDR = o.CostGrandTotalIDR
		resp.MarkupIDR = o.MarkupIDR
	}
	return resp
}

func mapRegistrationResponse(r domain.DomainRegistration) dto.DomainRegistrationResponse {
	ns := r.Nameservers
	if ns == nil {
		ns = []string{}
	}
	return dto.DomainRegistrationResponse{
		ID:                   r.ID,
		OrganizationID:       r.OrganizationID,
		OrganizationDomainID: r.OrganizationDomainID,
		DomainName:           r.DomainName,
		TLD:                  r.TLD,
		Status:               string(r.Status),
		DNSMode:              r.DNSMode,
		Nameservers:          ns,
		AutoRenew:            r.AutoRenew,
		RegisteredAt:         r.RegisteredAt,
		ExpiresAt:            r.ExpiresAt,
		LastSyncedAt:         r.LastSyncedAt,
		CreatedAt:            r.CreatedAt,
		UpdatedAt:            r.UpdatedAt,
	}
}

func nullIfEmpty(s string) *string {
	t := strings.TrimSpace(s)
	if t == "" {
		return nil
	}
	return &t
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Service) getRegistrantDocTypes(ctx context.Context) []dto.DocTypeItem {
	s.docTypesMu.Lock()
	if len(s.docTypesCache) > 0 && s.now().Sub(s.docTypesCachedAt) < 15*time.Minute {
		out := append([]dto.DocTypeItem(nil), s.docTypesCache...)
		s.docTypesMu.Unlock()
		return out
	}
	s.docTypesMu.Unlock()

	raw, err := s.registrar.ListDocTypes(ctx)
	var items []dto.DocTypeItem
	if err == nil {
		for _, dt := range raw {
			if dt.AppliesTo != "" && !strings.EqualFold(dt.AppliesTo, "registrant") && len(dt.RequiredFor) == 0 {
				continue
			}
			if len(dt.RequiredFor) == 0 {
				continue
			}
			reqFor := make([]string, 0, len(dt.RequiredFor))
			for _, t := range dt.RequiredFor {
				if norm := domain.NormalizeTLD(t); norm != "" {
					reqFor = append(reqFor, norm)
				}
			}
			maxMB := dt.MaxSizeMB
			if maxMB <= 0 {
				maxMB = 10
			}
			items = append(items, dto.DocTypeItem{
				Code:        strings.ToUpper(strings.TrimSpace(dt.Code)),
				Label:       strings.TrimSpace(dt.Label),
				Category:    strings.TrimSpace(dt.Category),
				RequiredFor: reqFor,
				MaxSizeMB:   maxMB,
			})
		}
	}
	if len(items) == 0 {
		items = defaultRegistrantDocTypes()
	}

	s.docTypesMu.Lock()
	s.docTypesCache = append([]dto.DocTypeItem(nil), items...)
	s.docTypesCachedAt = s.now()
	s.docTypesMu.Unlock()
	return items
}

func defaultRegistrantDocTypes() []dto.DocTypeItem {
	return []dto.DocTypeItem{
		{Code: "IDENTITAS_REGISTRANT", Label: "Identitas Registrant (KTP/Paspor)", Category: "identity", RequiredFor: []string{".co.id", ".ac.id", ".sch.id", ".or.id"}, MaxSizeMB: 10},
		{Code: "NIB_CO_ID", Label: "NIB .CO.ID", Category: "legal", RequiredFor: []string{".co.id"}, MaxSizeMB: 10},
		{Code: "SK_OR_ID", Label: "SK Organisasi", Category: "legal", RequiredFor: []string{".or.id"}, MaxSizeMB: 10},
		{Code: "NPSN", Label: "Surat Keterangan Sekolah / NPSN", Category: "endorsement", RequiredFor: []string{".sch.id"}, MaxSizeMB: 10},
		{Code: "SK_AC_ID", Label: "SK Akreditasi Universitas", Category: "endorsement", RequiredFor: []string{".ac.id"}, MaxSizeMB: 10},
	}
}

func docTypesForTLD(all []dto.DocTypeItem, tld string) []dto.DocTypeItem {
	norm := domain.NormalizeTLD(tld)
	var out []dto.DocTypeItem
	for _, dt := range all {
		for _, r := range dt.RequiredFor {
			if domain.NormalizeTLD(r) == norm {
				out = append(out, dt)
				break
			}
		}
	}
	return out
}

func detectAllowedDocumentMIME(data []byte) string {
	sniffLen := len(data)
	if sniffLen > 512 {
		sniffLen = 512
	}
	detected := http.DetectContentType(data[:sniffLen])
	switch detected {
	case "application/pdf", "image/jpeg", "image/png":
		return detected
	default:
		return ""
	}
}

func sanitizeUploadFilename(raw, mimeType string) string {
	base := filepath.Base(strings.TrimSpace(raw))
	base = strings.ReplaceAll(base, " ", "_")
	if base == "" || base == "." || base == "/" {
		switch mimeType {
		case "application/pdf":
			return "dokumen-kyc.pdf"
		case "image/png":
			return "dokumen-kyc.png"
		default:
			return "dokumen-kyc.jpg"
		}
	}
	if len(base) > 120 {
		ext := filepath.Ext(base)
		base = base[:120-len(ext)] + ext
	}
	return base
}

func normalizeKYCDocStatus(raw string) domain.KYCDocumentStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "approved":
		return domain.KYCDocApproved
	case "rejected":
		return domain.KYCDocRejected
	case "request_info", "info_requested":
		return domain.KYCDocRequestInfo
	case "superseded":
		return domain.KYCDocSuperseded
	default:
		return domain.KYCDocPendingVerification
	}
}

func firstNonEmptyString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func mapKYCDocumentResponse(d domain.KYCDocument) dto.KYCDocumentResponse {
	return dto.KYCDocumentResponse{
		ID:                 d.ID,
		RegistrationID:     d.RegistrationID,
		DomainName:         d.DomainName,
		DocType:            d.DocType,
		DocLabel:           d.DocLabel,
		Filename:           d.Filename,
		ContentType:        d.ContentType,
		SizeBytes:          d.SizeBytes,
		ProviderDocumentID: d.ProviderDocumentID,
		Status:             string(d.Status),
		RejectReason:       d.RejectReason,
		ReviewedAt:         d.ReviewedAt,
		CreatedAt:          d.CreatedAt,
		UpdatedAt:          d.UpdatedAt,
	}
}
