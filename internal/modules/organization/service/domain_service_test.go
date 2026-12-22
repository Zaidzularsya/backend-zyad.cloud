package service

import (
	"context"
	"errors"
	"testing"
	"time"

	coreauth "zyad.cloud/internal/core/auth"
	"zyad.cloud/internal/modules/organization"
	"zyad.cloud/internal/modules/organization/dto"
	"zyad.cloud/internal/modules/organization/model"
	"zyad.cloud/internal/modules/organization/repository"
)

type domainStoreStub struct {
	domain             model.OrganizationDomain
	domains            []model.OrganizationDomain
	createParams       repository.CreateDomainParams
	verificationParams repository.UpdateDomainVerificationParams
	activated          bool
	primary            bool
	actorUserID        string
}

func (s *domainStoreStub) Create(
	_ context.Context,
	params repository.CreateDomainParams,
) (model.OrganizationDomain, error) {
	s.createParams = params
	s.domain = model.OrganizationDomain{
		ID:                        "22222222-2222-2222-2222-222222222222",
		OrganizationID:            params.OrganizationID,
		Type:                      params.Type,
		CanonicalHost:             params.CanonicalHost,
		Status:                    model.DomainStatusPending,
		VerificationChallengeHash: params.VerificationChallengeHash,
		SSLStatus:                 params.SSLStatus,
		CreatedAt:                 time.Now(),
		UpdatedAt:                 time.Now(),
	}
	return s.domain, nil
}

func (s *domainStoreStub) CreateCustomDomain(
	_ context.Context,
	params repository.CreateDomainParams,
	checkQuota func(int64) error,
) (model.OrganizationDomain, error) {
	var used int64
	for _, domain := range s.domains {
		if domain.Type == params.Type {
			used++
		}
	}
	if checkQuota != nil {
		if err := checkQuota(used); err != nil {
			return model.OrganizationDomain{}, &repository.QuotaCheckError{Err: err}
		}
	}
	s.createParams = params
	s.domain = model.OrganizationDomain{
		ID:                        "22222222-2222-2222-2222-222222222222",
		OrganizationID:            params.OrganizationID,
		Type:                      params.Type,
		CanonicalHost:             params.CanonicalHost,
		Status:                    model.DomainStatusPending,
		VerificationChallengeHash: params.VerificationChallengeHash,
		SSLStatus:                 params.SSLStatus,
		CreatedAt:                 time.Now(),
		UpdatedAt:                 time.Now(),
	}
	return s.domain, nil
}

func (s *domainStoreStub) FindByID(
	context.Context,
	string,
	string,
) (model.OrganizationDomain, error) {
	return s.domain, nil
}

func (s *domainStoreStub) ListByOrganization(
	context.Context,
	string,
	repository.DomainListFilter,
) ([]model.OrganizationDomain, int64, error) {
	if s.domains != nil {
		return s.domains, int64(len(s.domains)), nil
	}
	return []model.OrganizationDomain{s.domain}, 1, nil
}

func (s *domainStoreStub) UpdateVerification(
	_ context.Context,
	_ string,
	_ string,
	params repository.UpdateDomainVerificationParams,
) (model.OrganizationDomain, error) {
	s.verificationParams = params
	s.domain.Status = params.Status
	s.domain.VerificationError = params.VerificationError
	s.domain.VerifiedAt = params.VerifiedAt
	s.domain.VerificationAttempts++
	return s.domain, nil
}

func (s *domainStoreStub) Activate(
	_ context.Context,
	_ string,
	_ string,
	isPrimary bool,
	_ time.Time,
	actorUserID string,
) (model.OrganizationDomain, error) {
	s.activated = true
	s.actorUserID = actorUserID
	s.domain.Status = model.DomainStatusActive
	s.domain.IsPrimary = isPrimary
	return s.domain, nil
}

func (s *domainStoreStub) SetPrimary(
	context.Context,
	string,
	string,
	time.Time,
	string,
) (model.OrganizationDomain, error) {
	s.primary = true
	s.domain.IsPrimary = true
	return s.domain, nil
}

