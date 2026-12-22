package service

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"regexp"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/config"
	corecrypto "zyad.cloud/internal/core/crypto"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/mikrotik"
	"zyad.cloud/internal/modules/mikrotik/domain"
	"zyad.cloud/internal/modules/mikrotik/repository"
)

const testRouterID = "00000000-0000-0000-0000-0000000000f1"

// fakeVPNRepo records what the service asks to store.
type fakeVPNRepo struct {
	creates  []repository.CreateVPNRouterParams
	enables  []repository.EnableVPNParams
	rotates  []repository.RotateVPNParams
	port     int // current port of the stored router
	err      error
	peers    []repository.VPNPeer
	statuses []repository.VPNPeerStatus
	statusAt time.Time
}

func (f *fakeVPNRepo) router(name, peer string, protocol domain.VPNProtocol, port int) domain.Router {
	addr := netip.MustParseAddr("198.18.0.77")
	if protocol == domain.VPNWireGuard {
		addr = netip.MustParseAddr("198.18.64.77")
	}
	return domain.Router{ID: testRouterID, Name: name, Host: addr.String(), Port: port,
		VPN: &domain.RouterVPN{RouterID: testRouterID, Protocol: protocol, Address: addr, PeerName: peer}}
}

func (f *fakeVPNRepo) CreateRouter(_ context.Context, _ coretenant.Scope, p repository.CreateVPNRouterParams) (domain.Router, error) {
	f.creates = append(f.creates, p)
	if f.err != nil {
		return domain.Router{}, f.err
	}
	return f.router(p.Name, p.PeerName, p.Protocol, p.Port), nil
}

func (f *fakeVPNRepo) Enable(_ context.Context, _ coretenant.Scope, _ string, p repository.EnableVPNParams) (domain.Router, error) {
	f.enables = append(f.enables, p)
	if f.err != nil {
		return domain.Router{}, f.err
	}
	port := p.Port
	if port == 0 {
		port = f.port
	}
	return f.router("Edge", p.PeerName, p.Protocol, port), nil
}

func (f *fakeVPNRepo) Rotate(_ context.Context, _ coretenant.Scope, _ string, p repository.RotateVPNParams) (domain.Router, error) {
	f.rotates = append(f.rotates, p)
	if f.err != nil {
		return domain.Router{}, f.err
	}
	port := p.Port
	if port == 0 {
		port = f.port
	}
	return f.router("Edge", p.PeerName, p.Protocol, port), nil
}

func (f *fakeVPNRepo) ByRouterIDs(context.Context, coretenant.Scope, []string, time.Time) (map[string]domain.RouterVPN, error) {
	return nil, nil
}

func (f *fakeVPNRepo) ActivePeers(context.Context) ([]repository.VPNPeer, error) {
	return f.peers, f.err
}

func (f *fakeVPNRepo) SaveStatus(_ context.Context, now time.Time, s []repository.VPNPeerStatus) error {
	f.statusAt, f.statuses = now, s
	return f.err
}

func vpnConfig() config.MikrotikVPNConfig {
	return config.MikrotikVPNConfig{
		Enabled: true, Endpoint: "vpn.example.test", OpenVPNPort: 1194, WireGuardPort: 51820,
		WireGuardPubKey: strings.Repeat("H", 43) + "=", HubToken: "hub-token-that-must-never-leave-the-api",
	}
}

func newVPNTest(t *testing.T) (*VPNService, *fakeVPNRepo, *fakeRepo) {
	t.Helper()
	repo, audit := &fakeVPNRepo{port: 8728}, newFakeRepo()
	return NewVPNService(vpnConfig(), testCAPEM, testSecret, repo, audit), repo, audit
}

func isInvalid(err error) bool {
	var inv *mikrotik.InvalidInputError
	return errors.As(err, &inv)
}

