//go:build integration

package repository_test

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/mikrotik"
	"zyad.cloud/internal/modules/mikrotik/domain"
	"zyad.cloud/internal/modules/mikrotik/repository"
)

var vpnSeq atomic.Int64

func vpnRepo(e routerEnv) repository.VPNRepository { return repository.NewVPNRepository(e.db) }

// uniqueSuffix keeps peer names and keys unique across tests and reruns.
func uniqueSuffix() string {
	return fmt.Sprintf("%d%d", time.Now().UnixNano()%1_000_000_000, vpnSeq.Add(1))
}

func openVPNParams(name string) repository.CreateVPNRouterParams {
	return repository.CreateVPNRouterParams{
		Name: name, Port: 8728, Username: "admin", PasswordEncrypted: "enc:secret",
		Protocol: domain.VPNOpenVPN, PeerName: "t-" + uniqueSuffix(),
		Credential: repository.VPNCredential{PasswordSHA256: strings.Repeat("a", 64)},
	}
}

func wireGuardParams(name string) repository.CreateVPNRouterParams {
	p := openVPNParams(name)
	p.Protocol = domain.VPNWireGuard
	p.Credential = repository.VPNCredential{WireGuardPublicKey: fmt.Sprintf("%043d=", vpnSeq.Add(1))}
	return p
}

func createVPN(t *testing.T, e routerEnv, scope coretenant.Scope, p repository.CreateVPNRouterParams) domain.Router {
	t.Helper()
	r, err := vpnRepo(e).CreateRouter(e.ctx, scope, p)
	if err != nil {
		t.Fatalf("create vpn router %q: %v", p.Name, err)
	}
	if r.VPN == nil {
		t.Fatalf("router %q has no VPN", p.Name)
	}
	return r
}

func activePeer(t *testing.T, e routerEnv, name string) (repository.VPNPeer, bool) {
	t.Helper()
	peers, err := vpnRepo(e).ActivePeers(e.ctx)
	if err != nil {
		t.Fatalf("active peers: %v", err)
	}
	for _, p := range peers {
		if p.Name == name {
			return p, true
		}
	}
	return repository.VPNPeer{}, false
}

func TestVPNCreateAllocatesDistinctAddresses(t *testing.T) {
	e := setupRouter(t)
	scope := e.tenants.A.Scope
	a := createVPN(t, e, scope, openVPNParams("ovpn-1"))
	b := createVPN(t, e, scope, openVPNParams("ovpn-2"))
	w := createVPN(t, e, scope, wireGuardParams("wg-1"))

	if a.VPN.Address == b.VPN.Address {
		t.Fatalf("openvpn addresses must differ: %v", a.VPN.Address)
	}
	ovpnNet := netip.MustParsePrefix("198.18.0.0/18")
	wgNet := netip.MustParsePrefix("198.18.64.0/18")
	for _, r := range []domain.Router{a, b} {
		if !ovpnNet.Contains(r.VPN.Address) || r.VPN.Protocol != domain.VPNOpenVPN {
			t.Fatalf("openvpn router: %+v", r.VPN)
		}
	}
	if !wgNet.Contains(w.VPN.Address) || w.VPN.Protocol != domain.VPNWireGuard {
		t.Fatalf("wireguard router: %+v", w.VPN)
	}
	for _, r := range []domain.Router{a, b, w} {
		if r.Host != r.VPN.Address.String() {
			t.Fatalf("host %q != address %v", r.Host, r.VPN.Address)
		}
		if r.APIType != domain.APITypeBinary || r.UseTLS || r.LastCheckStatus != "" || r.IsolirReady {
			t.Fatalf("unexpected router defaults: %+v", r)
		}
		if r.VPN.RouterID != r.ID || r.VPN.OrganizationID != scope.OrganizationID() || r.VPN.Connected {
			t.Fatalf("unexpected vpn identity: %+v", r.VPN)
		}
	}
	got, err := e.repo.FindByID(e.ctx, scope, a.ID)
	if err != nil || got.Host != a.VPN.Address.String() || got.Port != 8728 {
		t.Fatalf("stored router: %+v, %v", got, err)
	}
}