func (s *domainStoreStub) UpdateChallenge(
	_ context.Context,
	_ string,
	_ string,
	challengeHash string,
	_ time.Time,
) (model.OrganizationDomain, error) {
	s.domain.Status = model.DomainStatusPending
	s.domain.VerificationChallengeHash = challengeHash
	s.domain.VerifiedAt = nil
	s.domain.VerificationError = ""
	return s.domain, nil
}

func (s *domainStoreStub) Delete(context.Context, string, string, time.Time, string) error {
	return nil
}

type domainVerifierStub struct {
	err          error
	recordName   string
	expectedHash string
}

type domainBillingGuardStub struct {
	featureOrganizationID string
	featureKey            string
	featureKeys           []string
	featureErr            error
	featureErrByKey       map[string]error
	quotaOrganizationID   string
	quotaFeatureKey       string
	quotaLimitKey         string
	quotaUsed             int64
	quotaDelta            int64
	quotaErr              error
}

func (g *domainBillingGuardStub) RequireFeature(
	_ context.Context,
	organizationID string,
	featureKey string,
) (model.Entitlement, error) {
	g.featureOrganizationID = organizationID
	g.featureKey = featureKey
	g.featureKeys = append(g.featureKeys, featureKey)
	if err := g.featureErrByKey[featureKey]; err != nil {
		return model.Entitlement{}, err
	}
	return model.Entitlement{OrganizationID: organizationID, FeatureKey: featureKey}, g.featureErr
}

func (g *domainBillingGuardStub) RequireQuotaValue(
	_ context.Context,
	organizationID string,
	featureKey string,
	limitKey string,
	usedValue int64,
	delta int64,
) error {
	g.quotaOrganizationID = organizationID
	g.quotaFeatureKey = featureKey
	g.quotaLimitKey = limitKey
	g.quotaUsed = usedValue
	g.quotaDelta = delta
	return g.quotaErr
}

func (v *domainVerifierStub) VerifyTXT(
	_ context.Context,
	recordName string,
	expectedHash string,
) error {
	v.recordName = recordName
	v.expectedHash = expectedHash
	return v.err
}

func TestDomainServiceCreateStoresOnlyChallengeHash(t *testing.T) {
	store := &domainStoreStub{}
	service := NewDomainService(store, nil, "example.test")
	service.generateToken = func(int) (string, error) {
		return "plain-domain-token", nil
	}

	challenge, err := service.Create(
		context.Background(),
		"11111111-1111-1111-1111-111111111111",
		dto.CreateDomainRequest{
			Type:          "custom",
			CanonicalHost: " WWW.Example.COM. ",
		},
		"33333333-3333-3333-3333-333333333333",
	)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if challenge.RecordValue != "plain-domain-token" ||
		challenge.RecordName != "_zyad-verification.www.example.com" {
		t.Fatalf("Create() challenge = %#v", challenge)
	}
	if store.createParams.VerificationChallengeHash !=
		coreauth.HashToken("plain-domain-token") ||
		store.createParams.VerificationChallengeHash == challenge.RecordValue ||
		store.createParams.ActorUserID != "33333333-3333-3333-3333-333333333333" {
		t.Fatalf("Create() params = %#v", store.createParams)
	}
}

func TestDomainServiceVerifyFailsClosed(t *testing.T) {
	store := &domainStoreStub{domain: model.OrganizationDomain{
		ID:                        "22222222-2222-2222-2222-222222222222",
		OrganizationID:            "11111111-1111-1111-1111-111111111111",
		CanonicalHost:             "www.example.com",
		Status:                    model.DomainStatusPending,
		VerificationChallengeHash: coreauth.HashToken("expected"),
		CreatedAt:                 time.Now(),
		UpdatedAt:                 time.Now(),
	}}
	verifier := &domainVerifierStub{err: ErrDomainChallengeNotFound}
	service := NewDomainService(store, verifier, "example.test")

	_, err := service.Verify(
		context.Background(),
		store.domain.OrganizationID,
		store.domain.ID,
		"33333333-3333-3333-3333-333333333333",
	)
	if err == nil {
		t.Fatal("Verify() error = nil, want verification failure")
	}
	if store.verificationParams.Status != model.DomainStatusFailed ||
		store.verificationParams.ActorUserID != "33333333-3333-3333-3333-333333333333" ||
		store.activated {
		t.Fatalf(
			"Verify() verification=%#v activated=%v",
			store.verificationParams,
			store.activated,
		)
	}
}

