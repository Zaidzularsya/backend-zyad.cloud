package idcloudhost

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

// MockClient simulates IDCloudHost Reseller SRS API v1 in memory for local dev,
// staging before KYB/top-up, and automated tests.
type MockClient struct {
	mu           sync.Mutex
	balance      int64
	orderSeq     int64
	contacts     map[string]ContactResponse
	domains      map[string]DomainDetail
	idempotency  map[string]RegisterDomainResponse
	renewIdem    map[string]RenewDomainResponse
	basePrices   map[string]int64
	taxPct       float64
	now          func() time.Time
}

func NewMockClient(initialBalanceIDR int64) *MockClient {
	return &MockClient{
		balance:     initialBalanceIDR,
		contacts:    make(map[string]ContactResponse),
		domains:     make(map[string]DomainDetail),
		idempotency: make(map[string]RegisterDomainResponse),
		renewIdem:   make(map[string]RenewDomainResponse),
		basePrices: map[string]int64{
			".com":    185000,
			".net":    210000,
			".id":     200000,
			".my.id":  20000,
			".biz.id": 50000,
			".cloud":  160000,
			".online": 120000,
			".co.id":  280000,
			".or.id":  46000,
			".sch.id": 46000,
		},
		taxPct: 11.0,
		now:    func() time.Time { return time.Now().UTC() },
	}
}

func (m *MockClient) SetBalance(amount int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.balance = amount
}

func (m *MockClient) CheckAvailability(_ context.Context, names []string) ([]AvailabilityResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	results := make([]AvailabilityResult, 0, len(names))
	for _, raw := range names {
		name := strings.ToLower(strings.TrimSpace(raw))
		sld, tld, ok := splitDomain(name)
		if !ok {
			results = append(results, AvailabilityResult{
				Name:        name,
				Available:   false,
				Reason:      "unsupported_tld",
				Description: "Format atau TLD domain tidak didukung",
			})
			continue
		}
		base, supported := m.basePrices[tld]
		if !supported {
			results = append(results, AvailabilityResult{
				Name:        name,
				Available:   false,
				Reason:      "unsupported_tld",
				Description: "TLD belum dikonfigurasi",
			})
			continue
		}
		if _, exists := m.domains[name]; exists || strings.HasPrefix(sld, "taken") || sld == "google" || sld == "zyad" {
			results = append(results, AvailabilityResult{
				Name:        name,
				Available:   false,
				Registry:    mockRegistry(tld),
				Reason:      "registered_at_registry",
				Description: "Sudah terdaftar di registry",
			})
			continue
		}
		isPremium, isLength, effective := m.resolvePrice(sld, tld, base)
		tax := int64(math.Round(float64(effective) * m.taxPct / 100.0))
		source := "default"
		if isLength {
			source = "length"
		} else if isPremium {
			source = "premium"
		}
		results = append(results, AvailabilityResult{
			Name:          name,
			Available:     true,
			IsPremium:     isPremium,
			IsLengthBased: isLength,
			Registry:      mockRegistry(tld),
			Description:   fmt.Sprintf("Tersedia (mock) · pricing source: %s", source),
			Pricing: &AvailabilityPricing{
				Retail:     int64(math.Round(float64(effective) / 0.88)),
				Effective:  effective,
				Tax:        tax,
				GrandTotal: effective + tax,
				TaxPct:     m.taxPct,
				TaxLabel:   "PPN",
				Source:     source,
				Currency:   "IDR",
			},
		})
	}
	return results, nil
}

func (m *MockClient) GetPricingQuote(_ context.Context, domain string, years int, action string) (PricingQuote, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if years < 1 {
		years = 1
	}
	name := strings.ToLower(strings.TrimSpace(domain))
	sld, tld, ok := splitDomain(name)
	if !ok {
		return PricingQuote{}, &APIError{StatusCode: 404, Code: "tld_not_supported", Message: "unsupported domain"}
	}
	base, supported := m.basePrices[tld]
	if !supported {
		return PricingQuote{}, &APIError{StatusCode: 404, Code: "tld_not_supported", Message: "unsupported tld"}
	}
	isPremium, isLength, unit := m.resolvePrice(sld, tld, base)
	subtotal := unit * int64(years)
	tax := int64(math.Round(float64(subtotal) * m.taxPct / 100.0))
	source := "default"
	if isLength {
		source = "length"
	} else if isPremium {
		source = "premium"
	}
	return PricingQuote{
		Domain:        name,
		TLD:           tld,
		SLDLength:     len(sld),
		Action:        action,
		Years:         years,
		Tier:          "SILVER",
		Source:        source,
		IsPremium:     isPremium || isLength,
		UnitPriceIDR:  unit,
		TotalPriceIDR: subtotal,
		SubtotalIDR:   subtotal,
		TaxIDR:        tax,
		TaxPct:        m.taxPct,
		TaxLabel:      "PPN",
		TaxInclusive:  false,
		GrandTotalIDR: subtotal + tax,
		Currency:      "IDR",
		Active:        true,
	}, nil
}