func TestCreateChoosesProtocol(t *testing.T) {
	for _, c := range []struct {
		version, protocol string
		want              domain.VPNProtocol // "" = rejected
	}{
		{"v6", "", domain.VPNOpenVPN}, {"v6", "openvpn", domain.VPNOpenVPN}, {"v7", "", domain.VPNWireGuard},
		{"v7", "wireguard", domain.VPNWireGuard}, {"v7", "openvpn", domain.VPNOpenVPN},
		{"v6", "wireguard", ""}, {"v5", "", ""}, {"", "", ""}, {"v7", "sstp", ""},
	} {
		svc, repo, _ := newVPNTest(t)
		got, err := svc.Create(context.Background(), testScope(t), VPNCreateInput{Name: "Edge", Version: c.version, Protocol: c.protocol})
		if c.want == "" {
			if !isInvalid(err) || len(repo.creates) != 0 {
				t.Errorf("%+v: err = %v, stored %d", c, err, len(repo.creates))
			}
			continue
		}
		if err != nil || repo.creates[0].Protocol != c.want || got.Router.VPN.Protocol != c.want {
			t.Errorf("%+v: %v %+v", c, err, repo.creates)
			continue
		}
		// The script is for the requested version, tunnel and the allocated address.
		if !strings.Contains(got.Script, "RouterOS "+c.version+",") {
			t.Errorf("%+v: wrong version in script", c)
		}
		if wg := strings.Contains(unpack(t, got.Script), "address=198.18.64.77/32 network=198.18.64.1 "); wg != (c.want == domain.VPNWireGuard) {
			t.Errorf("%+v: wireguard address in script = %v", c, wg)
		}
	}
}

func TestCreateDefaultsPort(t *testing.T) {
	svc, repo, _ := newVPNTest(t)
	got, err := svc.Create(context.Background(), testScope(t), VPNCreateInput{Name: "Edge", Version: "v7"})
	if err != nil || repo.creates[0].Port != 8728 || !strings.Contains(unpack(t, got.Script), "dst-port=8728 ") {
		t.Fatalf("default port: %v %+v", err, repo.creates)
	}
	for _, port := range []int{70000, -1} {
		if _, err := svc.Create(context.Background(), testScope(t), VPNCreateInput{Name: "Edge", Version: "v7", Port: port}); !isInvalid(err) {
			t.Errorf("port %d: err = %v", port, err)
		}
	}
	if len(repo.creates) != 1 {
		t.Fatal("rejected input must not be stored")
	}
}

func TestCreateValidatesName(t *testing.T) {
	svc, repo, _ := newVPNTest(t)
	for _, name := range []string{"", "  ", strings.Repeat("x", 101)} {
		if _, err := svc.Create(context.Background(), testScope(t), VPNCreateInput{Name: name, Version: "v7"}); !isInvalid(err) {
			t.Errorf("name %q: err = %v", name, err)
		}
	}
	if _, err := svc.Create(context.Background(), testScope(t), VPNCreateInput{Name: " Edge ", Version: "v7"}); err != nil || repo.creates[0].Name != "Edge" {
		t.Fatalf("trim: %v %+v", err, repo.creates)
	}
}

var (
	apiPasswordRe  = regexp.MustCompile(`/user add name=zyad-vpn-api .* password="([0-9a-f]{32})"`)
	ovpnPasswordRe = regexp.MustCompile(`user=(\S+) password="([0-9a-f]{32})"`)
	privateKeyRe   = regexp.MustCompile(`private-key="([^"]+)"`)
)