func TestDomainServiceVerifyActivatesMatchingChallenge(t *testing.T) {
	store := &domainStoreStub{domain: model.OrganizationDomain{
		ID:                        "22222222-2222-2222-2222-222222222222",
		OrganizationID:            "11111111-1111-1111-1111-111111111111",
		CanonicalHost:             "www.example.com",
		Status:                    model.DomainStatusPending,
		VerificationChallengeHash: coreauth.HashToken("expected"),
		SSLStatus:                 model.DomainSSLStatusPending,
		CreatedAt:                 time.Now(),
		UpdatedAt:                 time.Now(),
	}}
	verifier := &domainVerifierStub{}
	service := NewDomainService(store, verifier, "example.test")

	domain, err := service.Verify(
		context.Background(),
		store.domain.OrganizationID,
		store.domain.ID,
		"33333333-3333-3333-3333-333333333333",
	)
	if err != nil {
		t.Fatalf("Verify() error = %v", err)
	}
	if domain.Status != "active" ||
		store.verificationParams.Status != model.DomainStatusVerified ||
		!store.activated ||
		store.actorUserID != "33333333-3333-3333-3333-333333333333" ||
		verifier.recordName != "_zyad-verification.www.example.com" {
		t.Fatalf(
			"Verify() domain=%#v verification=%#v verifier=%#v",
			domain,
			store.verificationParams,
			verifier,
		)
	}
}

func TestDomainServiceVerifyDoesNotPersistResolverFailure(t *testing.T) {
	store := &domainStoreStub{domain: model.OrganizationDomain{
		ID:                        "22222222-2222-2222-2222-222222222222",
		OrganizationID:            "11111111-1111-1111-1111-111111111111",
		CanonicalHost:             "www.example.com",
		Status:                    model.DomainStatusPending,
		VerificationChallengeHash: coreauth.HashToken("expected"),
		CreatedAt:                 time.Now(),
		UpdatedAt:                 time.Now(),
	}}
	service := NewDomainService(
		store,
		&domainVerifierStub{err: errors.New("temporary resolver failure")},
		"example.test",
	)

	_, err := service.Verify(
		context.Background(),
		store.domain.OrganizationID,
		store.domain.ID,
		"33333333-3333-3333-3333-333333333333",
	)
	if err == nil {
		t.Fatal("Verify() error = nil, want resolver unavailable")
	}
	if store.verificationParams.Status != "" || store.activated {
		t.Fatalf(
			"Verify() verification=%#v activated=%v",
			store.verificationParams,
			store.activated,
		)
	}
}

func TestDomainServiceRejectsInvalidHostAndPrematurePrimary(t *testing.T) {
	service := NewDomainService(&domainStoreStub{}, nil, "example.test")
	_, err := service.Create(
		context.Background(),
		"11111111-1111-1111-1111-111111111111",
		dto.CreateDomainRequest{
			Type:          "custom",
			CanonicalHost: "https://example.com/path",
		},
		"",
	)
	if err == nil {
		t.Fatal("Create() error = nil, want invalid host")
	}
	_, err = service.Create(
		context.Background(),
		"11111111-1111-1111-1111-111111111111",
		dto.CreateDomainRequest{
			Type:          "custom",
			CanonicalHost: "www.example.com",
			IsPrimary:     true,
		},
		"",
	)
	if err == nil {
		t.Fatal("Create() error = nil, want premature primary rejection")
	}
}

