//go:build integration

package app

import (
	"context"
	"net/netip"
	"strings"
	"testing"

	"zyad.cloud/internal/config"
	"zyad.cloud/internal/modules/mikrotik/domain"
	mikrotikrepo "zyad.cloud/internal/modules/mikrotik/repository"
	"zyad.cloud/internal/platform/database/testutil"
)

// The worker builds its RouterService through the same helper as the API, so a
// VPN router keeps its /32 dial permission there (flag on or off).
func TestRouterServiceHasVPNReader(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx := context.Background()
	tenants := testutil.NewTenantPair(t)
	if _, err := db.Exec(ctx, `
		INSERT INTO organizations (id, type, slug, name, status)
		VALUES ($1, 'customer', 'organization-a', 'Organization A', 'active')
		ON CONFLICT DO NOTHING`, tenants.A.OrganizationID); err != nil {
		t.Fatalf("insert organization: %v", err)
	}
	repo := mikrotikrepo.NewRouterRepository(db)
	created, err := mikrotikrepo.NewVPNRepository(db).CreateRouter(ctx, tenants.A.Scope, mikrotikrepo.CreateVPNRouterParams{
		Name: "vpn-wiring-" + strings.ReplaceAll(t.Name(), "/", "-"), Port: 8728, Username: "zyad-api", PasswordEncrypted: "enc:x",
		Protocol: domain.VPNOpenVPN, PeerName: "t-wiring-" + strings.ToLower(t.Name()),
		Credential: mikrotikrepo.VPNCredential{PasswordSHA256: strings.Repeat("b", 64)},
	})
	if err != nil {
		t.Fatalf("create vpn router: %v", err)
	}
	t.Cleanup(func() {
		tx, _ := db.Begin(ctx)
		_, _ = tx.Exec(ctx, "SELECT set_config('app.organization_id', $1, true)", tenants.A.OrganizationID)
		_, _ = tx.Exec(ctx, "DELETE FROM mikrotik_routers WHERE id = $1", created.ID)
		_ = tx.Commit(ctx)
	})
	for _, enabled := range []bool{false, true} {
		cfg := config.Config{}
		cfg.Mikrotik.VPN.Enabled = enabled
		got, err := newMikrotikRouterService(cfg, db, repo).Get(ctx, tenants.A.Scope, created.ID)
		if err != nil {
			t.Fatalf("get (flag %v): %v", enabled, err)
		}
		if got.VPN == nil || !got.VPN.Address.IsValid() || got.VPN.Address.Compare(netip.MustParseAddr("198.18.0.0")) < 0 {
			t.Fatalf("flag %v: router lost its VPN peer: %+v", enabled, got.VPN)
		}
	}
}
