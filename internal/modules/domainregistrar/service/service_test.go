package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"testing"
	"time"

	"zyad.cloud/internal/modules/domainregistrar/domain"
	"zyad.cloud/internal/modules/domainregistrar/dto"
	"zyad.cloud/internal/modules/domainregistrar/repository"
	"zyad.cloud/internal/platform/cloudflaredns"
	"zyad.cloud/internal/platform/idcloudhost"
)

type memRepo struct {
	mu       sync.Mutex
	tlds     map[string]domain.TLDConfig
	profiles map[string]domain.RegistrantProfile
	regs     map[string]domain.DomainRegistration
	orders   map[string]domain.DomainOrder
	kycDocs  map[string]domain.KYCDocument
	webhooks map[string]domain.WebhookEvent
}

func newMemRepo() *memRepo {
	return &memRepo{
		tlds: map[string]domain.TLDConfig{
			".com":   {TLD: ".com", Enabled: true, MinSLDLength: 3, MinYears: 1, MaxYears: 5, MarkupType: domain.MarkupTypeFlat, MarkupValue: 25000, RoundingUnit: 1000, DisplayOrder: 10},
			".id":    {TLD: ".id", Enabled: true, MinSLDLength: 5, MinYears: 1, MaxYears: 5, MarkupType: domain.MarkupTypeFlat, MarkupValue: 30000, RoundingUnit: 1000, DisplayOrder: 20},
			".my.id": {TLD: ".my.id", Enabled: true, MinSLDLength: 3, MinYears: 1, MaxYears: 5, MarkupType: domain.MarkupTypeFlat, MarkupValue: 15000, RoundingUnit: 1000, DisplayOrder: 30},
			".co.id": {TLD: ".co.id", Enabled: false, RequiresDocuments: true, MinSLDLength: 3, MinYears: 1, MaxYears: 5, MarkupType: domain.MarkupTypeFlat, MarkupValue: 35000, RoundingUnit: 1000, DisplayOrder: 80},
		},
		profiles: make(map[string]domain.RegistrantProfile),
		regs:     make(map[string]domain.DomainRegistration),
		orders:   make(map[string]domain.DomainOrder),
		kycDocs:  make(map[string]domain.KYCDocument),
		webhooks: make(map[string]domain.WebhookEvent),
	}
}