func TestDomainServiceCreateSubdomainAutoVerifies(t *testing.T) {
	store := &domainStoreStub{}
	service := NewDomainService(store, nil, "example.test")

	challenge, err := service.Create(
		context.Background(),
		"11111111-1111-1111-1111-111111111111",
		dto.CreateDomainRequest{
			Type:          "subdomain",
			CanonicalHost: "acme.example.test",
		},
		"33333333-3333-3333-3333-333333333333",
	)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if challenge.ChallengeType != "auto_verified" ||
		challenge.RecordName != "" ||
		challenge.RecordValue != "" {
		t.Fatalf("challenge = %#v, want auto_verified without DNS record", challenge)
	}
	if !store.activated || challenge.Domain.Status != string(model.DomainStatusActive) {
		t.Fatalf(
			"subdomain should be active after create, activated=%v status=%s",
			store.activated,
			challenge.Domain.Status,
		)
	}
	if store.createParams.VerificationChallengeHash != "" {
		t.Fatalf("subdomain should not store challenge hash: %#v", store.createParams)
	}
	if store.createParams.SSLStatus != model.DomainSSLStatusNotRequired {
		t.Fatalf(
			"subdomain SSL is the platform's responsibility (wildcard cert), want ssl_status=%s, got %s",
			model.DomainSSLStatusNotRequired,
			store.createParams.SSLStatus,
		)
	}
}

func TestDomainServiceVerifyActiveDomainIsIdempotent(t *testing.T) {
	store := &domainStoreStub{
		domain: model.OrganizationDomain{
			ID:             "22222222-2222-2222-2222-222222222222",
			OrganizationID: "11111111-1111-1111-1111-111111111111",
			Type:           model.DomainTypeCustom,
			Status:         model.DomainStatusActive,
		},
	}
	verifier := &domainVerifierStub{err: ErrDomainChallengeNotFound}
	service := NewDomainService(store, verifier, "example.test")

	domain, err := service.Verify(
		context.Background(),
		"11111111-1111-1111-1111-111111111111",
		"22222222-2222-2222-2222-222222222222",
		"33333333-3333-3333-3333-333333333333",
	)
	if err != nil {
		t.Fatalf("Verify() error = %v", err)
	}
	if domain.Status != string(model.DomainStatusActive) {
		t.Fatalf("status = %s, want active", domain.Status)
	}
	if verifier.recordName != "" {
		t.Fatal("Verify() should not run DNS lookup for an active domain")
	}
}

func TestDomainServiceVerifyRateLimited(t *testing.T) {
	lastAttempt := time.Now().UTC().Add(-5 * time.Second)
	store := &domainStoreStub{
		domain: model.OrganizationDomain{
			ID:                 "22222222-2222-2222-2222-222222222222",
			OrganizationID:     "11111111-1111-1111-1111-111111111111",
			Type:               model.DomainTypeCustom,
			Status:             model.DomainStatusPending,
			LastVerificationAt: &lastAttempt,
		},
	}
	service := NewDomainService(store, &domainVerifierStub{}, "example.test")

	_, err := service.Verify(
		context.Background(),
		"11111111-1111-1111-1111-111111111111",
		"22222222-2222-2222-2222-222222222222",
		"33333333-3333-3333-3333-333333333333",
	)
	if err == nil {
		t.Fatal("Verify() error = nil, want rate limit error")
	}
}

func TestDomainServiceRegenerateChallengeReturnsNewToken(t *testing.T) {
	store := &domainStoreStub{
		domain: model.OrganizationDomain{
			ID:             "22222222-2222-2222-2222-222222222222",
			OrganizationID: "11111111-1111-1111-1111-111111111111",
			Type:           model.DomainTypeCustom,
			CanonicalHost:  "www.example.com",
			Status:         model.DomainStatusFailed,
		},
	}
	service := NewDomainService(store, nil, "example.test")
	service.generateToken = func(int) (string, error) {
		return "regenerated-token", nil
	}

	challenge, err := service.RegenerateChallenge(
		context.Background(),
		"11111111-1111-1111-1111-111111111111",
		"22222222-2222-2222-2222-222222222222",
		"33333333-3333-3333-3333-333333333333",
	)
	if err != nil {
		t.Fatalf("RegenerateChallenge() error = %v", err)
	}
	if challenge.RecordValue != "regenerated-token" ||
		challenge.RecordName != "_zyad-verification.www.example.com" {
		t.Fatalf("challenge = %#v", challenge)
	}
	if store.domain.VerificationChallengeHash != coreauth.HashToken("regenerated-token") {
		t.Fatal("store should keep only the hash of the regenerated token")
	}
}