func TestVPNCreateDuplicateNameIsNameTaken(t *testing.T) {
	e := setupRouter(t)
	scope := e.tenants.A.Scope
	createVPN(t, e, scope, openVPNParams("dup"))
	if _, err := vpnRepo(e).CreateRouter(e.ctx, scope, openVPNParams("dup")); !errors.Is(err, mikrotik.ErrRouterNameTaken) {
		t.Fatalf("err = %v", err)
	}
}

func TestVPNCreateRejectsBadCredential(t *testing.T) {
	e := setupRouter(t)
	p := openVPNParams("bad")
	p.Credential = repository.VPNCredential{WireGuardPublicKey: "x"}
	if _, err := vpnRepo(e).CreateRouter(e.ctx, e.tenants.A.Scope, p); err == nil {
		t.Fatal("credential not matching protocol must be rejected")
	}
	p.Credential = repository.VPNCredential{PasswordSHA256: strings.Repeat("a", 64), WireGuardPublicKey: "x"}
	if _, err := vpnRepo(e).CreateRouter(e.ctx, e.tenants.A.Scope, p); err == nil {
		t.Fatal("two credentials must be rejected")
	}
	if _, total, _ := e.repo.List(e.ctx, e.tenants.A.Scope, 10, 0); total != 0 {
		t.Fatalf("no router may be left behind, total = %d", total)
	}
}

func TestVPNOtherTenantCannotSeeOrRotate(t *testing.T) {
	e := setupRouter(t)
	r := createVPN(t, e, e.tenants.A.Scope, openVPNParams("mine"))
	repo := vpnRepo(e)

	got, err := repo.ByRouterIDs(e.ctx, e.tenants.B.Scope, []string{r.ID}, time.Now().UTC())
	if err != nil || len(got) != 0 {
		t.Fatalf("tenant B ByRouterIDs: %v, %v", got, err)
	}
	got, err = repo.ByRouterIDs(e.ctx, e.tenants.A.Scope, []string{r.ID}, time.Now().UTC())
	if err != nil || got[r.ID].PeerName != r.VPN.PeerName {
		t.Fatalf("tenant A ByRouterIDs: %v, %v", got, err)
	}
	_, err = repo.Rotate(e.ctx, e.tenants.B.Scope, r.ID, repository.RotateVPNParams{
		Port: 8728, PasswordEncrypted: "x", Protocol: domain.VPNOpenVPN, PeerName: "t-" + uniqueSuffix(),
		Credential: repository.VPNCredential{PasswordSHA256: strings.Repeat("b", 64)},
	})
	if !errors.Is(err, mikrotik.ErrRouterNotFound) {
		t.Fatalf("tenant B rotate: %v", err)
	}
	if p, ok := activePeer(t, e, r.VPN.PeerName); !ok || p.Credential.PasswordSHA256 != strings.Repeat("a", 64) {
		t.Fatalf("peer must be untouched: %+v %v", p, ok)
	}
}