func (m *memRepo) ListTLDs(_ context.Context, enabledOnly bool) ([]domain.TLDConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.TLDConfig
	for _, t := range m.tlds {
		if enabledOnly && !t.Enabled {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

func (m *memRepo) FindTLD(_ context.Context, tld string) (domain.TLDConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tlds[domain.NormalizeTLD(tld)]
	if !ok {
		return domain.TLDConfig{}, repository.ErrNotFound
	}
	return t, nil
}

func (m *memRepo) UpsertDiscoveredTLD(_ context.Context, cfg domain.TLDConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := domain.NormalizeTLD(cfg.TLD)
	if existing, ok := m.tlds[key]; ok {
		existing.RequiresDocuments = cfg.RequiresDocuments
		existing.MinYears = cfg.MinYears
		existing.MaxYears = cfg.MaxYears
		m.tlds[key] = existing
		return nil
	}
	cfg.TLD = key
	m.tlds[key] = cfg
	return nil
}

func (m *memRepo) DisableUnsupportedTLDs(_ context.Context, supportedTLDs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sup := make(map[string]bool, len(supportedTLDs))
	for _, t := range supportedTLDs {
		sup[domain.NormalizeTLD(t)] = true
	}
	for k, v := range m.tlds {
		if !sup[k] {
			v.Enabled = false
			m.tlds[k] = v
		}
	}
	return nil
}

func (m *memRepo) UpdateTLD(_ context.Context, cfg domain.TLDConfig) (domain.TLDConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := domain.NormalizeTLD(cfg.TLD)
	if _, ok := m.tlds[key]; !ok {
		return domain.TLDConfig{}, repository.ErrNotFound
	}
	m.tlds[key] = cfg
	return cfg, nil
}

func (m *memRepo) UpdateTLDCachedCosts(_ context.Context, tld string, reg, ren *int64, syncedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := domain.NormalizeTLD(tld)
	t, ok := m.tlds[key]
	if !ok {
		return nil
	}
	if reg != nil {
		t.CachedRegisterCostIDR = reg
	}
	if ren != nil {
		t.CachedRenewCostIDR = ren
	}
	t.CostSyncedAt = &syncedAt
	m.tlds[key] = t
	return nil
}

func (m *memRepo) ListRegistrantProfiles(_ context.Context, orgID string) ([]domain.RegistrantProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.RegistrantProfile
	for _, p := range m.profiles {
		if p.OrganizationID == orgID {
			out = append(out, p)
		}
	}
	return out, nil
}

func (m *memRepo) FindRegistrantProfile(_ context.Context, orgID, id string) (domain.RegistrantProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.profiles[id]
	if !ok || p.OrganizationID != orgID {
		return domain.RegistrantProfile{}, repository.ErrNotFound
	}
	return p, nil
}

func (m *memRepo) CreateRegistrantProfile(_ context.Context, p domain.RegistrantProfile) (domain.RegistrantProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p.ID = "prof-" + randomHex(8)
	m.profiles[p.ID] = p
	return p, nil
}

func (m *memRepo) UpdateRegistrantHandle(_ context.Context, orgID, id, handleID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.profiles[id]
	if ok && p.OrganizationID == orgID {
		p.ProviderHandleID = handleID
		m.profiles[id] = p
	}
	return nil
}

func (m *memRepo) ListRegistrations(_ context.Context, orgID string) ([]domain.DomainRegistration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.DomainRegistration
	for _, r := range m.regs {
		if r.OrganizationID == orgID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memRepo) FindRegistration(_ context.Context, orgID, id string) (domain.DomainRegistration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.regs[id]
	if !ok || r.OrganizationID != orgID {
		return domain.DomainRegistration{}, repository.ErrNotFound
	}
	return r, nil
}

func (m *memRepo) FindRegistrationByDomain(_ context.Context, domainName string) (domain.DomainRegistration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.regs {
		if r.DomainName == domainName {
			return r, nil
		}
	}
	return domain.DomainRegistration{}, repository.ErrNotFound
}

func (m *memRepo) UpsertRegistration(_ context.Context, reg domain.DomainRegistration) (domain.DomainRegistration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if reg.ID == "" {
		reg.ID = "reg-" + randomHex(8)
	}
	m.regs[reg.ID] = reg
	return reg, nil
}

func (m *memRepo) UpdateRegistrationDNS(_ context.Context, orgID, id, dnsMode, cfZoneID string, nameservers []string) (domain.DomainRegistration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.regs[id]
	if !ok || r.OrganizationID != orgID {
		return domain.DomainRegistration{}, repository.ErrNotFound
	}
	r.DNSMode = dnsMode
	if cfZoneID != "" {
		r.CloudflareZoneID = cfZoneID
	}
	r.Nameservers = nameservers
	m.regs[id] = r
	return r, nil
}

func (m *memRepo) UpdateRegistrationLifecycle(_ context.Context, domainName string, status domain.RegistrationStatus, expiresAt *time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, r := range m.regs {
		if r.DomainName == domainName {
			r.Status = status
			if expiresAt != nil {
				r.ExpiresAt = expiresAt
			}
			m.regs[id] = r
		}
	}
	return nil
}

func (m *memRepo) CreateOrder(_ context.Context, o domain.DomainOrder) (domain.DomainOrder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o.ID = "ord-" + randomHex(8)
	m.orders[o.ID] = o
	return o, nil
}

func (m *memRepo) SetOrderInvoice(_ context.Context, orgID, orderID, invoiceID, paymentURL string) (domain.DomainOrder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.orders[orderID]
	if !ok || o.OrganizationID != orgID {
		return domain.DomainOrder{}, repository.ErrNotFound
	}
	o.ReceivableInvoiceID = &invoiceID
	o.PaymentURL = paymentURL
	m.orders[orderID] = o
	return o, nil
}

func (m *memRepo) ListOrdersByOrg(_ context.Context, orgID string, _, _ int) ([]domain.DomainOrder, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.DomainOrder
	for _, o := range m.orders {
		if o.OrganizationID == orgID {
			out = append(out, o)
		}
	}
	return out, int64(len(out)), nil
}

func (m *memRepo) FindOrderByOrg(_ context.Context, orgID, orderID string) (domain.DomainOrder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.orders[orderID]
	if !ok || o.OrganizationID != orgID {
		return domain.DomainOrder{}, repository.ErrNotFound
	}
	return o, nil
}

func (m *memRepo) FindOrderByID(_ context.Context, orderID string) (domain.DomainOrder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.orders[orderID]
	if !ok {
		return domain.DomainOrder{}, repository.ErrNotFound
	}
	return o, nil
}

func (m *memRepo) FindOrderByInvoiceID(_ context.Context, invoiceID string) (domain.DomainOrder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range m.orders {
		if o.ReceivableInvoiceID != nil && *o.ReceivableInvoiceID == invoiceID {
			return o, nil
		}
	}
	return domain.DomainOrder{}, repository.ErrNotFound
}

func (m *memRepo) FindLatestRegisterOrderByDomain(_ context.Context, orgID, domainName string) (domain.DomainOrder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range m.orders {
		if o.OrganizationID == orgID && o.DomainName == domainName && o.Action == domain.OrderActionRegister {
			return o, nil
		}
	}
	return domain.DomainOrder{}, repository.ErrNotFound
}

func (m *memRepo) UpdatePendingDocsOrderStatusByDomain(_ context.Context, domainName string, status domain.OrderStatus, lastErr string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, o := range m.orders {
		if o.DomainName == domainName && o.Status == domain.OrderPendingDocs {
			o.Status = status
			if lastErr != "" {
				o.LastError = lastErr
			}
			m.orders[id] = o
		}
	}
	return nil
}

func (m *memRepo) MarkOrderPaid(_ context.Context, orderID string, paidAt time.Time) (domain.DomainOrder, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.orders[orderID]
	if !ok {
		return domain.DomainOrder{}, false, repository.ErrNotFound
	}
	if o.Status != domain.OrderPendingPayment {
		return o, false, nil
	}
	o.Status = domain.OrderPaid
	o.PaidAt = &paidAt
	m.orders[orderID] = o
	return o, true, nil
}

func (m *memRepo) ClaimOrderForProvisioning(_ context.Context, orderID string) (domain.DomainOrder, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.orders[orderID]
	if !ok {
		return domain.DomainOrder{}, false, nil
	}
	if o.Status != domain.OrderPaid && o.Status != domain.OrderAwaitingBalance && o.Status != domain.OrderProvisioningFailed {
		return domain.DomainOrder{}, false, nil
	}
	o.Status = domain.OrderProvisioning
	o.Attempts++
	m.orders[orderID] = o
	return o, true, nil
}

func (m *memRepo) ListProvisionableOrderIDs(_ context.Context, _ int) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for _, o := range m.orders {
		if o.Status == domain.OrderPaid || o.Status == domain.OrderAwaitingBalance {
			ids = append(ids, o.ID)
		}
	}
	return ids, nil
}

func (m *memRepo) ListAwaitingBalanceOrderIDs(_ context.Context, _ int) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for _, o := range m.orders {
		if o.Status == domain.OrderAwaitingBalance {
			ids = append(ids, o.ID)
		}
	}
	return ids, nil
}

func (m *memRepo) UpdateOrderOutcome(_ context.Context, orderID string, status domain.OrderStatus, regID *string, providerOrderID string, chargedIDR int64, lastErr string, nextRetry *time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	o := m.orders[orderID]
	o.Status = status
	if regID != nil {
		o.RegistrationID = regID
	}
	if providerOrderID != "" {
		o.ProviderOrderID = providerOrderID
	}
	if chargedIDR > 0 {
		o.ProviderChargedIDR = chargedIDR
	}
	o.LastError = lastErr
	o.NextRetryAt = nextRetry
	m.orders[orderID] = o
	return nil
}

func (m *memRepo) CancelOrderAtomic(_ context.Context, orderID string, allowedStatuses []domain.OrderStatus, newStatus domain.OrderStatus, note string) (domain.DomainOrder, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.orders[orderID]
	if !ok || o.ProviderOrderID != "" {
		return domain.DomainOrder{}, false, nil
	}
	allowed := false
	for _, st := range allowedStatuses {
		if o.Status == st {
			allowed = true
			break
		}
	}
	if !allowed {
		return domain.DomainOrder{}, false, nil
	}
	o.Status = newStatus
	o.LastError = note
	o.NextRetryAt = nil
	m.orders[orderID] = o
	return o, true, nil
}

func (m *memRepo) PlatformCounts(_ context.Context) (repository.PlatformCounts, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var c repository.PlatformCounts
	for _, o := range m.orders {
		switch o.Status {
		case domain.OrderAwaitingBalance:
			c.AwaitingBalance++
		case domain.OrderProvisioningFailed:
			c.ProvisioningFailed++
		case domain.OrderPendingPayment:
			c.PendingPayment++
		}
	}
	for _, r := range m.regs {
		if r.Status == domain.RegActive || r.Status == domain.RegExpiringSoon {
			c.ActiveRegistrations++
		}
	}
	return c, nil
}

func (m *memRepo) PlatformListOrders(_ context.Context, filter repository.PlatformOrderFilter) ([]repository.PlatformOrderRow, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []repository.PlatformOrderRow
	for _, o := range m.orders {
		if filter.Status != "" && string(o.Status) != filter.Status {
			continue
		}
		out = append(out, repository.PlatformOrderRow{Order: o, OrganizationName: "PT Demo"})
	}
	return out, int64(len(out)), nil
}

func (m *memRepo) ListKYCDocumentsByRegistration(_ context.Context, orgID, registrationID string) ([]domain.KYCDocument, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.KYCDocument
	for _, d := range m.kycDocs {
		if d.OrganizationID == orgID && d.RegistrationID == registrationID {
			out = append(out, d)
		}
	}
	return out, nil
}

func (m *memRepo) CreateKYCDocument(_ context.Context, doc domain.KYCDocument) (domain.KYCDocument, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	doc.ID = "kyc-" + randomHex(8)
	doc.CreatedAt = time.Now().UTC()
	doc.UpdatedAt = doc.CreatedAt
	m.kycDocs[doc.ID] = doc
	return doc, nil
}

func (m *memRepo) SupersedePendingKYCDocuments(_ context.Context, orgID, registrationID, docType string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, d := range m.kycDocs {
		if d.OrganizationID == orgID && d.RegistrationID == registrationID && d.DocType == docType &&
			(d.Status == domain.KYCDocPendingVerification || d.Status == domain.KYCDocRequestInfo || d.Status == domain.KYCDocRejected) {
			d.Status = domain.KYCDocSuperseded
			m.kycDocs[id] = d
		}
	}
	return nil
}

func (m *memRepo) UpdateKYCDocumentStatusByProviderID(_ context.Context, providerDocID string, status domain.KYCDocumentStatus, reason string, reviewedAt *time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, d := range m.kycDocs {
		if providerDocID != "" && d.ProviderDocumentID == providerDocID {
			d.Status = status
			if status == domain.KYCDocApproved {
				d.RejectReason = ""
			} else if reason != "" {
				d.RejectReason = reason
			}
			d.ReviewedAt = reviewedAt
			m.kycDocs[id] = d
			return true, nil
		}
	}
	return false, nil
}

func (m *memRepo) UpdateKYCDocumentStatusByDomainAndType(_ context.Context, domainName, docType string, status domain.KYCDocumentStatus, reason string, reviewedAt *time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, d := range m.kycDocs {
		if d.DomainName == domainName && d.DocType == docType && d.Status != domain.KYCDocSuperseded {
			d.Status = status
			if status == domain.KYCDocApproved {
				d.RejectReason = ""
			} else if reason != "" {
				d.RejectReason = reason
			}
			d.ReviewedAt = reviewedAt
			m.kycDocs[id] = d
		}
	}
	return nil
}

func (m *memRepo) InsertWebhookEventIfNew(_ context.Context, ev domain.WebhookEvent) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := ev.Provider + ":" + ev.WebhookEventID
	if _, exists := m.webhooks[key]; exists {
		return false, nil
	}
	m.webhooks[key] = ev
	return true, nil
}

func (m *memRepo) UpdateWebhookEventStatus(_ context.Context, provider, webhookEventID, status, errMsg string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := provider + ":" + webhookEventID
	ev := m.webhooks[key]
	ev.Status = status
	ev.ErrorMessage = errMsg
	m.webhooks[key] = ev
	return nil
}

type fakeInvoiceIssuer struct {
	seq int
}

func (f *fakeInvoiceIssuer) IssueInvoice(_ context.Context, req InvoiceRequest, _ string) (IssuedInvoice, error) {
	f.seq++
	id := fmt.Sprintf("inv-%d", f.seq)
	return IssuedInvoice{InvoiceID: id, PaymentURL: "https://zyad.test/i/" + id}, nil
}

type fakeAttacher struct {
	attached []string
}

func (f *fakeAttacher) AttachProvisionedDomain(_ context.Context, _, host, _ string) (string, error) {
	f.attached = append(f.attached, host)
	return "org-dom-" + host, nil
}

func TestFullDomainPurchaseProvisionAndFallback(t *testing.T) {
	ctx := context.Background()
	repo := newMemRepo()
	regMock := idcloudhost.NewMockClient(1000000)
	dnsMock := cloudflaredns.NewMockClient()
	inv := &fakeInvoiceIssuer{}
	att := &fakeAttacher{}

	svc := New(repo, regMock, dnsMock, inv, att, Config{
		Driver:             "mock",
		DNSDriver:          "mock",
		WebhookSecret:      "whsec_test",
		MinBalanceAlertIDR: 500000,
		AutoDNSTargetIPv4:  "203.0.113.10",
	}, nil)

	// 1. Check availability
	checks, err := svc.CheckDomains(ctx, dto.CheckDomainsRequest{Query: "usahabaru"})
	if err != nil || len(checks) != 3 {
		t.Fatalf("expected 3 enabled TLD checks, got %d err=%v", len(checks), err)
	}
	for _, c := range checks {
		if !c.Available || !c.Purchasable || c.SellPriceIDR <= 0 {
			t.Fatalf("expected purchasable domain, got %+v", c)
		}
	}

	// 2. Create register order
	order, err := svc.CreateRegisterOrder(ctx, "org-1", "user-1", dto.CreateRegisterOrderRequest{
		DomainName:            "usahabaru.id",
		PeriodYears:           1,
		AcceptedNonRefundable: true,
		RegistrantProfile: &dto.UpsertRegistrantProfileRequest{
			ContactType:      "organization",
			Name:             "Budi Santoso",
			OrganizationName: "PT Usaha Baru",
			Email:            "budi@usahabaru.id",
			Phone:            "+628123456789",
			Street:           "Jl. Merdeka 10",
			City:             "Jakarta",
			PostalCode:       "10110",
		},
	})
	if err != nil {
		t.Fatalf("CreateRegisterOrder error: %v", err)
	}
	if order.Status != string(domain.OrderPendingPayment) || order.ReceivableInvoiceID == nil || order.PaymentURL == "" {
		t.Fatalf("unexpected order: %+v", order)
	}

	// 3. Simulate DOKU InvoicePaid -> auto DNS + IDCloudHost register + attach organization_domains
	if err := svc.HandleInvoicePaid(ctx, *order.ReceivableInvoiceID); err != nil {
		t.Fatalf("HandleInvoicePaid error: %v", err)
	}
	updated, _ := repo.FindOrderByID(ctx, order.ID)
	if updated.Status != domain.OrderCompleted || updated.RegistrationID == nil {
		t.Fatalf("expected completed order, got %+v", updated)
	}
	if len(att.attached) != 1 || att.attached[0] != "usahabaru.id" {
		t.Fatalf("expected usahabaru.id attached to organization_domains, got %+v", att.attached)
	}

	// Verify Cloudflare A records created for apex & www
	regs, _ := svc.ListRegistrations(ctx, "org-1")
	if len(regs) != 1 || regs[0].DomainName != "usahabaru.id" || regs[0].Status != "active" {
		t.Fatalf("unexpected registrations: %+v", regs)
	}
	recMap := dnsMock.Records("mock-zone-usahabaru-id")
	if recMap["usahabaru.id"] != "203.0.113.10" || recMap["www.usahabaru.id"] != "203.0.113.10" {
		t.Fatalf("expected apex and www A records, got %+v", recMap)
	}

	// 4. Simulate low balance -> awaiting_balance -> topup -> PlatformRetryOrder -> completed
	regMock.SetBalance(10000)
	order2, err := svc.CreateRegisterOrder(ctx, "org-1", "user-1", dto.CreateRegisterOrderRequest{
		DomainName:            "kedua.com",
		PeriodYears:           1,
		AcceptedNonRefundable: true,
		RegistrantProfileID:   regs[0].ID, // intentionally wrong id first? use existing profile below
	})
	if err == nil {
		t.Fatalf("expected registrant not found for wrong profile id, got %+v", order2)
	}
	profiles, _ := svc.ListRegistrantProfiles(ctx, "org-1")
	order2, err = svc.CreateRegisterOrder(ctx, "org-1", "user-1", dto.CreateRegisterOrderRequest{
		DomainName:            "kedua.com",
		PeriodYears:           1,
		AcceptedNonRefundable: true,
		RegistrantProfileID:   profiles[0].ID,
	})
	if err != nil {
		t.Fatalf("order2 error: %v", err)
	}
	if err := svc.HandleInvoicePaid(ctx, *order2.ReceivableInvoiceID); err != nil {
		t.Fatalf("HandleInvoicePaid order2 error: %v", err)
	}
	o2After, _ := repo.FindOrderByID(ctx, order2.ID)
	if o2After.Status != domain.OrderAwaitingBalance {
		t.Fatalf("expected awaiting_balance, got %s", o2After.Status)
	}

	// Top up balance & retry via platform admin
	regMock.SetBalance(2000000)
	retried, err := svc.PlatformRetryOrder(ctx, order2.ID)
	if err != nil || retried.Status != string(domain.OrderCompleted) {
		t.Fatalf("expected completed after retry, got %+v err=%v", retried, err)
	}

	// 5. Auth code + webhook deduplication
	authResp, err := svc.GetAuthCode(ctx, "org-1", regs[0].ID)
	if err != nil || authResp.AuthCode == "" {
		t.Fatalf("expected auth code, got %+v err=%v", authResp, err)
	}

	body := []byte(`{"domain":"usahabaru.id","status":"expired"}`)
	mac := hmac.New(sha256.New, []byte("whsec_test"))
	mac.Write(body)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if err := svc.HandleWebhook(ctx, body, "domain.expired", "evt-1", sig, ""); err != nil {
		t.Fatalf("HandleWebhook error: %v", err)
	}
	regAfterWH, _ := repo.FindRegistrationByDomain(ctx, "usahabaru.id")
	if regAfterWH.Status != domain.RegExpired {
		t.Fatalf("expected expired status after webhook, got %s", regAfterWH.Status)
	}
	// Duplicate delivery is ignored safely
	if err := svc.HandleWebhook(ctx, body, "domain.expired", "evt-1", sig, ""); err != nil {
		t.Fatalf("duplicate webhook should succeed silently, got %v", err)
	}
}

func TestPlatformSyncTLDCostsAutoDiscoveryAndFiltering(t *testing.T) {
	ctx := context.Background()
	repo := newMemRepo()
	// Seed unsupported legacy TLD (.cloud) as enabled to verify auto-disable.
	repo.tlds[".cloud"] = domain.TLDConfig{
		TLD: ".cloud", Enabled: true, MinSLDLength: 3, MinYears: 1, MaxYears: 5,
		MarkupType: domain.MarkupTypeFlat, MarkupValue: 25000, RoundingUnit: 1000, DisplayOrder: 60,
	}

	regMock := idcloudhost.NewMockClient(1000000)
	svc := New(repo, regMock, cloudflaredns.NewMockClient(), nil, nil, Config{Driver: "mock", DNSDriver: "mock"}, nil)

	synced, err := svc.PlatformSyncTLDCosts(ctx)
	if err != nil {
		t.Fatalf("PlatformSyncTLDCosts error: %v", err)
	}
	if synced < 12 {
		t.Fatalf("expected at least 12 synced TLDs, got %d", synced)
	}

	cloudCfg, err := repo.FindTLD(ctx, ".cloud")
	if err != nil || cloudCfg.Enabled {
		t.Fatalf("expected unsupported .cloud to be auto-disabled, got %+v err=%v", cloudCfg, err)
	}

	webID, err := repo.FindTLD(ctx, ".web.id")
	if err != nil || !webID.Enabled || webID.RequiresDocuments || webID.CachedRegisterCostIDR == nil {
		t.Fatalf("expected .web.id auto-discovered, enabled, with cached cost, got %+v err=%v", webID, err)
	}

	acID, err := repo.FindTLD(ctx, ".ac.id")
	if err != nil || acID.Enabled || !acID.RequiresDocuments {
		t.Fatalf("expected .ac.id auto-discovered as requires_documents=true and enabled=false, got %+v err=%v", acID, err)
	}

	// Verify tenant CheckDomains returns all 13 instant TLDs (including .net.id) and never includes .cloud
	checks, err := svc.CheckDomains(ctx, dto.CheckDomainsRequest{Query: "rukoandalan"})
	if err != nil {
		t.Fatalf("CheckDomains error: %v", err)
	}
	if len(checks) != 13 {
		t.Fatalf("expected 13 instant TLD results, got %d", len(checks))
	}
	for _, c := range checks {
		if c.TLD == ".cloud" || c.RequiresDocs {
			t.Fatalf("unexpected TLD in tenant check results: %+v", c)
		}
	}
}

func TestPhase2KYCPANDIFullLifecycle(t *testing.T) {
	ctx := context.Background()
	repo := newMemRepo()
	regMock := idcloudhost.NewMockClient(2000000)
	dnsMock := cloudflaredns.NewMockClient()
	inv := &fakeInvoiceIssuer{}
	att := &fakeAttacher{}

	svc := New(repo, regMock, dnsMock, inv, att, Config{
		Driver:            "mock",
		DNSDriver:         "mock",
		WebhookSecret:     "whsec_kyc",
		AutoDNSTargetIPv4: "203.0.113.10",
	}, nil)

	// 1. Platform admin enables .co.id (KYC TLD)
	enableTrue := true
	updatedTLD, err := svc.PlatformUpdateTLD(ctx, "admin-1", ".co.id", dto.UpdateTLDConfigRequest{Enabled: &enableTrue})
	if err != nil || !updatedTLD.Enabled || !updatedTLD.RequiresDocuments {
		t.Fatalf("expected .co.id enabled with requires_documents=true, got %+v err=%v", updatedTLD, err)
	}

	// 2. Tenant checks .co.id availability and receives required_doc_types
	checks, err := svc.CheckDomains(ctx, dto.CheckDomainsRequest{Names: []string{"usahacoid.co.id"}})
	if err != nil || len(checks) != 1 || !checks[0].Purchasable || !checks[0].RequiresDocs || len(checks[0].RequiredDocTypes) < 2 {
		t.Fatalf("expected purchasable .co.id with required doc types, got %+v err=%v", checks, err)
	}

	// 3. Create order & simulate payment -> enters pending_docs (not yet attached to organization_domains)
	order, err := svc.CreateRegisterOrder(ctx, "org-kyc", "user-1", dto.CreateRegisterOrderRequest{
		DomainName:            "usahacoid.co.id",
		PeriodYears:           1,
		AcceptedNonRefundable: true,
		RegistrantProfile: &dto.UpsertRegistrantProfileRequest{
			ContactType:      "organization",
			Name:             "Siti Aminah",
			OrganizationName: "PT Usaha CoId",
			Email:            "siti@usahacoid.co.id",
			Phone:            "+628111222333",
			Street:           "Jl. Sudirman 1",
			City:             "Jakarta",
			PostalCode:       "10220",
		},
	})
	if err != nil {
		t.Fatalf("CreateRegisterOrder .co.id error: %v", err)
	}
	if err := svc.HandleInvoicePaid(ctx, *order.ReceivableInvoiceID); err != nil {
		t.Fatalf("HandleInvoicePaid .co.id error: %v", err)
	}

	ordAfterPay, _ := repo.FindOrderByID(ctx, order.ID)
	if ordAfterPay.Status != domain.OrderPendingDocs || ordAfterPay.RegistrationID == nil {
		t.Fatalf("expected pending_docs order with registration, got %+v", ordAfterPay)
	}
	if len(att.attached) != 0 {
		t.Fatalf("expected domain NOT attached before KYC approval, got %+v", att.attached)
	}

	regID := *ordAfterPay.RegistrationID

	// 4. Reject invalid file content (plain text spoofed as pdf)
	if _, err := svc.UploadRegistrationDocument(ctx, "org-kyc", "user-1", regID, "NIB_CO_ID", "fake.pdf", []byte("plain text not pdf")); err == nil {
		t.Fatalf("expected invalid MIME error for plain text")
	}

	// 5. Upload valid PDF for IDENTITAS_REGISTRANT and NIB_CO_ID
	pdfBytes := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n")
	doc1, err := svc.UploadRegistrationDocument(ctx, "org-kyc", "user-1", regID, "IDENTITAS_REGISTRANT", "ktp.pdf", pdfBytes)
	if err != nil || doc1.Status != "pending_verification" || doc1.ProviderDocumentID == "" {
		t.Fatalf("upload IDENTITAS_REGISTRANT failed: %+v err=%v", doc1, err)
	}
	doc2, err := svc.UploadRegistrationDocument(ctx, "org-kyc", "user-1", regID, "NIB_CO_ID", "nib.pdf", pdfBytes)
	if err != nil || doc2.Status != "pending_verification" {
		t.Fatalf("upload NIB_CO_ID failed: %+v err=%v", doc2, err)
	}

	sign := func(raw []byte) string {
		mac := hmac.New(sha256.New, []byte("whsec_kyc"))
		mac.Write(raw)
		return "sha256=" + hex.EncodeToString(mac.Sum(nil))
	}

	// 6. Webhook document.info_requested on NIB -> re-upload supersedes old doc
	infoBody := []byte(fmt.Sprintf(`{"document_id":%q,"domain":"usahacoid.co.id","doc_type":"NIB_CO_ID","reject_reason":"Halaman NIB buram"}`, doc2.ProviderDocumentID))
	if err := svc.HandleWebhook(ctx, infoBody, "document.info_requested", "evt-info-1", sign(infoBody), ""); err != nil {
		t.Fatalf("document.info_requested webhook failed: %v", err)
	}
	docList, err := svc.ListRegistrationDocuments(ctx, "org-kyc", regID, false)
	if err != nil || len(docList.Documents) != 2 {
		t.Fatalf("ListRegistrationDocuments failed: %+v err=%v", docList, err)
	}
	foundReqInfo := false
	for _, d := range docList.Documents {
		if d.ID == doc2.ID && d.Status == "request_info" && d.RejectReason == "Halaman NIB buram" {
			foundReqInfo = true
		}
	}
	if !foundReqInfo {
		t.Fatalf("expected doc2 in request_info with reason, got %+v", docList.Documents)
	}

	// Re-upload NIB -> old doc2 becomes superseded
	doc2New, err := svc.UploadRegistrationDocument(ctx, "org-kyc", "user-1", regID, "NIB_CO_ID", "nib-jelas.pdf", pdfBytes)
	if err != nil {
		t.Fatalf("re-upload NIB failed: %v", err)
	}

	// 7. Webhook document.approved + domain.activated -> completes order + attaches organization_domains!
	app1 := []byte(fmt.Sprintf(`{"document_id":%q,"domain":"usahacoid.co.id","doc_type":"IDENTITAS_REGISTRANT"}`, doc1.ProviderDocumentID))
	app2 := []byte(fmt.Sprintf(`{"document_id":%q,"domain":"usahacoid.co.id","doc_type":"NIB_CO_ID"}`, doc2New.ProviderDocumentID))
	actBody := []byte(`{"domain":"usahacoid.co.id","status":"active"}`)
	if err := svc.HandleWebhook(ctx, app1, "document.approved", "evt-app-1", sign(app1), ""); err != nil {
		t.Fatalf("approve doc1 failed: %v", err)
	}
	if err := svc.HandleWebhook(ctx, app2, "document.approved", "evt-app-2", sign(app2), ""); err != nil {
		t.Fatalf("approve doc2 failed: %v", err)
	}
	if err := svc.HandleWebhook(ctx, actBody, "domain.activated", "evt-act-1", sign(actBody), ""); err != nil {
		t.Fatalf("domain.activated failed: %v", err)
	}

	regFinal, _ := repo.FindRegistration(ctx, "org-kyc", regID)
	ordFinal, _ := repo.FindOrderByID(ctx, order.ID)
	if regFinal.Status != domain.RegActive || ordFinal.Status != domain.OrderCompleted {
		t.Fatalf("expected active registration & completed order, got reg=%s ord=%s", regFinal.Status, ordFinal.Status)
	}
	if len(att.attached) != 1 || att.attached[0] != "usahacoid.co.id" {
		t.Fatalf("expected usahacoid.co.id attached after domain.activated, got %+v", att.attached)
	}
}

type fakeBillingAdjuster struct {
	voided   []string
	credited []struct {
		orgID  string
		amount int64
		note   string
	}
	creditErr error
}

func (f *fakeBillingAdjuster) VoidInvoice(_ context.Context, invoiceID, _, _ string) error {
	f.voided = append(f.voided, invoiceID)
	return nil
}

func (f *fakeBillingAdjuster) CreditTenantBalance(_ context.Context, tenantOrgID string, amountIDR int64, note, _ string) (string, error) {
	if f.creditErr != nil {
		return "", f.creditErr
	}
	f.credited = append(f.credited, struct {
		orgID  string
		amount int64
		note   string
	}{orgID: tenantOrgID, amount: amountIDR, note: note})
	return "ledg-001", nil
}

func TestCancelAndRejectRefundOrderFlow(t *testing.T) {
	ctx := context.Background()
	repo := newMemRepo()
	regMock := idcloudhost.NewMockClient(0) // 0 balance -> triggers awaiting_balance
	inv := &fakeInvoiceIssuer{}
	adj := &fakeBillingAdjuster{}

	svc := New(repo, regMock, cloudflaredns.NewMockClient(), inv, &fakeAttacher{}, Config{
		Driver: "mock", DNSDriver: "mock",
	}, nil).WithBillingAdjuster(adj)

	profileReq := &dto.UpsertRegistrantProfileRequest{
		ContactType: "individual", Name: "Rina", Email: "rina@example.com",
		Phone: "+62812345678", Street: "Jl. Melati 1", City: "Bandung", PostalCode: "40111",
	}

	// 1. Tenant cancels unpaid pending_payment order -> cancelled + invoice voided
	o1, err := svc.CreateRegisterOrder(ctx, "org-a", "user-1", dto.CreateRegisterOrderRequest{
		DomainName: "bataluji.my.id", PeriodYears: 1, AcceptedNonRefundable: true, RegistrantProfile: profileReq,
	})
	if err != nil {
		t.Fatalf("CreateRegisterOrder o1 error: %v", err)
	}
	cancelled, err := svc.CancelTenantOrder(ctx, "org-a", "user-1", o1.ID, dto.TenantCancelOrderRequest{Reason: "Salah ketik nama"})
	if err != nil || cancelled.Status != string(domain.OrderCancelled) {
		t.Fatalf("expected cancelled order, got %+v err=%v", cancelled, err)
	}
	if len(adj.voided) != 1 || adj.voided[0] != *o1.ReceivableInvoiceID {
		t.Fatalf("expected unpaid invoice voided, got %+v", adj.voided)
	}

	// 2. Paid order stuck in awaiting_balance -> tenant CANNOT cancel directly; admin rejects & credits settlement balance
	o2, err := svc.CreateRegisterOrder(ctx, "org-a", "user-1", dto.CreateRegisterOrderRequest{
		DomainName: "tolakuji.my.id", PeriodYears: 1, AcceptedNonRefundable: true, RegistrantProfile: profileReq,
	})
	if err != nil {
		t.Fatalf("CreateRegisterOrder o2 error: %v", err)
	}
	if err := svc.HandleInvoicePaid(ctx, *o2.ReceivableInvoiceID); err != nil {
		t.Fatalf("HandleInvoicePaid o2 error: %v", err)
	}
	if _, err := svc.CancelTenantOrder(ctx, "org-a", "user-1", o2.ID, dto.TenantCancelOrderRequest{}); err == nil {
		t.Fatalf("expected error when tenant tries to cancel paid order")
	}

	rejected, err := svc.PlatformCancelOrder(ctx, "admin-1", o2.ID, dto.PlatformCancelOrderRequest{
		Reason:       "Pengajuan uji coba dibatalkan",
		RefundMethod: "settlement_balance",
	})
	if err != nil || rejected.Status != string(domain.OrderRefunded) {
		t.Fatalf("expected refunded order, got %+v err=%v", rejected, err)
	}
	if len(adj.credited) != 1 || adj.credited[0].orgID != "org-a" || adj.credited[0].amount != o2.SellPriceIDR {
		t.Fatalf("expected settlement balance credited for org-a %d, got %+v", o2.SellPriceIDR, adj.credited)
	}

	// Double reject must fail (no double credit!)
	if _, err := svc.PlatformCancelOrder(ctx, "admin-1", o2.ID, dto.PlatformCancelOrderRequest{
		Reason: "Coba tolak dua kali", RefundMethod: "settlement_balance",
	}); err == nil {
		t.Fatalf("expected error on duplicate reject")
	}
	if len(adj.credited) != 1 {
		t.Fatalf("expected exactly 1 settlement credit, got %d", len(adj.credited))
	}
}