func TestDomainServiceRegenerateChallengeRejectsActiveDomain(t *testing.T) {
	store := &domainStoreStub{
		domain: model.OrganizationDomain{
			ID:             "22222222-2222-2222-2222-222222222222",
			OrganizationID: "11111111-1111-1111-1111-111111111111",
			Type:           model.DomainTypeCustom,
			CanonicalHost:  "www.example.com",
			Status:         model.DomainStatusActive,
		},
	}
	service := NewDomainService(store, nil, "example.test")

	_, err := service.RegenerateChallenge(
		context.Background(),
		"11111111-1111-1111-1111-111111111111",
		"22222222-2222-2222-2222-222222222222",
		"33333333-3333-3333-3333-333333333333",
	)
	if err == nil {
		t.Fatal("RegenerateChallenge() error = nil, want conflict for active domain")
	}
}

func TestDomainServiceCreateCustomChecksBillingGuard(t *testing.T) {
	store := &domainStoreStub{
		domains: []model.OrganizationDomain{
			{ID: "active-1", Type: model.DomainTypeCustom, Status: model.DomainStatusActive},
			{ID: "verified-1", Type: model.DomainTypeCustom, Status: model.DomainStatusVerified},
			{ID: "pending-1", Type: model.DomainTypeCustom, Status: model.DomainStatusPending},
		},
	}
	guard := &domainBillingGuardStub{}
	service := NewDomainService(
		store,
		nil,
		"example.test",
		WithDomainBillingGuard(guard),
	)
	service.generateToken = func(int) (string, error) {
		return "plain-domain-token", nil
	}

	_, err := service.Create(
		context.Background(),
		"11111111-1111-1111-1111-111111111111",
		dto.CreateDomainRequest{
			Type:          "custom",
			CanonicalHost: "www.example.com",
		},
		"33333333-3333-3333-3333-333333333333",
	)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if guard.featureOrganizationID != "11111111-1111-1111-1111-111111111111" ||
		len(guard.featureKeys) != 2 ||
		guard.featureKeys[0] != featureDomainEnabled ||
		guard.featureKeys[1] != featureLandingCustomDomain ||
		guard.quotaOrganizationID != "11111111-1111-1111-1111-111111111111" ||
		guard.quotaFeatureKey != featureDomainMaxCustomDomains ||
		guard.quotaLimitKey != "limit" ||
		guard.quotaUsed != 3 ||
		guard.quotaDelta != 1 {
		t.Fatalf("guard = %#v", guard)
	}
}

func TestDomainServiceCreateCustomRejectsPlatformAndInternalHosts(t *testing.T) {
	store := &domainStoreStub{}
	service := NewDomainService(store, nil, "zyad.cloud")
	for _, host := range []string{
		"zyad.cloud",
		"waha.zyad.cloud",
		"a.b.zyad.cloud",
		"router.local",
		"app.localhost",
		"db.internal",
		"host.localdomain",
		"1.0.0.127.in-addr.arpa",
	} {
		if _, err := service.Create(
			context.Background(),
			"11111111-1111-1111-1111-111111111111",
			dto.CreateDomainRequest{Type: "custom", CanonicalHost: host},
			"33333333-3333-3333-3333-333333333333",
		); err == nil {
			t.Errorf("Create(custom, %q) = nil, want validation error", host)
		}
	}
}