func scriptMatch(t *testing.T, re *regexp.Regexp, script string, group int) string {
	t.Helper()
	m := re.FindStringSubmatch(script)
	if m == nil {
		t.Fatalf("script does not match %s", re)
	}
	return m[group]
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

func TestCreateStoresNoPlainSecrets(t *testing.T) {
	logs := captureLogs(t)
	for _, protocol := range []string{"openvpn", "wireguard"} {
		svc, repo, audit := newVPNTest(t)
		got, err := svc.Create(context.Background(), testScope(t), VPNCreateInput{Name: "Edge", Version: "v7", Protocol: protocol, ActorUserID: testActor})
		if err != nil {
			t.Fatal(err)
		}
		p := repo.creates[0]
		apiPassword := scriptMatch(t, apiPasswordRe, unpack(t, got.Script), 1)
		if plain, err := corecrypto.DecryptSecret(testSecret, p.PasswordEncrypted); err != nil || plain != apiPassword {
			t.Fatalf("stored API password does not decrypt to the script password: %v", err)
		}
		if p.Username != "zyad-vpn-api" || p.CreatedBy != testActor {
			t.Errorf("params: %+v", p)
		}
		secrets := []string{apiPassword}
		if protocol == "openvpn" {
			if scriptMatch(t, ovpnPasswordRe, unpack(t, got.Script), 1) != p.PeerName {
				t.Error("script user must be the stored peer name")
			}
			pw := scriptMatch(t, ovpnPasswordRe, unpack(t, got.Script), 2)
			sum := sha256.Sum256([]byte(pw))
			if p.Credential != (repository.VPNCredential{PasswordSHA256: hex.EncodeToString(sum[:])}) {
				t.Errorf("credential: %+v", p.Credential)
			}
			secrets = append(secrets, pw)
		} else {
			priv := scriptMatch(t, privateKeyRe, unpack(t, got.Script), 1)
			raw, err := base64.StdEncoding.DecodeString(priv)
			if err != nil {
				t.Fatal(err)
			}
			key, err := ecdh.X25519().NewPrivateKey(raw)
			if err != nil {
				t.Fatal(err)
			}
			want := repository.VPNCredential{WireGuardPublicKey: base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())}
			if p.Credential != want {
				t.Errorf("credential: %+v", p.Credential)
			}
			secrets = append(secrets, priv)
		}
		if len(audit.audits) != 1 || audit.audits[0].TargetID != testRouterID || audit.audits[0].ActorUserID != testActor {
			t.Fatalf("audit: %+v", audit.audits)
		}
		for where, text := range map[string]string{
			"params": fmt.Sprintf("%+v", p), "audit": fmt.Sprintf("%+v", audit.audits), "router": fmt.Sprintf("%+v %+v", got.Router, got.Router.VPN), "logs": logs.String(),
		} {
			for _, s := range append(secrets, vpnConfig().HubToken) {
				if strings.Contains(text, s) {
					t.Errorf("%s: secret found in %s", protocol, where)
				}
			}
		}
		if strings.Contains(unpack(t, got.Script), vpnConfig().HubToken) {
			t.Error("hub token in script")
		}
		if text := fmt.Sprintf("%+v", audit.audits); strings.Contains(text, p.PeerName) || strings.Contains(text, p.PasswordEncrypted) {
			t.Error("audit must not name the peer or the ciphertext")
		}
	}
}

func TestVPNDisabled(t *testing.T) {
	repo, audit := &fakeVPNRepo{}, newFakeRepo()
	svc := NewVPNService(config.MikrotikVPNConfig{}, "", testSecret, repo, audit)
	if svc.Enabled() {
		t.Fatal("Enabled() = true")
	}
	if _, err := svc.Create(context.Background(), testScope(t), VPNCreateInput{Name: "Edge", Version: "v7"}); !errors.Is(err, mikrotik.ErrVPNDisabled) {
		t.Errorf("create: %v", err)
	}
	if _, err := svc.Enable(context.Background(), testScope(t), testRouterID, VPNRotateInput{Version: "v6"}); !errors.Is(err, mikrotik.ErrVPNDisabled) {
		t.Errorf("enable: %v", err)
	}
	if _, err := svc.Rotate(context.Background(), testScope(t), testRouterID, VPNRotateInput{Version: "v7"}); !errors.Is(err, mikrotik.ErrVPNDisabled) {
		t.Errorf("rotate: %v", err)
	}
	if len(repo.creates)+len(repo.enables)+len(repo.rotates)+len(audit.audits) != 0 {
		t.Error("a disabled service must not write")
	}
}

// A hub that cannot produce a valid script must not leave a router behind.
func TestCreateRendersBeforeStoring(t *testing.T) {
	repo := &fakeVPNRepo{}
	svc := NewVPNService(vpnConfig(), "not a certificate", testSecret, repo, newFakeRepo())
	if _, err := svc.Create(context.Background(), testScope(t), VPNCreateInput{Name: "Edge", Version: "v6"}); err == nil || isInvalid(err) {
		t.Fatalf("err = %v", err)
	}
	if _, err := svc.Rotate(context.Background(), testScope(t), testRouterID, VPNRotateInput{Version: "v6"}); err == nil {
		t.Fatal("rotate must fail")
	}
	if len(repo.creates)+len(repo.rotates) != 0 {
		t.Fatal("nothing may be stored")
	}
}