func TestVPNEnableMigratesRegularRouterAndKeepsIsolirState(t *testing.T) {
	e := setupRouter(t)
	scope := e.tenants.A.Scope
	regular := e.create(t, scope, "legacy-v6")
	if err := e.repo.MarkSetup(e.ctx, scope, regular.ID, true, "isolir", "https://pay.test"); err != nil {
		t.Fatal(err)
	}
	if err := e.repo.RecordCheck(e.ctx, scope, regular.ID, "unreachable", "6.49.10 (long-term)"); err != nil {
		t.Fatal(err)
	}
	secretID := pairedSecret(t, e, scope, regular.ID, "uji01")

	peerName := "t-" + uniqueSuffix()
	enabled, err := vpnRepo(e).Enable(e.ctx, scope, regular.ID, repository.EnableVPNParams{
		Port: 8728, Username: "zyad-vpn-api", PasswordEncrypted: "enc:vpn",
		Protocol: domain.VPNOpenVPN, PeerName: peerName,
		Credential: repository.VPNCredential{PasswordSHA256: strings.Repeat("d", 64)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if enabled.VPN == nil || enabled.VPN.Protocol != domain.VPNOpenVPN {
		t.Fatalf("enabled vpn: %+v", enabled.VPN)
	}
	if !netip.MustParsePrefix("198.18.0.0/18").Contains(enabled.VPN.Address) || enabled.Host != enabled.VPN.Address.String() {
		t.Fatalf("address = %v host = %q", enabled.VPN.Address, enabled.Host)
	}
	if enabled.APIType != domain.APITypeBinary || enabled.UseTLS || enabled.TLSFingerprint != "" {
		t.Fatalf("transport fields not normalized: %+v", enabled)
	}
	if enabled.LastCheckStatus != "" || enabled.LastCheckAt != nil {
		t.Fatalf("stale check status not cleared: %+v", enabled)
	}
	if !enabled.IsolirReady || enabled.IsolirReadyAt == nil || enabled.RouterOSVersion != "6.49.10 (long-term)" {
		t.Fatalf("isolir/version must survive migration: %+v", enabled)
	}
	var pairedID string
	scopedQuery(t, e, scope, `SELECT id FROM mikrotik_ppp_secrets WHERE id = $1 AND router_id = $2`, []any{secretID, regular.ID}, &pairedID)
	if pairedID != secretID {
		t.Fatalf("secret %q no longer attached", secretID)
	}
	if p, ok := activePeer(t, e, peerName); !ok || p.Protocol != domain.VPNOpenVPN || p.Address != enabled.VPN.Address {
		t.Fatalf("active peer: %+v %v", p, ok)
	}

	// Enabling again on an already-VPN router is refused.
	if _, err := vpnRepo(e).Enable(e.ctx, scope, regular.ID, repository.EnableVPNParams{
		Port: 8728, Username: "zyad-vpn-api", PasswordEncrypted: "enc:vpn2",
		Protocol: domain.VPNOpenVPN, PeerName: "t-" + uniqueSuffix(),
		Credential: repository.VPNCredential{PasswordSHA256: strings.Repeat("e", 64)},
	}); !errors.Is(err, mikrotik.ErrAlreadyVPNRouter) {
		t.Fatalf("second enable err = %v, want ErrAlreadyVPNRouter", err)
	}
	// Other tenant cannot enable VPN on tenant A's router.
	if _, err := vpnRepo(e).Enable(e.ctx, e.tenants.B.Scope, regular.ID, repository.EnableVPNParams{
		Port: 8728, Username: "zyad-vpn-api", PasswordEncrypted: "enc:vpn2",
		Protocol: domain.VPNOpenVPN, PeerName: "t-" + uniqueSuffix(),
		Credential: repository.VPNCredential{PasswordSHA256: strings.Repeat("f", 64)},
	}); !errors.Is(err, mikrotik.ErrRouterNotFound) {
		t.Fatalf("other tenant enable err = %v, want ErrRouterNotFound", err)
	}
}

func TestVPNRotateRefusesRegularRouter(t *testing.T) {
	e := setupRouter(t)
	regular := e.create(t, e.tenants.A.Scope, "regular")
	_, err := vpnRepo(e).Rotate(e.ctx, e.tenants.A.Scope, regular.ID, repository.RotateVPNParams{
		Port: 8728, PasswordEncrypted: "x", Protocol: domain.VPNOpenVPN, PeerName: "t-" + uniqueSuffix(),
		Credential: repository.VPNCredential{PasswordSHA256: strings.Repeat("b", 64)},
	})
	if !errors.Is(err, mikrotik.ErrNotVPNRouter) {
		t.Fatalf("err = %v", err)
	}
}

func TestVPNRotateKeepsPortAndRestoresUsername(t *testing.T) {
	e := setupRouter(t)
	scope := e.tenants.A.Scope
	p := openVPNParams("defaults")
	p.Port = 8730
	r := createVPN(t, e, scope, p)
	rotated, err := vpnRepo(e).Rotate(e.ctx, scope, r.ID, repository.RotateVPNParams{
		Username: "zyad-vpn-api", PasswordEncrypted: "enc:new", Protocol: domain.VPNOpenVPN, PeerName: "t-" + uniqueSuffix(),
		Credential: repository.VPNCredential{PasswordSHA256: strings.Repeat("b", 64)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rotated.Port != 8730 || rotated.Username != "zyad-vpn-api" {
		t.Fatalf("port %d username %q", rotated.Port, rotated.Username)
	}
}

// Rotate and SoftDelete must lock the router row first, or they can deadlock.
func TestVPNRotateLocksRouterBeforePeer(t *testing.T) {
	e := setupRouter(t)
	scope := e.tenants.A.Scope
	r := createVPN(t, e, scope, openVPNParams("locks"))

	holder, err := e.db.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(e.ctx) }()
	if _, err := holder.Exec(e.ctx, "SELECT set_config('app.organization_id', $1, true)", scope.OrganizationID()); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := holder.QueryRow(e.ctx, `SELECT id FROM mikrotik_routers WHERE id = $1 FOR UPDATE`, r.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := vpnRepo(e).Rotate(e.ctx, scope, r.ID, repository.RotateVPNParams{
			Port: 8728, PasswordEncrypted: "enc:new", Protocol: domain.VPNOpenVPN, PeerName: "t-" + uniqueSuffix(),
			Credential: repository.VPNCredential{PasswordSHA256: strings.Repeat("b", 64)},
		})
		done <- err
	}()
	waiting := false
	for deadline := time.Now().Add(5 * time.Second); !waiting && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if err := e.db.QueryRow(e.ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%mikrotik_routers%')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	if !waiting {
		t.Fatal("Rotate did not wait for the router row")
	}
	// While Rotate waits for the router, the peer row must still be free.
	if err := holder.QueryRow(e.ctx, `SELECT router_id FROM mikrotik_router_vpns WHERE router_id = $1 FOR UPDATE NOWAIT`, r.ID).Scan(&id); err != nil {
		t.Errorf("peer row is locked before the router row: %v", err)
	}
	if err := holder.Rollback(e.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("rotate after release: %v", err)
	}
}

func TestVPNAddressPoolExhausted(t *testing.T) {
	e := setupRouter(t)
	scope := e.tenants.A.Scope
	existing := createVPN(t, e, scope, openVPNParams("last"))
	for _, c := range []struct {
		sequence string
		params   repository.CreateVPNRouterParams
	}{
		{"mikrotik_vpn_openvpn_seq", openVPNParams("full-ovpn")},
		{"mikrotik_vpn_wireguard_seq", wireGuardParams("full-wg")},
	} {
		var last int64
		var called bool
		if err := e.db.QueryRow(e.ctx, "SELECT last_value, is_called FROM "+c.sequence).Scan(&last, &called); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := e.db.Exec(e.ctx, "SELECT setval($1::regclass, $2, $3)", c.sequence, last, called); err != nil {
				t.Errorf("restore %s: %v", c.sequence, err)
			}
		})
		if _, err := e.db.Exec(e.ctx, "SELECT setval($1::regclass, 16382, true)", c.sequence); err != nil {
			t.Fatal(err)
		}
		if _, err := vpnRepo(e).CreateRouter(e.ctx, scope, c.params); !errors.Is(err, mikrotik.ErrVPNAddressExhausted) {
			t.Errorf("%s: err = %v", c.sequence, err)
		}
	}
	// Changing protocol needs a new address too; the old peer must survive the failure.
	wg := wireGuardParams("x")
	_, err := vpnRepo(e).Rotate(e.ctx, scope, existing.ID, repository.RotateVPNParams{
		Port: 8728, PasswordEncrypted: "x", Protocol: wg.Protocol, PeerName: wg.PeerName, Credential: wg.Credential,
	})
	if !errors.Is(err, mikrotik.ErrVPNAddressExhausted) {
		t.Errorf("rotate: err = %v", err)
	}
	if _, ok := activePeer(t, e, existing.VPN.PeerName); !ok {
		t.Error("peer must be unchanged after a failed rotate")
	}
}

func TestVPNRotateKeepsIsolirState(t *testing.T) {
	e := setupRouter(t)
	scope := e.tenants.A.Scope
	r := createVPN(t, e, scope, openVPNParams("iso"))
	oldPeer, oldAddr := r.VPN.PeerName, r.VPN.Address
	if err := e.repo.MarkSetup(e.ctx, scope, r.ID, true, "isolir", ""); err != nil {
		t.Fatal(err)
	}
	secretID := pairedSecret(t, e, scope, r.ID, "alice")
	if ok, err := secretRepo(e).MarkIsolated(e.ctx, scope, secretID, ""); err != nil || !ok {
		t.Fatal(ok, err)
	}

	wg := wireGuardParams("x")
	rotated, err := vpnRepo(e).Rotate(e.ctx, scope, r.ID, repository.RotateVPNParams{
		Port: 8729, PasswordEncrypted: "enc:new", Protocol: domain.VPNWireGuard,
		PeerName: wg.PeerName, Credential: wg.Credential, UpdatedBy: "",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rotated.VPN == nil || rotated.VPN.Protocol != domain.VPNWireGuard || rotated.VPN.Address == oldAddr {
		t.Fatalf("rotated vpn: %+v", rotated.VPN)
	}
	if !netip.MustParsePrefix("198.18.64.0/18").Contains(rotated.VPN.Address) {
		t.Fatalf("address not in wireguard range: %v", rotated.VPN.Address)
	}
	if rotated.Host != rotated.VPN.Address.String() || rotated.Port != 8729 || rotated.PasswordEncrypted != "enc:new" {
		t.Fatalf("router fields: %+v", rotated)
	}
	if !rotated.IsolirReady || rotated.IsolirReadyAt == nil {
		t.Fatalf("isolir_ready must survive rotation: %+v", rotated)
	}
	var state string
	scopedQuery(t, e, scope, `SELECT isolation_state FROM mikrotik_ppp_secrets WHERE id = $1`, []any{secretID}, &state)
	if state != "isolated" {
		t.Fatalf("secret state = %q", state)
	}
	if _, ok := activePeer(t, e, oldPeer); ok {
		t.Fatal("old peer must disappear from ActivePeers")
	}
	p, ok := activePeer(t, e, wg.PeerName)
	if !ok || p.Protocol != domain.VPNWireGuard || p.Address != rotated.VPN.Address ||
		p.Credential.WireGuardPublicKey != wg.Credential.WireGuardPublicKey || p.Credential.PasswordSHA256 != "" {
		t.Fatalf("new peer: %+v %v", p, ok)
	}
}

func TestVPNRotateSameProtocolKeepsAddress(t *testing.T) {
	e := setupRouter(t)
	scope := e.tenants.A.Scope
	r := createVPN(t, e, scope, openVPNParams("same"))
	repo := vpnRepo(e)
	// A live session must not survive a credential rotation.
	now := time.Now().UTC()
	if err := repo.SaveStatus(e.ctx, now, []repository.VPNPeerStatus{{Name: r.VPN.PeerName, Connected: true, LastSeenAt: &now}}); err != nil {
		t.Fatal(err)
	}

	newName := "t-" + uniqueSuffix()
	rotated, err := repo.Rotate(e.ctx, scope, r.ID, repository.RotateVPNParams{
		Port: 8728, PasswordEncrypted: "enc:new", Protocol: domain.VPNOpenVPN, PeerName: newName,
		Credential: repository.VPNCredential{PasswordSHA256: strings.Repeat("c", 64)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rotated.VPN.Address != r.VPN.Address || rotated.Host != r.Host {
		t.Fatalf("address changed: %v -> %v", r.VPN.Address, rotated.VPN.Address)
	}
	if rotated.VPN.PeerName != newName || rotated.VPN.Connected {
		t.Fatalf("rotated vpn: %+v", rotated.VPN)
	}
	if rotated.VPN.LastSeenAt != nil {
		t.Fatalf("last_seen_at must reset: %v", rotated.VPN.LastSeenAt)
	}
	if rotated.VPN.LastConnectedAt == nil {
		t.Fatal("last_connected_at may be kept")
	}
	got, err := repo.ByRouterIDs(e.ctx, scope, []string{r.ID}, now)
	if err != nil || got[r.ID].Connected {
		t.Fatalf("ByRouterIDs after rotate: %+v %v", got[r.ID], err)
	}
}

func TestVPNRotateRefusedForDeletedRouter(t *testing.T) {
	e := setupRouter(t)
	scope := e.tenants.A.Scope
	r := createVPN(t, e, scope, openVPNParams("gone"))
	if err := e.repo.SoftDelete(e.ctx, scope, r.ID, ""); err != nil {
		t.Fatal(err)
	}
	_, err := vpnRepo(e).Rotate(e.ctx, scope, r.ID, repository.RotateVPNParams{
		Port: 8728, PasswordEncrypted: "x", Protocol: domain.VPNOpenVPN, PeerName: "t-" + uniqueSuffix(),
		Credential: repository.VPNCredential{PasswordSHA256: strings.Repeat("b", 64)},
	})
	if !errors.Is(err, mikrotik.ErrRouterNotFound) {
		t.Fatalf("err = %v", err)
	}
	if _, ok := activePeer(t, e, r.VPN.PeerName); ok {
		t.Fatal("revoked peer must stay revoked")
	}
}

func TestVPNAddressesNeverReused(t *testing.T) {
	e := setupRouter(t)
	scope := e.tenants.A.Scope
	a := createVPN(t, e, scope, openVPNParams("first"))
	if err := e.repo.SoftDelete(e.ctx, scope, a.ID, ""); err != nil {
		t.Fatal(err)
	}
	b := createVPN(t, e, scope, openVPNParams("second"))
	if a.VPN.Address == b.VPN.Address {
		t.Fatalf("address %v reused", a.VPN.Address)
	}
}

func TestSoftDeleteRevokesPeer(t *testing.T) {
	e := setupRouter(t)
	scope := e.tenants.A.Scope
	r := createVPN(t, e, scope, openVPNParams("del"))
	if _, ok := activePeer(t, e, r.VPN.PeerName); !ok {
		t.Fatal("peer must be active before delete")
	}
	if err := e.repo.SoftDelete(e.ctx, scope, r.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := activePeer(t, e, r.VPN.PeerName); ok {
		t.Fatal("peer must be revoked after SoftDelete")
	}
	got, err := vpnRepo(e).ByRouterIDs(e.ctx, scope, []string{r.ID}, time.Now().UTC())
	if err != nil || len(got) != 0 {
		t.Fatalf("revoked peer must not be listed: %v %v", got, err)
	}
}

func TestSoftDeleteRefusedKeepsPeer(t *testing.T) {
	e := setupRouter(t)
	scope := e.tenants.A.Scope
	r := createVPN(t, e, scope, openVPNParams("keep"))
	secretID := pairedSecret(t, e, scope, r.ID, "alice")
	if ok, err := secretRepo(e).MarkIsolated(e.ctx, scope, secretID, ""); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := e.repo.SoftDelete(e.ctx, scope, r.ID, ""); !errors.Is(err, mikrotik.ErrRouterHasIsolatedSecrets) {
		t.Fatalf("err = %v", err)
	}
	if _, ok := activePeer(t, e, r.VPN.PeerName); !ok {
		t.Fatal("peer must stay active when delete is refused")
	}
}

func TestSoftDeleteOtherTenantKeepsPeer(t *testing.T) {
	e := setupRouter(t)
	r := createVPN(t, e, e.tenants.A.Scope, openVPNParams("foreign"))
	if err := e.repo.SoftDelete(e.ctx, e.tenants.B.Scope, r.ID, ""); !errors.Is(err, mikrotik.ErrRouterNotFound) {
		t.Fatalf("err = %v", err)
	}
	if _, ok := activePeer(t, e, r.VPN.PeerName); !ok {
		t.Fatal("peer must stay active")
	}
}

func TestVPNStatusExpires(t *testing.T) {
	e := setupRouter(t)
	scope := e.tenants.A.Scope
	r := createVPN(t, e, scope, openVPNParams("stat"))
	repo := vpnRepo(e)
	at := time.Now().UTC().Truncate(time.Second)
	seen := at.Add(-time.Second)
	if err := repo.SaveStatus(e.ctx, at, []repository.VPNPeerStatus{
		{Name: r.VPN.PeerName, Connected: true, LastSeenAt: &seen},
		{Name: "unknown-peer", Connected: true},
	}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		after time.Duration
		want  bool
	}{{0, true}, {59 * time.Second, true}, {61 * time.Second, false}}
	for _, c := range cases {
		got, err := repo.ByRouterIDs(e.ctx, scope, []string{r.ID}, at.Add(c.after))
		if err != nil {
			t.Fatal(err)
		}
		if got[r.ID].Connected != c.want {
			t.Fatalf("after %v: connected = %v, want %v", c.after, got[r.ID].Connected, c.want)
		}
	}
	got, _ := repo.ByRouterIDs(e.ctx, scope, []string{r.ID}, at)
	if got[r.ID].LastSeenAt == nil || !got[r.ID].LastSeenAt.Equal(seen) {
		t.Fatalf("last seen = %v, want %v", got[r.ID].LastSeenAt, seen)
	}
}

func TestVPNSaveStatusTracksTransitions(t *testing.T) {
	e := setupRouter(t)
	scope := e.tenants.A.Scope
	r := createVPN(t, e, scope, openVPNParams("trans"))
	repo := vpnRepo(e)
	t0 := time.Now().UTC().Truncate(time.Second)

	if err := repo.SaveStatus(e.ctx, t0, []repository.VPNPeerStatus{{Name: r.VPN.PeerName, Connected: false}}); err != nil {
		t.Fatal(err)
	}
	got, _ := repo.ByRouterIDs(e.ctx, scope, []string{r.ID}, t0)
	if got[r.ID].LastConnectedAt != nil || got[r.ID].Connected {
		t.Fatalf("not yet connected: %+v", got[r.ID])
	}

	t1 := t0.Add(10 * time.Second)
	if err := repo.SaveStatus(e.ctx, t1, []repository.VPNPeerStatus{{Name: r.VPN.PeerName, Connected: true}}); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.ByRouterIDs(e.ctx, scope, []string{r.ID}, t1)
	if !got[r.ID].Connected || got[r.ID].LastConnectedAt == nil || !got[r.ID].LastConnectedAt.Equal(t1) {
		t.Fatalf("after connect: %+v", got[r.ID])
	}

	// Staying connected does not move last_connected_at; going down keeps it.
	t2 := t1.Add(10 * time.Second)
	if err := repo.SaveStatus(e.ctx, t2, []repository.VPNPeerStatus{{Name: r.VPN.PeerName, Connected: true}}); err != nil {
		t.Fatal(err)
	}
	t3 := t2.Add(10 * time.Second)
	if err := repo.SaveStatus(e.ctx, t3, []repository.VPNPeerStatus{{Name: r.VPN.PeerName, Connected: false}}); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.ByRouterIDs(e.ctx, scope, []string{r.ID}, t3)
	if got[r.ID].Connected || got[r.ID].LastConnectedAt == nil || !got[r.ID].LastConnectedAt.Equal(t1) {
		t.Fatalf("after disconnect: %+v", got[r.ID])
	}
}

func TestVPNSaveStatusIgnoresRevokedPeer(t *testing.T) {
	e := setupRouter(t)
	scope := e.tenants.A.Scope
	r := createVPN(t, e, scope, openVPNParams("rev"))
	if err := e.repo.SoftDelete(e.ctx, scope, r.ID, ""); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := vpnRepo(e).SaveStatus(e.ctx, now, []repository.VPNPeerStatus{{Name: r.VPN.PeerName, Connected: true}}); err != nil {
		t.Fatal(err)
	}
	var connected bool
	if err := e.db.QueryRow(e.ctx, `SELECT connected FROM mikrotik_router_vpns WHERE router_id = $1`, r.ID).Scan(&connected); err != nil || connected {
		t.Fatalf("revoked peer status must not change: %v %v", connected, err)
	}
}

// scopedQuery reads one row of an RLS table inside a transaction scoped to the tenant.
func scopedQuery(t *testing.T, e routerEnv, scope coretenant.Scope, query string, args []any, dest ...any) {
	t.Helper()
	tx, err := e.db.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(e.ctx)
	if _, err := tx.Exec(e.ctx, "SELECT set_config('app.organization_id', $1, true)", scope.OrganizationID()); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(e.ctx, query, args...).Scan(dest...); err != nil {
		t.Fatalf("scoped query: %v", err)
	}
}