func (m *MockClient) CreateContact(_ context.Context, req CreateContactRequest) (ContactResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	handle := strings.TrimSpace(req.HandleID)
	if handle == "" {
		handle = fmt.Sprintf("mock-%d", len(m.contacts)+1)
	}
	c := ContactResponse{
		HandleID:         handle,
		Type:             req.Type,
		Name:             req.Name,
		RegistryHandleID: "MOCK-" + strings.ToUpper(handle),
		RegistryName:     "pandi",
		RegistryStatus:   "synced",
	}
	m.contacts[handle] = c
	return c, nil
}

func (m *MockClient) RegisterDomain(_ context.Context, idempotencyKey string, req RegisterDomainRequest) (RegisterDomainResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if idempotencyKey != "" {
		if prev, ok := m.idempotency[idempotencyKey]; ok {
			return prev, nil
		}
	}

	name := strings.ToLower(strings.TrimSpace(req.Name))
	if _, exists := m.domains[name]; exists {
		return RegisterDomainResponse{}, &APIError{StatusCode: 409, Code: "already_registered", Message: "domain already registered"}
	}
	sld, tld, ok := splitDomain(name)
	if !ok {
		return RegisterDomainResponse{}, &APIError{StatusCode: 400, Code: "invalid_domain", Message: "invalid domain"}
	}
	base, supported := m.basePrices[tld]
	if !supported {
		return RegisterDomainResponse{}, &APIError{StatusCode: 404, Code: "tld_not_supported", Message: "tld not supported"}
	}
	years := req.PeriodYears
	if years < 1 {
		years = 1
	}
	_, _, unit := m.resolvePrice(sld, tld, base)
	subtotal := unit * int64(years)
	grandTotal := subtotal + int64(math.Round(float64(subtotal)*m.taxPct/100.0))

	if m.balance < grandTotal {
		return RegisterDomainResponse{}, &APIError{
			StatusCode: 402,
			Code:       "insufficient_balance",
			Message:    fmt.Sprintf("saldo tidak cukup: butuh %d, tersedia %d", grandTotal, m.balance),
		}
	}

	m.balance -= grandTotal
	m.orderSeq++
	now := m.now()
	exp := now.AddDate(years, 0, 0)
	orderID := fmt.Sprintf("MOCK-ORD-%04d", m.orderSeq)

	m.domains[name] = DomainDetail{
		Name:               name,
		Registry:           mockRegistry(tld),
		RegistryDomainID:   "mock-" + name,
		RegistrarCode:      strings.ToLower(mockRegistry(tld)),
		StatusCodes:        []string{"ok"},
		RegistrantHandleID: req.RegistrantHandleID,
		Nameservers:        append([]string(nil), req.Nameservers...),
		AutoRenew:          req.AutoRenew,
		RegisteredAt:       &now,
		ExpiresAt:          &exp,
	}

	resp := RegisterDomainResponse{
		OrderID:      orderID,
		Domain:       name,
		Status:       "active",
		ExpiresAt:    exp,
		Charged:      grandTotal,
		BalanceAfter: m.balance,
	}
	if idempotencyKey != "" {
		m.idempotency[idempotencyKey] = resp
	}
	return resp, nil
}

func (m *MockClient) GetDomain(_ context.Context, name string) (DomainDetail, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	d, ok := m.domains[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return DomainDetail{}, &APIError{StatusCode: 404, Code: "not_found", Message: "domain not found"}
	}
	return d, nil
}