func TestVPNStoreErrors(t *testing.T) {
	logs := captureLogs(t)
	svc, repo, audit := newVPNTest(t)
	for _, want := range []error{mikrotik.ErrRouterNameTaken, mikrotik.ErrVPNAddressExhausted, mikrotik.ErrRouterNotFound, mikrotik.ErrNotVPNRouter, mikrotik.ErrAlreadyVPNRouter} {
		repo.err = want
		if _, err := svc.Create(context.Background(), testScope(t), VPNCreateInput{Name: "Edge", Version: "v7"}); !errors.Is(err, want) {
			t.Errorf("create: got %v, want %v", err, want)
		}
		if _, err := svc.Enable(context.Background(), testScope(t), testRouterID, VPNRotateInput{Version: "v6"}); !errors.Is(err, want) {
			t.Errorf("enable: got %v, want %v", err, want)
		}
		if _, err := svc.Rotate(context.Background(), testScope(t), testRouterID, VPNRotateInput{Version: "v7"}); !errors.Is(err, want) {
			t.Errorf("rotate: got %v, want %v", err, want)
		}
	}
	repo.err = errors.New("raw driver text")
	if _, err := svc.Create(context.Background(), testScope(t), VPNCreateInput{Name: "Edge", Version: "v7"}); err == nil || strings.Contains(err.Error(), "raw driver") {
		t.Errorf("raw error leaked: %v", err)
	}
	last := repo.creates[len(repo.creates)-1]
	if strings.Contains(logs.String(), last.PasswordEncrypted) {
		t.Error("ciphertext logged")
	}
	if len(audit.audits) != 0 {
		t.Error("failed writes must not be audited")
	}
}

func TestRotateReplacesEverySecret(t *testing.T) {
	for _, version := range []string{"v6", "v7"} {
		svc, repo, audit := newVPNTest(t)
		in := VPNRotateInput{Version: version, Port: 8729, ActorUserID: testActor}
		first, err := svc.Rotate(context.Background(), testScope(t), testRouterID, in)
		if err != nil {
			t.Fatal(err)
		}
		second, err := svc.Rotate(context.Background(), testScope(t), testRouterID, in)
		if err != nil {
			t.Fatal(err)
		}
		a, b := repo.rotates[0], repo.rotates[1]
		if a.PeerName == b.PeerName || a.Credential == b.Credential || a.PasswordEncrypted == b.PasswordEncrypted {
			t.Errorf("%s: stored values repeat", version)
		}
		if scriptMatch(t, apiPasswordRe, unpack(t, first.Script), 1) == scriptMatch(t, apiPasswordRe, unpack(t, second.Script), 1) {
			t.Errorf("%s: API password repeats", version)
		}
		if b.Port != 8729 || b.Username != "zyad-vpn-api" || b.UpdatedBy != testActor || !strings.Contains(unpack(t, second.Script), "dst-port=8729 ") {
			t.Errorf("%s: params %+v", version, b)
		}
		if len(audit.audits) != 2 || audit.audits[0].Event == "router.created" {
			t.Errorf("%s: audits %+v", version, audit.audits)
		}
		if plain, err := corecrypto.DecryptSecret(testSecret, b.PasswordEncrypted); err != nil || plain != scriptMatch(t, apiPasswordRe, unpack(t, second.Script), 1) {
			t.Errorf("%s: stored API password differs from script: %v", version, err)
		}
	}
}

