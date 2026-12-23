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
