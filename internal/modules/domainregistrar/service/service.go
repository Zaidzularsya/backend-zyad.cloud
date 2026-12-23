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
	"strings"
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
	attacher  CustomDomainAttacher
	cfg       Config
	logger    *slog.Logger
	now       func() time.Time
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

func (s *Service) ListTenantTLDs(ctx context.Context) ([]dto.TLDItem, error) {
	tlds, err := s.repo.ListTLDs(ctx, true)
	if err != nil {
		return nil, err
	}
	out := make([]dto.TLDItem, 0, len(tlds))
	for _, t := range tlds {
		if t.RequiresDocuments {
			continue
		}
		item := dto.TLDItem{
			TLD:               t.TLD,
			Enabled:           t.Enabled,
			RequiresDocuments: t.RequiresDocuments,
			MinSLDLength:      t.MinSLDLength,
			MinYears:          t.MinYears,
			MaxYears:          t.MaxYears,
			DisplayOrder:      t.DisplayOrder,
		}
		if t.CachedRegisterCostIDR != nil && *t.CachedRegisterCostIDR > 0 {
			_, sell := t.CalculateSellPrice(*t.CachedRegisterCostIDR)
			item.EstimatedSellPriceIDR = &sell
		}
		out = append(out, item)
	}
	return out, nil
}

func (s *Service) CheckDomains(ctx context.Context, req dto.CheckDomainsRequest) ([]dto.DomainCheckItem, error) {
	tlds, err := s.repo.ListTLDs(ctx, true)
	if err != nil {
		return nil, err
	}
	tldMap := make(map[string]domain.TLDConfig, len(tlds))
	knownTLDs := make([]string, 0, len(tlds))
	for _, t := range tlds {
		if t.RequiresDocuments {
			continue
		}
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

		if !r.Available {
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
	if !cfg.Enabled || cfg.RequiresDocuments {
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
	case "domain.activated", "domain.renewed", "domain.restored":
		if domainName != "" {
			procErr = s.repo.UpdateRegistrationLifecycle(ctx, domainName, domain.RegActive, expiresAt)
			if procErr == nil && s.attacher != nil && eventType == "domain.activated" {
				if reg, err := s.repo.FindRegistrationByDomain(ctx, domainName); err == nil && reg.OrganizationDomainID == nil {
					if id, err := s.attacher.AttachProvisionedDomain(ctx, reg.OrganizationID, reg.DomainName, ""); err == nil && id != "" {
						reg.OrganizationDomainID = &id
						reg.Status = domain.RegActive
						_, _ = s.repo.UpsertRegistration(ctx, reg)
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
		if *req.Enabled && cfg.RequiresDocuments {
			return dto.TLDItem{}, coreerrors.New("TLD_REQUIRES_DOCS", "TLD berdokumen KYC baru didukung pada Fase 2.", http.StatusUnprocessableEntity)
		}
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
	tlds, err := s.repo.ListTLDs(ctx, false)
	if err != nil {
		return 0, err
	}
	synced := 0
	now := s.now()
	for _, t := range tlds {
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