func (m *MockClient) UpdateDomain(_ context.Context, name string, req UpdateDomainRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := strings.ToLower(strings.TrimSpace(name))
	d, ok := m.domains[key]
	if !ok {
		return &APIError{StatusCode: 404, Code: "not_found", Message: "domain not found"}
	}
	if len(req.Nameservers) > 0 {
		d.Nameservers = append([]string(nil), req.Nameservers...)
	}
	if req.RegistrantHandleID != "" {
		d.RegistrantHandleID = req.RegistrantHandleID
	}
	if req.AutoRenew != nil {
		d.AutoRenew = *req.AutoRenew
	}
	m.domains[key] = d
	return nil
}

func (m *MockClient) RenewDomain(_ context.Context, idempotencyKey string, name string, req RenewDomainRequest) (RenewDomainResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if idempotencyKey != "" {
		if prev, ok := m.renewIdem[idempotencyKey]; ok {
			return prev, nil
		}
	}

	key := strings.ToLower(strings.TrimSpace(name))
	d, ok := m.domains[key]
	if !ok {
		return RenewDomainResponse{}, &APIError{StatusCode: 404, Code: "not_found", Message: "domain not found"}
	}
	sld, tld, _ := splitDomain(key)
	base := m.basePrices[tld]
	years := req.PeriodYears
	if years < 1 {
		years = 1
	}
	_, _, unit := m.resolvePrice(sld, tld, base)
	subtotal := unit * int64(years)
	grandTotal := subtotal + int64(math.Round(float64(subtotal)*m.taxPct/100.0))

	if m.balance < grandTotal {
		return RenewDomainResponse{}, &APIError{
			StatusCode: 402,
			Code:       "insufficient_balance",
			Message:    "insufficient balance for renew",
		}
	}

	m.balance -= grandTotal
	m.orderSeq++
	baseExp := m.now()
	if d.ExpiresAt != nil && d.ExpiresAt.After(baseExp) {
		baseExp = *d.ExpiresAt
	}
	newExp := baseExp.AddDate(years, 0, 0)
	d.ExpiresAt = &newExp
	m.domains[key] = d

	resp := RenewDomainResponse{
		OrderID:      fmt.Sprintf("MOCK-REN-%04d", m.orderSeq),
		Domain:       key,
		NewExpiresAt: newExp,
		Charged:      grandTotal,
		BalanceAfter: m.balance,
	}
	if idempotencyKey != "" {
		m.renewIdem[idempotencyKey] = resp
	}
	return resp, nil
}

func (m *MockClient) GenerateAuthInfo(_ context.Context, name string) (AuthInfoResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := strings.ToLower(strings.TrimSpace(name))
	if _, ok := m.domains[key]; !ok {
		return AuthInfoResponse{}, &APIError{StatusCode: 404, Code: "not_found", Message: "domain not found"}
	}
	exp := m.now().Add(14 * 24 * time.Hour)
	return AuthInfoResponse{
		Domain:    key,
		AuthInfo:  "MOCK-EPP-" + strings.ToUpper(strings.ReplaceAll(key, ".", "-")),
		ExpiresAt: &exp,
	}, nil
}

func (m *MockClient) GetBalance(_ context.Context) (AccountBalance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return AccountBalance{Balance: m.balance, Available: m.balance, Held: 0}, nil
}

func (m *MockClient) resolvePrice(sld, tld string, base int64) (isPremium bool, isLength bool, effective int64) {
	if strings.HasPrefix(sld, "premium") {
		return true, false, 15000000
	}
	if tld == ".id" && len(sld) < 5 {
		return true, true, 13000000
	}
	return false, false, base
}

func mockRegistry(tld string) string {
	if strings.HasSuffix(tld, ".id") {
		return "PANDI"
	}
	return "VERISIGN"
}

func splitDomain(name string) (sld string, tld string, ok bool) {
	parts := strings.Split(name, ".")
	if len(parts) < 2 {
		return "", "", false
	}
	// Two-level Indonesian ccTLDs
	if len(parts) == 3 && parts[2] == "id" {
		switch parts[1] {
		case "my", "biz", "co", "or", "sch", "ac", "web", "net":
			return parts[0], "." + parts[1] + "." + parts[2], parts[0] != ""
		}
	}
	if len(parts) == 2 {
		return parts[0], "." + parts[1], parts[0] != ""
	}
	return "", "", false
}

var _ Client = (*MockClient)(nil)
