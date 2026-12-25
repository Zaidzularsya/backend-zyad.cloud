package service

import (
	"context"
	"errors"
	"testing"

	"zyad.cloud/internal/config"
	"zyad.cloud/internal/modules/mikrotik/domain"
	organization "zyad.cloud/internal/modules/organization"
)

type fakeRouterQuota struct {
	err   error
	calls int
	orgID string
	key   string
}

func (f *fakeRouterQuota) RequireRoom(_ context.Context, organizationID, featureKey string) error {
	f.calls++
	f.orgID = organizationID
	f.key = featureKey
	return f.err
}

func TestRouterServiceRegisterEnforcesMaxRoutersQuota(t *testing.T) {
	svc := NewRouterService(nil, nil, "secret", nil)
	quotaErr := organization.QuotaExceededError()
	quota := &fakeRouterQuota{err: quotaErr}
	svc.SetQuotaEnforcer(quota)

	scope := testScope(t)
	_, err := svc.Register(context.Background(), scope, RegisterInput{
		Name: "POP-Utama", Host: "198.51.100.10", Port: 443, Username: "admin", Password: "pw", UseTLS: true,
	})
	if !errors.Is(err, quotaErr) {
		t.Fatalf("Register err = %v, want %v", err, quotaErr)
	}
	if quota.calls != 1 || quota.key != domain.FeatureMikrotikMaxRouters || quota.orgID != scope.OrganizationID() {
		t.Fatalf("unexpected quota call: %+v", quota)
	}
}

func TestVPNServiceCreateEnforcesMaxRoutersQuota(t *testing.T) {
	svc := NewVPNService(config.MikrotikVPNConfig{Enabled: true}, "", "secret", nil, nil)
	quotaErr := organization.QuotaExceededError()
	quota := &fakeRouterQuota{err: quotaErr}
	svc.SetQuotaEnforcer(quota)

	scope := testScope(t)
	_, err := svc.Create(context.Background(), scope, VPNCreateInput{
		Name: "POP-VPN-2", Version: "v7", Protocol: "wireguard",
	})
	if !errors.Is(err, quotaErr) {
		t.Fatalf("VPN Create err = %v, want %v", err, quotaErr)
	}
	if quota.calls != 1 || quota.key != domain.FeatureMikrotikMaxRouters || quota.orgID != scope.OrganizationID() {
		t.Fatalf("unexpected quota call: %+v", quota)
	}
}