func TestDomainServiceCreateCustomRequiresLandingCustomDomainEntitlement(t *testing.T) {
	store := &domainStoreStub{}
	guard := &domainBillingGuardStub{
		featureErrByKey: map[string]error{
			featureLandingCustomDomain: errors.New("landing.custom_domain disabled"),
		},
	}
	service := NewDomainService(store, nil, "zyad.cloud", WithDomainBillingGuard(guard))
	if _, err := service.Create(
		context.Background(),
		"11111111-1111-1111-1111-111111111111",
		dto.CreateDomainRequest{Type: "custom", CanonicalHost: "shop.example.com"},
		"33333333-3333-3333-3333-333333333333",
	); err == nil {
		t.Fatal("expected error when landing.custom_domain is disabled")
	}
}

type domainSSLUpdaterStub struct {
	lastParams repository.UpdateDomainSSLParams
}

func (u *domainSSLUpdaterStub) UpdateSSL(
	_ context.Context,
	orgID string,
	id string,
	params repository.UpdateDomainSSLParams,
) (model.OrganizationDomain, error) {
	u.lastParams = params
	return model.OrganizationDomain{
		ID:             id,
		OrganizationID: orgID,
		Type:           model.DomainTypeCustom,
		CanonicalHost:  "shop.example.com",
		Status:         model.DomainStatusActive,
		SSLStatus:      params.Status,
		SSLError:       params.Error,
		SSLExpiresAt:   params.ExpiresAt,
	}, nil
}

func TestDomainServiceCheckSSLUpdatesStatus(t *testing.T) {
	expiry := time.Date(2027, 3, 20, 0, 0, 0, 0, time.UTC)
	store := &domainStoreStub{
		domain: model.OrganizationDomain{
			ID:             "22222222-2222-2222-2222-222222222222",
			OrganizationID: "11111111-1111-1111-1111-111111111111",
			Type:           model.DomainTypeCustom,
			CanonicalHost:  "shop.example.com",
			Status:         model.DomainStatusActive,
			SSLStatus:      model.DomainSSLStatusPending,
		},
	}
	updater := &domainSSLUpdaterStub{}
	svc := NewDomainService(
		store,
		nil,
		"zyad.cloud",
		WithDomainSSLUpdater(updater),
		WithDomainSSLProbe(func(context.Context, string) (time.Time, error) {
			return expiry, nil
		}),
	)

	res, err := svc.CheckSSL(context.Background(), store.domain.OrganizationID, store.domain.ID)
	if err != nil {
		t.Fatalf("CheckSSL() error = %v", err)
	}
	if res.SSLStatus != string(model.DomainSSLStatusActive) || res.SSLExpiresAt == nil {
		t.Fatalf("got ssl_status=%q expires=%v", res.SSLStatus, res.SSLExpiresAt)
	}

	svc.sslProbe = func(context.Context, string) (time.Time, error) {
		return time.Time{}, errDomainNonPublicIP
	}
	res, err = svc.CheckSSL(context.Background(), store.domain.OrganizationID, store.domain.ID)
	if err != nil {
		t.Fatalf("CheckSSL() failed probe error = %v", err)
	}
	if res.SSLStatus != string(model.DomainSSLStatusFailed) || res.SSLError == "" {
		t.Fatalf("expected failed ssl_status with error, got %+v", res)
	}
}

func TestDomainServiceCreateCustomStopsWhenBillingGuardFails(t *testing.T) {
	store := &domainStoreStub{}
	guard := &domainBillingGuardStub{featureErr: errors.New("feature disabled")}
	service := NewDomainService(
		store,
		nil,
		"example.test",
		WithDomainBillingGuard(guard),
	)

	_, err := service.Create(
		context.Background(),
		"11111111-1111-1111-1111-111111111111",
		dto.CreateDomainRequest{
			Type:          "custom",
			CanonicalHost: "www.example.com",
		},
		"33333333-3333-3333-3333-333333333333",
	)
	if err == nil {
		t.Fatal("Create() error = nil, want billing guard error")
	}
	if store.createParams.OrganizationID != "" {
		t.Fatalf("Create() should not persist domain when guard fails: %#v", store.createParams)
	}
}