func TestEnableMigratesRouterAndAuditsWithoutSecrets(t *testing.T) {
	logs := captureLogs(t)
	svc, repo, audit := newVPNTest(t)
	repo.port = 8731
	got, err := svc.Enable(context.Background(), testScope(t), testRouterID, VPNRotateInput{Version: "v6", ActorUserID: testActor})
	if err != nil {
		t.Fatal(err)
	}
	if len(repo.enables) != 1 || repo.enables[0].Protocol != domain.VPNOpenVPN || repo.enables[0].Username != "zyad-vpn-api" {
		t.Fatalf("enables: %+v", repo.enables)
	}
	if got.Router.Port != 8731 || !strings.Contains(unpack(t, got.Script), "dst-port=8731 ") {
		t.Fatalf("port must stay the router's current port: %+v", got.Router)
	}
	if len(audit.audits) != 1 || audit.audits[0].Event != "router.vpn_enabled" || audit.audits[0].TargetID != testRouterID {
		t.Fatalf("audits: %+v", audit.audits)
	}
	apiPassword := scriptMatch(t, apiPasswordRe, unpack(t, got.Script), 1)
	ovpnPassword := scriptMatch(t, ovpnPasswordRe, unpack(t, got.Script), 2)
	for _, secret := range []string{apiPassword, ovpnPassword, repo.enables[0].PeerName, repo.enables[0].PasswordEncrypted} {
		if strings.Contains(fmt.Sprintf("%+v", audit.audits), secret) || strings.Contains(logs.String(), secret) {
			t.Errorf("secret %q leaked into audit or logs", secret)
		}
	}
	if _, err := svc.Enable(context.Background(), testScope(t), "nope", VPNRotateInput{Version: "v6"}); !errors.Is(err, mikrotik.ErrRouterNotFound) {
		t.Errorf("bad id err = %v", err)
	}
	if _, err := svc.Enable(context.Background(), testScope(t), testRouterID, VPNRotateInput{Version: "v6", Protocol: "wireguard"}); !isInvalid(err) {
		t.Errorf("v6 wireguard err = %v", err)
	}
}

func TestRotateDefaults(t *testing.T) {
	svc, repo, _ := newVPNTest(t)
	repo.port = 8730
	got, err := svc.Rotate(context.Background(), testScope(t), testRouterID, VPNRotateInput{Version: "v7"})
	if err != nil {
		t.Fatal(err)
	}
	if repo.rotates[0].Protocol != domain.VPNWireGuard || got.Router.Port != 8730 || !strings.Contains(unpack(t, got.Script), "dst-port=8730 ") {
		t.Fatalf("port must stay the current one: %+v", got.Router)
	}
	if _, err := svc.Rotate(context.Background(), testScope(t), testRouterID, VPNRotateInput{Version: "v6", Protocol: "wireguard"}); !isInvalid(err) {
		t.Errorf("err = %v", err)
	}
	if _, err := svc.Rotate(context.Background(), testScope(t), testRouterID, VPNRotateInput{Version: "v7", Port: 70000}); !isInvalid(err) {
		t.Errorf("err = %v", err)
	}
	if _, err := svc.Rotate(context.Background(), testScope(t), "nope", VPNRotateInput{Version: "v7"}); !errors.Is(err, mikrotik.ErrRouterNotFound) {
		t.Errorf("err = %v", err)
	}
	if len(repo.rotates) != 1 {
		t.Error("rejected input must not be stored")
	}
}

func TestPeerNameIsOpaque(t *testing.T) {
	svc, repo, _ := newVPNTest(t)
	if _, err := svc.Create(context.Background(), testScope(t), VPNCreateInput{Name: "Edge", Version: "v7"}); err != nil {
		t.Fatal(err)
	}
	name := repo.creates[0].PeerName
	if !regexp.MustCompile(`^r-[a-z0-9]{20}$`).MatchString(name) || strings.Contains(name, "edge") || strings.Contains(name, "acme") {
		t.Errorf("peer name = %q", name)
	}
}

func TestVPNPeersAndStatus(t *testing.T) {
	svc, repo, _ := newVPNTest(t)
	repo.peers = []repository.VPNPeer{{Name: "r-x"}}
	if got, err := svc.Peers(context.Background()); err != nil || len(got) != 1 || got[0].Name != "r-x" {
		t.Fatalf("peers: %v %v", got, err)
	}
	if err := svc.SaveStatus(context.Background(), []repository.VPNPeerStatus{{Name: "r-x", Connected: true}}); err != nil {
		t.Fatal(err)
	}
	if len(repo.statuses) != 1 || repo.statusAt.Location() != time.UTC || time.Since(repo.statusAt) > time.Minute {
		t.Fatalf("status: %+v at %v", repo.statuses, repo.statusAt)
	}
}
