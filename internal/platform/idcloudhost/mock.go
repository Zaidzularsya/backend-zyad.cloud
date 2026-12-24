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
	docSeq       int64
	contacts     map[string]ContactResponse
	domains      map[string]DomainDetail
	documents    map[string]DocumentRecord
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
		documents:   make(map[string]DocumentRecord),
		idempotency: make(map[string]RegisterDomainResponse),
		renewIdem:   make(map[string]RenewDomainResponse),
		basePrices: map[string]int64{
			".com":       215000,
			".net":       260000,
			".id":        200000,
			".my.id":     25000,
			".biz.id":    55000,
			".web.id":    55000,
			".ai.id":     100000,
			".xyz":       180000,
			".best":      180000,
			".beauty":    180000,
			".fans":      200000,
			".jp.net":    200000,
			".co.id":     280000,
			".or.id":     55000,
			".sch.id":    55000,
			".ac.id":     55000,
			".ponpes.id": 55000,
			".net.id":    100000,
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

func (m *MockClient) ListPublicTLDs(_ context.Context) ([]PublicTLD, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]PublicTLD, 0, len(m.basePrices))
	for tld, price := range m.basePrices {
		cat := "gtld"
		if strings.HasSuffix(tld, ".id") {
			cat = "id-cctld"
		}
		out = append(out, PublicTLD{
			TLD:            tld,
			Registry:       mockRegistry(tld),
			Category:       cat,
			RegisterPrice:  price,
			RenewPrice:     price,
			Currency:       "IDR",
			MinPeriodYears: 1,
			MaxPeriodYears: 5,
		})
	}
	return out, nil
}

func (m *MockClient) ListDocTypes(_ context.Context) ([]DocType, error) {
	return []DocType{
		{Code: "IDENTITAS_REGISTRANT", Label: "Identitas Registrant", Category: "identity", AppliesTo: "registrant", RequiredFor: []string{".co.id", ".ac.id", ".sch.id", ".or.id"}, MaxSizeMB: 10},
		{Code: "NIB_CO_ID", Label: "NIB .CO.ID", Category: "legal", AppliesTo: "registrant", RequiredFor: []string{".co.id"}, MaxSizeMB: 10},
		{Code: "SK_OR_ID", Label: "SK Organisasi", Category: "legal", AppliesTo: "registrant", RequiredFor: []string{".or.id"}, MaxSizeMB: 10},
		{Code: "NPSN", Label: "Surat Keterangan Sekolah", Category: "endorsement", AppliesTo: "registrant", RequiredFor: []string{".sch.id"}, MaxSizeMB: 10},
		{Code: "SK_AC_ID", Label: "SK Akreditasi Universitas", Category: "endorsement", AppliesTo: "registrant", RequiredFor: []string{".ac.id"}, MaxSizeMB: 10},
	}, nil
}

func (m *MockClient) RequestDocumentUploadURL(_ context.Context, req DocumentUploadURLRequest) (DocumentUploadURLResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.docSeq++
	key := fmt.Sprintf("MOCK-RSL/doc-%d-%s", m.docSeq, req.Filename)
	exp := m.now().Add(15 * time.Minute)
	return DocumentUploadURLResponse{
		Key:       key,
		UploadURL: "https://mock-s3.local/" + key,
		Headers:   map[string]string{"Content-Type": req.ContentType},
		ExpiresAt: &exp,
	}, nil
}

func (m *MockClient) UploadDocumentToPresignedURL(_ context.Context, _ string, _ map[string]string, _ string, data []byte) error {
	if len(data) == 0 {
		return &APIError{StatusCode: 400, Code: "empty_file", Message: "file content is empty"}
	}
	return nil
}

func (m *MockClient) ConfirmDocumentUpload(_ context.Context, req ConfirmDocumentRequest) (DocumentRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.docSeq++
	now := m.now()
	id := fmt.Sprintf("mock-doc-%04d", m.docSeq)
	rec := DocumentRecord{
		ID:           id,
		DocType:      req.DocType,
		Filename:     req.Filename,
		SizeBytes:    req.SizeBytes,
		ContentType:  req.ContentType,
		DomainName:   strings.ToLower(strings.TrimSpace(req.DomainName)),
		Status:       "pending_verification",
		AVScanStatus: "clean",
		CreatedAt:    &now,
		UpdatedAt:    &now,
	}
	m.documents[id] = rec
	return rec, nil
}

func (m *MockClient) ListDocuments(_ context.Context, domainName string) ([]DocumentRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	filter := strings.ToLower(strings.TrimSpace(domainName))
	var out []DocumentRecord
	for _, doc := range m.documents {
		if filter != "" && doc.DomainName != filter {
			continue
		}
		out = append(out, doc)
	}
	return out, nil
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

	regStatus := "active"
	switch tld {
	case ".co.id", ".or.id", ".sch.id", ".ac.id":
		regStatus = "pending_docs"
	}

	resp := RegisterDomainResponse{
		OrderID:      orderID,
		Domain:       name,
		Status:       regStatus,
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
		case "my", "biz", "co", "or", "sch", "ac", "web", "net", "ai", "ponpes":
			return parts[0], "." + parts[1] + "." + parts[2], parts[0] != ""
		}
	}
	if len(parts) == 3 && parts[1] == "jp" && parts[2] == "net" {
		return parts[0], ".jp.net", parts[0] != ""
	}
	if len(parts) == 2 {
		return parts[0], "." + parts[1], parts[0] != ""
	}
	return "", "", false
}

var _ Client = (*MockClient)(nil)