func TestDomainServiceCreateCustomPropagatesQuotaExceededAsIs(t *testing.T) {
	quotaExceeded := errors.New("quota exceeded")
	store := &domainStoreStub{
		domains: []model.OrganizationDomain{
			{ID: "active-1", Type: model.DomainTypeCustom, Status: model.DomainStatusActive},
		},
	}
	guard := &domainBillingGuardStub{quotaErr: quotaExceeded}
	service := NewDomainService(
		store,
		nil,
		"example.test",
		WithDomainBillingGuard(guard),
	)

	_, err := service.Create(
		context.Background(),
		"11111111-1111-1111-1111-111111111111",
		dto.CreateDomainRequest{
			Type:          "custom",
			CanonicalHost: "www.example.com",
		},
		"33333333-3333-3333-3333-333333333333",
	)
	if !errors.Is(err, quotaExceeded) {
		t.Fatalf("Create() error = %v, want the guard's quota error unwrapped as-is", err)
	}
	if store.createParams.OrganizationID != "" {
		t.Fatalf("Create() should not persist domain when quota is exceeded: %#v", store.createParams)
	}
}

// domainRoomStub mimics QuotaEnforcer.RequireRoom for a standing cap of
// `limit` domains: it counts the domains the store currently holds.
type domainRoomStub struct {
	store      *domainStoreStub
	limit      int
	featureKey string
	calls      int
}

func (r *domainRoomStub) RequireRoom(_ context.Context, _ string, featureKey string) error {
	r.calls++
	r.featureKey = featureKey
	if len(r.store.domains) >= r.limit {
		return organization.QuotaExceededError()
	}
	return nil
}

func TestFreeCanBindOneSubdomainSecondRejected(t *testing.T) {
	store := &domainStoreStub{}
	room := &domainRoomStub{store: store, limit: 1}
	service := NewDomainService(store, nil, "example.test", WithDomainQuotaEnforcer(room))
	const orgID = "11111111-1111-1111-1111-111111111111"
	request := dto.CreateDomainRequest{Type: "subdomain", CanonicalHost: "acme.example.test"}

	if _, err := service.Create(context.Background(), orgID, request, ""); err != nil {
		t.Fatalf("first subdomain Create() error = %v", err)
	}
	if room.featureKey != FeatureDomainMaxDomains {
		t.Fatalf("featureKey = %q, want %q", room.featureKey, FeatureDomainMaxDomains)
	}

	// The first domain now exists; the second must be refused.
	store.domains = []model.OrganizationDomain{{ID: "d1", Type: model.DomainTypeSubdomain}}
	store.createParams = repository.CreateDomainParams{}
	request.CanonicalHost = "acme2.example.test"
	_, err := service.Create(context.Background(), orgID, request, "")
	if !organization.IsQuotaExceeded(err) {
		t.Fatalf("second subdomain Create() error = %v, want QUOTA_EXCEEDED", err)
	}
	if store.createParams.CanonicalHost != "" {
		t.Fatalf("second subdomain must not be persisted: %#v", store.createParams)
	}
}

func TestCustomDomainCountsAgainstTotalDomainQuota(t *testing.T) {
	store := &domainStoreStub{domains: []model.OrganizationDomain{{ID: "d1", Type: model.DomainTypeSubdomain}}}
	room := &domainRoomStub{store: store, limit: 1}
	service := NewDomainService(store, nil, "example.test", WithDomainQuotaEnforcer(room), WithDomainBillingGuard(&domainBillingGuardStub{}))
	_, err := service.Create(context.Background(), "11111111-1111-1111-1111-111111111111",
		dto.CreateDomainRequest{Type: "custom", CanonicalHost: "www.example.com"}, "")
	if !organization.IsQuotaExceeded(err) {
		t.Fatalf("Create() error = %v, want QUOTA_EXCEEDED", err)
	}
}
