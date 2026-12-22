//go:build mikrotikvpnlab

package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"zyad.cloud/internal/config"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/mikrotik/domain"
	"zyad.cloud/internal/modules/mikrotik/repository"
	pmk "zyad.cloud/internal/platform/mikrotik"
)

// VPN onboarding against real RouterOS. Runs only inside scripts/vpnlab/run.sh,
// which prepares hub, backend and the network namespaces:
//
//	scripts/vpnlab/run.sh v6 | v7 | v7-openvpn [-test.run ...]
//
// The process sits in the backend's namespace and plays the API for vpnagent.
// Router 1 is the tenant's router, router 2 belongs to another tenant.

const (
	labConnectLimit = 30 * time.Second // paste -> API reachable
	labRevokeLimit  = 15 * time.Second
	labRestartLimit = 60 * time.Second // hub back -> API reachable
	labEndpoint     = "vpn.lab.test"

	msgDone    = "ZYAD: selesai"
	msgCleaned = "ZYAD: pembersihan selesai"
)

// labStore is the database: VPN peers here, routers in fakeRepo.
type labStore struct {
	*fakeRepo
	mu       sync.Mutex
	next     map[domain.VPNProtocol]netip.Addr
	peers    map[string]repository.VPNPeer // by router id
	status   map[string]repository.VPNPeerStatus
	statusAt time.Time
	token    string // of the hub agent
}

func (s *labStore) store(id string, protocol domain.VPNProtocol, name string, cred repository.VPNCredential) netip.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	addr := s.peers[id].Address
	if s.peers[id].Protocol != protocol {
		addr = s.next[protocol]
		s.next[protocol] = addr.Next()
	}
	s.peers[id] = repository.VPNPeer{Name: name, Protocol: protocol, Address: addr, Credential: cred}
	return addr
}

func (s *labStore) CreateRouter(_ context.Context, scope coretenant.Scope, p repository.CreateVPNRouterParams) (domain.Router, error) {
	r, err := s.Create(context.Background(), scope, repository.CreateRouterParams{
		Name: p.Name, Port: p.Port, APIType: pmk.APITypeBinary, Username: p.Username, PasswordEncrypted: p.PasswordEncrypted,
	})
	if err != nil {
		return r, err
	}
	r.Host = s.store(r.ID, p.Protocol, p.PeerName, p.Credential).String()
	s.routers[r.ID] = r
	return r, nil
}

func (s *labStore) Enable(_ context.Context, _ coretenant.Scope, id string, p repository.EnableVPNParams) (domain.Router, error) {
	r := s.routers[id]
	r.APIType, r.UseTLS, r.TLSFingerprint = pmk.APITypeBinary, false, ""
	if p.Port != 0 {
		r.Port = p.Port
	}
	r.Username, r.PasswordEncrypted = p.Username, p.PasswordEncrypted
	r.Host = s.store(id, p.Protocol, p.PeerName, p.Credential).String()
	s.routers[id] = r
	return r, nil
}

func (s *labStore) Rotate(_ context.Context, _ coretenant.Scope, id string, p repository.RotateVPNParams) (domain.Router, error) {
	r := s.routers[id]
	r.Username, r.PasswordEncrypted = p.Username, p.PasswordEncrypted
	r.Host = s.store(id, p.Protocol, p.PeerName, p.Credential).String()
	s.routers[id] = r
	return r, nil
}

func (s *labStore) ByRouterIDs(_ context.Context, _ coretenant.Scope, ids []string, _ time.Time) (map[string]domain.RouterVPN, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]domain.RouterVPN{}
	for _, id := range ids {
		if p, ok := s.peers[id]; ok {
			out[id] = domain.RouterVPN{RouterID: id, Protocol: p.Protocol, Address: p.Address, PeerName: p.Name, Connected: s.status[p.Name].Connected}
		}
	}
	return out, nil
}

func (s *labStore) ActivePeers(context.Context) ([]repository.VPNPeer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []repository.VPNPeer
	for _, p := range s.peers {
		out = append(out, p)
	}
	return out, nil
}

func (s *labStore) SaveStatus(_ context.Context, now time.Time, statuses []repository.VPNPeerStatus) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statusAt = now
	s.status = map[string]repository.VPNPeerStatus{}
	for _, st := range statuses {
		s.status[st.Name] = st
	}
	return nil
}

func (s *labStore) revoke(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.peers, id)
}

type vpnLab struct {
	t        *testing.T
	work     string
	major    int // of the variant
	image    string
	protocol domain.VPNProtocol
	backend  string // address of the backend on wg0

	store   *labStore
	vpn     *VPNService
	routers *RouterService
}

func labCommand(t *testing.T, timeout time.Duration, stdin string, name string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// ctl breaks or repairs a part of the lab, see run.sh.
func (l *vpnLab) ctl(args ...string) string {
	l.t.Helper()
	out, err := labCommand(l.t, 40*time.Second, "", os.Getenv("VPNLAB_CTL"), append([]string{"ctl"}, args...)...)
	if err != nil {
		l.t.Fatalf("ctl %v: %v\n%s", args, err, out)
	}
	return out
}

func labWANAddress(router int) string { return fmt.Sprintf("10.99.0.1%d", router) }

// target is what ros.py connects to: the serial console or an SSH terminal.
func (l *vpnLab) target(router int, ssh bool) string {
	if ssh {
		return "ssh:" + labWANAddress(router)
	}
	return filepath.Join(l.work, fmt.Sprintf("r%d.sock", router))
}

func (l *vpnLab) ros(router int, ssh bool, stdin string, args ...string) string {
	l.t.Helper()
	out, err := labCommand(l.t, 3*time.Minute, stdin, "python3", append([]string{os.Getenv("VPNLAB_ROS"), l.target(router, ssh)}, args...)...)
	if err != nil {
		l.t.Fatalf("router %d %v: %v\n%s", router, args[:1], err, labTail(out))
	}
	return out
}

func labTail(s string) string {
	if len(s) > 1500 {
		return "..." + s[len(s)-1500:]
	}
	return s
}

// paste types a script into a terminal and requires the last thing the router
// printed to start with want.
func (l *vpnLab) paste(router int, ssh bool, script, want string) {
	l.t.Helper()
	out := strings.TrimSpace(l.ros(router, ssh, script, "paste"))
	lines := strings.Split(out, "\n")
	if len(lines) < 2 || !strings.HasPrefix(lines[len(lines)-2], want) {
		l.t.Fatalf("router %d: want %q as the last message, terminal shows:\n%s", router, want, labTail(out))
	}
}

// admin runs a command as the owner, over SSH on the router's WAN side.
func (l *vpnLab) admin(router int, command string) string {
	l.t.Helper()
	out, err := labCommand(l.t, time.Minute, "", "ssh", "-n", "-F", "/dev/null", "-o", "UserKnownHostsFile=/dev/null",
		"-o", "StrictHostKeyChecking=no", "-o", "HostKeyAlgorithms=+ssh-rsa", "-o", "PubkeyAuthentication=no",
		"-o", "LogLevel=ERROR", "admin@"+labWANAddress(router), command)
	if err != nil {
		l.t.Fatalf("router %d: %s: %v\n%s", router, command, err, out)
	}
	return strings.ReplaceAll(out, "\r", "")
}

// Everything that differs without anybody changing the configuration. A row may
// continue on lines indented deeper than the next row, which must not go with it.
var labVolatile = regexp.MustCompile(`(?m)^# .*$|last-logged-in=\S+( [0-9:]+)?|expires-after=\S+|^.*(type="?directory|\.info|D [ c]*name=).*(\n {4,}\S.*)*$`)

// Row numbers: newer v7 lists live connections between the services.
var labNumbering = regexp.MustCompile(`(?m)^ *\d+ |^\s*\n`)

// snapshot is the whole configuration, including what /export leaves out.
func (l *vpnLab) snapshot(router int) string {
	l.t.Helper()
	out := l.admin(router, strings.Join([]string{"/export", "/user print detail", "/user group print detail", "/ip service print detail",
		"/certificate print detail", "/file print detail", "/system script environment print"}, "; "))
	return labNumbering.ReplaceAllString(labVolatile.ReplaceAllString(out, ""), "")
}

func (l *vpnLab) sameAs(router int, before, what string) {
	l.t.Helper()
	after := l.snapshot(router)
	if after == before {
		return
	}
	old := map[string]bool{}
	for _, line := range strings.Split(before, "\n") {
		old[line] = true
	}
	now := map[string]bool{}
	var diff strings.Builder
	for _, line := range strings.Split(after, "\n") {
		now[line] = true
		if !old[line] {
			diff.WriteString("+ " + line + "\n")
		}
	}
	for _, line := range strings.Split(before, "\n") {
		if !now[line] {
			diff.WriteString("- " + line + "\n")
		}
	}
	l.t.Fatalf("%s: router %d changed:\n%s", what, router, diff.String())
}

// objects counts what the scripts create.
func (l *vpnLab) objects(router int) string {
	l.t.Helper()
	cmd := `:put ([:len [/interface find where comment="zyad-vpn"]] . " " . [:len [/ip address find where comment="zyad-vpn"]] . " " . ` +
		`[:len [/user find where name="zyad-vpn-api"]] . " " . [:len [/user group find where name="zyad-vpn-api"]] . " " . ` +
		`[:len [/ip firewall filter find where comment="zyad-vpn"]] . " " . [:len [/certificate find where name~"zyad"]] . " " . [:len [/file find where name~"zyad"]])`
	return strings.TrimSpace(l.admin(router, cmd))
}

func (l *vpnLab) wantObjects(protocol domain.VPNProtocol) string {
	if protocol == domain.VPNWireGuard {
		return "1 1 1 1 1 0 0"
	}
	return "1 0 1 1 1 1 0"
}

// apiAddresses returns "<disabled> <allowed addresses>" of the API service.
func (l *vpnLab) apiAddresses(router int) string {
	l.t.Helper()
	key := "address"
	if strings.Contains(l.admin(router, "/ip service print detail"), "available-from") {
		key = "available-from"
	}
	return strings.TrimSpace(l.admin(router, `:put ([:tostr [/ip service get api disabled]] . " " . [:tostr [/ip service get api `+key+`]])`))
}

func (l *vpnLab) setAPI(router int, disabled, addresses string) {
	l.t.Helper()
	l.admin(router, fmt.Sprintf(`/ip service set api disabled=%s address=%q`, disabled, addresses))
}

// waitReachable waits for the agent to report the tunnel and for
// RouterService.Check to log in through it.
func (l *vpnLab) waitReachable(id string, limit time.Duration) domain.Router {
	l.t.Helper()
	start := time.Now()
	var lastErr error
	for time.Since(start) < limit {
		r, err := l.routers.Get(context.Background(), testScope(l.t), id)
		if err == nil && r.VPN.Connected {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			r, lastErr = l.routers.Check(ctx, testScope(l.t), id)
			cancel()
			if lastErr == nil && r.LastCheckStatus == CheckStatusOK {
				l.t.Logf("reachable after %.1fs, RouterOS %s", time.Since(start).Seconds(), r.RouterOSVersion)
				return r
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	l.t.Fatalf("router not reachable within %s; last check error: %v; peers %v", limit, lastErr, l.store.status)
	return domain.Router{}
}

// consoleLogins counts the login prompts on the serial console of a router.
func (l *vpnLab) consoleLogins(router int) int {
	b, _ := os.ReadFile(filepath.Join(l.work, "log", fmt.Sprintf("r%d.console.log", router)))
	return bytes.Count(b, []byte("Login:"))
}

func (l *vpnLab) waitConsoleLogin(router, before int, limit time.Duration) bool {
	for start := time.Now(); time.Since(start) < limit; time.Sleep(time.Second) {
		if l.consoleLogins(router) > before {
			return true
		}
	}
	return false
}

func (l *vpnLab) waitDisconnected(id string, limit time.Duration) {
	l.t.Helper()
	start := time.Now()
	for time.Since(start) < limit {
		if r, err := l.routers.Get(context.Background(), testScope(l.t), id); err == nil && !r.VPN.Connected {
			l.t.Logf("reported disconnected after %.1fs", time.Since(start).Seconds())
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
	l.t.Fatalf("still reported connected after %s", limit)
}

func (l *vpnLab) version(major int) string { return fmt.Sprintf("v%d", major) }

func (l *vpnLab) create(name string) VPNScriptResult {
	l.t.Helper()
	res, err := l.vpn.Create(context.Background(), testScope(l.t), VPNCreateInput{
		Name: name, Version: l.version(l.major), Protocol: string(l.protocol), ActorUserID: testActor,
	})
	if err != nil {
		l.t.Fatal(err)
	}
	return res
}

func (l *vpnLab) rotate(id string, protocol domain.VPNProtocol) VPNScriptResult {
	l.t.Helper()
	res, err := l.vpn.Rotate(context.Background(), testScope(l.t), id, VPNRotateInput{
		Version: l.version(l.major), Protocol: string(protocol), ActorUserID: testActor,
	})
	if err != nil {
		l.t.Fatal(err)
	}
	return res
}

// serveAPI answers vpnagent the way the API does.
func (l *vpnLab) serveAPI() {
	type row = map[string]string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(http.ResponseWriter, *http.Request) {}) // target of the isolation checks
	mux.HandleFunc("GET /api/v1/internal/vpn/peers", func(w http.ResponseWriter, r *http.Request) {
		peers, _ := l.vpn.Peers(r.Context())
		ovpn, wg := []row{}, []row{}
		for _, p := range peers {
			if p.Protocol == domain.VPNOpenVPN {
				ovpn = append(ovpn, row{"name": p.Name, "address": p.Address.String(), "password_sha256": p.Credential.PasswordSHA256})
			} else {
				wg = append(wg, row{"name": p.Name, "address": p.Address.String(), "public_key": p.Credential.WireGuardPublicKey})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"openvpn": ovpn, "wireguard": wg}})
	})
	mux.HandleFunc("POST /api/v1/internal/vpn/status", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Peers []struct {
				Name       string     `json:"name"`
				Connected  bool       `json:"connected"`
				LastSeenAt *time.Time `json:"last_seen_at"`
			} `json:"peers"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var out []repository.VPNPeerStatus
		for _, p := range body.Peers {
			out = append(out, repository.VPNPeerStatus{Name: p.Name, Connected: p.Connected, LastSeenAt: p.LastSeenAt})
		}
		_ = l.vpn.SaveStatus(r.Context(), out)
	})
	listener, err := net.Listen("tcp", l.backend+":3000")
	if err != nil {
		l.t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.store.mu.Lock()
		want := "Bearer " + l.store.token
		l.store.mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/api/") && r.Header.Get("Authorization") != want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})}
	go func() { _ = srv.Serve(listener) }()
	l.t.Cleanup(func() { _ = srv.Close() })
}

// configure gives a router the configuration of a small ISP: masquerade, a
// static route, PPPoE profiles and secrets, DNS servers and firewall rules.
func (l *vpnLab) configure(router int) {
	l.t.Helper()
	l.ros(router, false, "", "login")
	commands := []string{
		"/ip dns static add name=" + labEndpoint + " address=" + os.Getenv("VPNLAB_HUB_WAN_IP"),
		"/ip dns set servers=9.9.9.9",
		"/ip route add dst-address=10.77.0.0/16 gateway=10.0.2.2 distance=5",
		"/ip pool add name=pool-pelanggan ranges=10.20.0.10-10.20.0.250",
		"/ppp profile add name=paket10 local-address=10.20.0.1 remote-address=pool-pelanggan rate-limit=10M/10M",
		"/ppp secret add name=pelanggan1 service=pppoe profile=paket10 password=x",
		// The tunnel uses the default profile, and owners do edit it.
		`/ppp profile set default local-address=10.55.0.1 remote-address=pool-pelanggan dns-server=8.8.8.8 on-up=":log info OWNER-ON-UP"`,
		"/ip firewall nat add chain=srcnat out-interface=ether1 action=masquerade",
		// Fasttrack puts a dynamic rule on top of the filter table.
		"/ip firewall filter add chain=forward action=fasttrack-connection connection-state=established,related",
		"/ip firewall filter add chain=forward action=accept connection-state=established,related",
		"/ip firewall filter add chain=input action=accept protocol=icmp",
	}
	if l.major == 7 {
		commands = append(commands, "/interface wireguard add name=wg-owner listen-port=13231")
	}
	if out := l.admin(router, strings.Join(commands, "; ")); strings.TrimSpace(out) != "" {
		l.t.Fatalf("router %d: %s", router, out)
	}
	// The first export makes newer v7 create a default object of its own, which a
	// comparison would blame on a script.
	l.admin(router, "/export")
}

func labAPIWord(w string) []byte {
	if n := len(w); n >= 0x80 {
		return append([]byte{byte(n>>8) | 0x80, byte(n)}, w...)
	}
	return append([]byte{byte(len(w))}, w...)
}

// openSession logs in like the API client and keeps the connection open.
func (l *vpnLab) openSession(id string) net.Conn {
	l.t.Helper()
	r, _ := l.store.FindByID(context.Background(), testScope(l.t), id)
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", r.Host, r.Port), 5*time.Second)
	if err != nil {
		l.t.Fatal(err)
	}
	var msg []byte
	for _, w := range []string{"/login", "=name=" + r.Username, "=password=" + l.routers.storedPassword(r), ""} {
		msg = append(msg, labAPIWord(w)...)
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write(msg); err != nil {
		l.t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	n, err := reader.ReadByte()
	word := make([]byte, n)
	if err == nil {
		_, err = io.ReadFull(reader, word)
	}
	if err != nil || string(word) != "!done" {
		l.t.Fatalf("session login: %q %v", word, err)
	}
	return conn
}

// client logs in with the credentials of the script.
func (l *vpnLab) client(id string) pmk.RouterClient {
	l.t.Helper()
	_, c, _, err := l.routers.openClient(context.Background(), testScope(l.t), id)
	if err != nil {
		l.t.Fatal(err)
	}
	return c
}

// isolirObjects lists what the isolir setup created.
func (l *vpnLab) isolirObjects(c pmk.RouterClient) (paths []string) {
	l.t.Helper()
	for _, p := range []string{pathIPPool, pathPPPProfile, pathAddressList, pathFirewallFilter, pathFirewallNAT, pathProxyAccess} {
		rows, err := c.Print(context.Background(), p, nil)
		if err != nil {
			l.t.Fatalf("print %s: %v", p, err)
		}
		for _, r := range rows {
			if rowManaged(r) {
				paths = append(paths, p)
			}
		}
	}
	return paths
}

func otherCA(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Somebody else"}, IsCA: true,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestVPNLab(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(os.Getenv("WORK"), "hub", name))
		if err != nil {
			t.Skip("run scripts/vpnlab/run.sh")
		}
		return strings.TrimSpace(string(b))
	}
	l := &vpnLab{t: t, work: os.Getenv("WORK"), major: 7, image: os.Getenv("VPNLAB_V7"), protocol: domain.VPNOpenVPN,
		backend: os.Getenv("VPNLAB_BACKEND_IP")}
	switch os.Getenv("VPNLAB_VARIANT") {
	case "v6":
		l.major, l.image = 6, os.Getenv("VPNLAB_V6")
	case "v7":
		l.protocol = domain.VPNWireGuard
	case "v7-openvpn":
	default:
		t.Fatal("unknown VPNLAB_VARIANT")
	}
	l.store = &labStore{fakeRepo: newFakeRepo(), token: read("token"), peers: map[string]repository.VPNPeer{}, next: map[domain.VPNProtocol]netip.Addr{
		domain.VPNOpenVPN: netip.MustParseAddr("198.18.0.2"), domain.VPNWireGuard: netip.MustParseAddr("198.18.64.2"),
	}}
	cfg := config.MikrotikVPNConfig{Enabled: true, Endpoint: labEndpoint, OpenVPNPort: 1194, WireGuardPort: 51820, WireGuardPubKey: read("wg-routers.pub")}
	l.vpn = NewVPNService(cfg, read("pki/ca.crt"), testSecret, l.store, l.store)
	l.routers = NewRouterService(l.store, NewPlatformClientFactory(), testSecret, nil)
	l.routers.SetVPNReader(l.store)
	l.serveAPI()

	start := time.Now()
	l.ctl("vm-start", "1", l.image)
	l.ctl("vm-start", "2", l.image)
	l.configure(1)
	l.configure(2)
	t.Logf("two routers with RouterOS %s ready after %.0fs", l.image, time.Since(start).Seconds())
	baseline := l.snapshot(1)

	// Later steps build on earlier ones, so the first failure ends the run.
	step := func(name string, run func(l *vpnLab)) {
		t.Helper()
		if !t.Run(name, func(t *testing.T) {
			sub := *l
			sub.t = t
			run(&sub)
		}) {
			t.FailNow()
		}
	}

	step("3 wrong version changes nothing", func(l *vpnLab) {
		other, protocols := 13-l.major, []domain.VPNProtocol{domain.VPNOpenVPN}
		if other == 7 {
			protocols = append(protocols, domain.VPNWireGuard)
		}
		want := fmt.Sprintf("ZYAD: script ini untuk RouterOS v%d, router ini %s", other, l.image)
		for _, p := range protocols {
			in := scriptInput(other, p)
			for _, ssh := range []bool{false, true} {
				l.paste(1, ssh, mustPaste(l.t, in), want)
				l.sameAs(1, baseline, "v"+fmt.Sprint(other)+" "+string(p))
			}
		}
		l.paste(1, false, RenderVPNCleanupScript(other), want)
		l.sameAs(1, baseline, "other cleanup")
	})

	var first VPNScriptResult
	step("damaged paste changes nothing", func(l *vpnLab) {
		script := mustPaste(l.t, scriptInput(l.major, l.protocol))
		lines := strings.SplitAfter(script, "\n")
		for name, damaged := range map[string]string{
			"a line lost":       strings.Join(append(append([]string{}, lines[:20]...), lines[21:]...), ""),
			"first line lost":   strings.Join(lines[1:], ""),
			"quote lost":        strings.Replace(script, `")`, `)`, 1),
			"characters lost":   strings.Replace(script, `/user add`, `/use add`, 1),
			"a line that fails": strings.Join(lines[:10], "") + "/interface nosuchthing add\n" + strings.Join(lines[11:], ""),
		} {
			out := l.ros(1, true, damaged, "paste")
			if strings.Contains(out, "\n"+msgDone) {
				l.t.Errorf("%s: claims success", name)
			}
			l.sameAs(1, baseline, name)
		}
	})

	step("preconditions stop before any change", func(l *vpnLab) {
		first = l.create("Router 1")
		iface := "/interface bridge add name=zyad-vpn protocol-mode=none"
		for _, c := range []struct{ name, setup, undo, want string }{
			{"clock", "/system clock set date=jan/02/1970", "", "ZYAD: jam router belum benar"},
			{"port", "/ip service set api port=8730", "/ip service set api port=8728", "ZYAD: port API di router ini 8730"},
			{"interface", iface, "/interface bridge remove [find where name=zyad-vpn]", "ZYAD: router ini sudah punya interface bernama zyad-vpn"},
			{"user", "/user add name=zyad-vpn-api group=read password=x", "/user remove [find where name=zyad-vpn-api]", "ZYAD: router ini sudah punya user bernama zyad-vpn-api"},
		} {
			setup, undo := c.setup, c.undo
			if c.name == "clock" {
				now := strings.TrimSpace(l.admin(1, `:put [/system clock get date]`))
				if strings.HasPrefix(now, "2") { // ISO date on newer v7
					setup = "/system clock set date=1970-01-02"
				}
				undo = "/system clock set date=" + now
			}
			if out := strings.TrimSpace(l.admin(1, setup)); strings.Contains(out, "before package build time") {
				l.t.Logf("%s: not possible on this version: %s", c.name, out)
				continue
			} else if out != "" {
				l.t.Fatalf("%s: %s", c.name, out)
			}
			before := l.snapshot(1)
			l.paste(1, true, first.Script, c.want)
			l.sameAs(1, before, c.name)
			l.admin(1, undo)
		}
		l.sameAs(1, baseline, "undo")
	})

	step("9 cleanup on a router that never ran a script", func(l *vpnLab) {
		l.paste(1, true, RenderVPNCleanupScript(l.major), msgCleaned)
		l.sameAs(1, baseline, "cleanup")
	})

	if l.protocol == domain.VPNOpenVPN {
		step("server certificate is verified", func(l *vpnLab) {
			in := scriptInput(l.major, l.protocol)
			peer := l.store.peers[first.Router.ID]
			l.store.mu.Lock()
			good := peer
			peer.Name, peer.Credential.PasswordSHA256 = in.PeerName, fmt.Sprintf("%x", sha256.Sum256([]byte(in.Password)))
			l.store.peers[first.Router.ID] = peer
			l.store.mu.Unlock()
			in.Endpoint, in.CAPEM = labEndpoint, otherCA(l.t)
			l.paste(1, true, mustPaste(l.t, in), msgDone)
			time.Sleep(15 * time.Second)
			r, _ := l.routers.Get(context.Background(), testScope(l.t), first.Router.ID)
			if r.VPN.Connected {
				l.t.Fatal("connected to a server whose CA the router does not know")
			}
			in.CAPEM = l.vpn.caPEM
			l.paste(1, true, mustPaste(l.t, in), msgDone)
			start := time.Now()
			for !r.VPN.Connected && time.Since(start) < labConnectLimit {
				time.Sleep(500 * time.Millisecond)
				r, _ = l.routers.Get(context.Background(), testScope(l.t), first.Router.ID)
			}
			if !r.VPN.Connected {
				l.t.Fatal("control: the same script with the right CA does not connect either")
			}
			l.store.mu.Lock()
			l.store.peers[first.Router.ID] = good
			l.store.mu.Unlock()
			l.paste(1, true, RenderVPNCleanupScript(l.major), msgCleaned)
			l.sameAs(1, baseline, "cleanup")
		})
	}

	step("1 paste connects", func(l *vpnLab) {
		// A group left by somebody else gets the policy the platform needs.
		l.admin(1, "/user group add name=zyad-vpn-api policy=read; /user add name=orang-lain group=zyad-vpn-api password=x")
		l.paste(1, false, first.Script, msgDone)
		r := l.waitReachable(first.Router.ID, labConnectLimit)
		if !strings.HasPrefix(r.RouterOSVersion, l.image) {
			l.t.Errorf("version = %q", r.RouterOSVersion)
		}
		policy := l.admin(1, `:put [:tostr [/user group get zyad-vpn-api policy]]`)
		for _, p := range []string{"api", "read", "write", "test"} {
			if !regexp.MustCompile(`(^|;)` + p + `(;|\s|$)`).MatchString(policy) {
				l.t.Errorf("group policy %q lacks %s", policy, p)
			}
		}
		l.admin(1, "/user remove [find where name=orang-lain]")
		if got, want := l.objects(1), l.wantObjects(l.protocol); got != want {
			l.t.Errorf("objects = %s, want %s", got, want)
		}
		if got := l.apiAddresses(1); got != "false" {
			l.t.Errorf("an open API service must stay open, got %q", got)
		}
	})

	step("2 second paste, with an API session open", func(l *vpnLab) {
		conn := l.openSession(first.Router.ID)
		defer conn.Close()
		l.paste(1, true, first.Script, msgDone)
		l.waitReachable(first.Router.ID, labConnectLimit)
		if got, want := l.objects(1), l.wantObjects(l.protocol); got != want {
			l.t.Errorf("objects = %s, want %s", got, want)
		}
	})

	step("4 API service", func(l *vpnLab) {
		hub := map[domain.VPNProtocol]string{domain.VPNOpenVPN: vpnOpenVPNHubIP, domain.VPNWireGuard: vpnWireGuardHubIP}[l.protocol]
		l.paste(1, true, RenderVPNCleanupScript(l.major), msgCleaned)
		for _, c := range []struct{ name, disabled, list, after, cleaned string }{
			{"disabled", "yes", "", "false " + hub + "/32", "true"},
			{"list", "no", "192.168.88.0/24,10.0.0.5/32", "false 192.168.88.0/24;10.0.0.5/32;" + hub + "/32", "false 192.168.88.0/24;10.0.0.5/32"},
		} {
			l.setAPI(1, c.disabled, c.list)
			for range 2 { // the second paste must not add the hub twice
				l.paste(1, true, first.Script, msgDone)
				if got := l.apiAddresses(1); got != c.after {
					l.t.Errorf("%s: after paste %q, want %q", c.name, got, c.after)
				}
			}
			l.waitReachable(first.Router.ID, labConnectLimit)
			l.paste(1, true, RenderVPNCleanupScript(l.major), msgCleaned)
			if got := l.apiAddresses(1); got != c.cleaned {
				l.t.Errorf("%s: after cleanup %q, want %q", c.name, got, c.cleaned)
			}
		}
		l.setAPI(1, "no", "")
		l.sameAs(1, baseline, "cleanup")
	})

	step("5 firewall", func(l *vpnLab) {
		firstRule := `:local r [/ip firewall filter find where dynamic=no]; :put [:tostr [/ip firewall filter get [:pick $r 0] comment]]`
		// Drops everything new, in first position. A plain drop would also cut the
		// replies the tunnel itself lives on, with or without zyad.
		drop := "/ip firewall filter add chain=input action=drop connection-state=!established,related place-before=0"
		l.ros(1, false, "", "run", "/ip firewall filter print")
		l.ros(1, false, "", "run", drop)
		l.paste(1, false, first.Script, msgDone)
		l.waitReachable(first.Router.ID, labConnectLimit)
		if out := l.ros(1, false, "", "run", firstRule); !strings.Contains(out, "\nzyad-vpn") {
			l.t.Errorf("our rule is not first: %s", out)
		}
		// Large answers must pass too (MTU between tunnel and wg0).
		l.ros(1, false, "", "run", `:for i from=1 to=300 do={ /ppp secret add name=("uji" . $i) service=pppoe profile=paket10 password=x comment="pelanggan uji nomor $i" }`)
		rows, err := l.client(first.Router.ID).Print(context.Background(), "/ppp/secret", nil)
		if err != nil || len(rows) != 301 {
			l.t.Errorf("large answer: %d secrets, %v", len(rows), err)
		}
		l.ros(1, false, "", "run", `/ppp secret remove [find where name~"^uji"]`)

		// An empty table.
		l.ros(1, false, "", "run", "/ip firewall filter remove [find where dynamic=no]")
		l.paste(1, false, first.Script, msgDone)
		l.waitReachable(first.Router.ID, labConnectLimit)
		if got, want := l.objects(1), l.wantObjects(l.protocol); got != want {
			l.t.Errorf("objects = %s, want %s", got, want)
		}
	})

	step("6 isolir setup with the script's user", func(l *vpnLab) {
		svc := NewSetupService(l.routers, l.store, &fakeLocker{}, SetupOptions{})
		in := SetupInput{PoolCIDR: "10.255.254.0/24", PlatformHost: "app.lab.test", TenantIsolirHost: "isolir.lab.test",
			DokuHosts: []string{"pay.lab.test"}, RateLimit: "512k/512k"}
		if l.major == 7 { // the optional redirect uses proxy options that v6 does not have
			in.RedirectURL = "http://app.lab.test/isolir"
		}
		ctx, scope := context.Background(), testScope(l.t)
		plan, err := svc.Preview(ctx, scope, first.Router.ID, in)
		if err != nil {
			l.t.Fatalf("preview: %v", err)
		}
		if _, err := svc.Apply(ctx, scope, first.Router.ID, in, plan.Hash, testActor); err != nil {
			l.t.Fatalf("apply: %v", err)
		}
		c := l.client(first.Router.ID)
		if got := l.isolirObjects(c); len(got) != len(plan.Actions) {
			l.t.Errorf("%d objects on the router, plan has %d", len(got), len(plan.Actions))
		}
		// Isolate and restore one customer the way the executor does.
		secret := func() pmk.Row {
			rows, err := c.Print(ctx, pathPPPSecret, pmk.Row{"name": "pelanggan1"})
			if err != nil || len(rows) != 1 {
				l.t.Fatalf("read secret: %v", err)
			}
			return rows[0]
		}
		for _, profile := range []string{setupDefaultProf, "paket10"} {
			if err := c.Set(ctx, pathPPPSecret, secret()[".id"], pmk.Row{"profile": profile}); err != nil || secret()["profile"] != profile {
				l.t.Fatalf("change profile to %s: %v", profile, err)
			}
		}
		// Pasting again must leave the isolir setup alone.
		l.paste(1, false, first.Script, msgDone)
		l.waitReachable(first.Router.ID, labConnectLimit)
		if got := l.isolirObjects(c); len(got) != len(plan.Actions) {
			l.t.Errorf("after another paste %d isolir objects, want %d", len(got), len(plan.Actions))
		}
		if _, err := svc.Cleanup(ctx, scope, first.Router.ID, testActor); err != nil {
			l.t.Fatalf("cleanup: %v", err)
		}
		if got := l.isolirObjects(c); len(got) != 0 {
			l.t.Errorf("objects left after cleanup: %v", got)
		}
	})

	second := l.create("Router 2")
	step("7 routers reach nobody", func(l *vpnLab) {
		l.paste(2, true, second.Script, msgDone)
		l.waitReachable(second.Router.ID, labConnectLimit)
		// Router 1 turns hostile and router 2 is wide open, so that only the hub
		// stands between them: routes to everything, no limits in the tunnel.
		hub := vpnOpenVPNHubIP
		if l.protocol == domain.VPNWireGuard {
			hub = vpnWireGuardHubIP
		}
		for _, router := range []int{1, 2} {
			if l.protocol == domain.VPNWireGuard {
				l.admin(router, "/interface wireguard peers set [find where comment=zyad-vpn] allowed-address=198.18.0.0/16,10.99.1.0/24")
			}
			l.admin(router, "/ip route add dst-address=10.99.1.0/24 gateway=zyad-vpn comment=hostile; /ip route add dst-address=198.18.0.0/16 gateway=zyad-vpn comment=hostile")
		}
		probes := []struct{ name, host, url string }{
			{"router 2", second.Router.Host, "http://" + second.Router.Host + "/"},
			{"hub SSH", hub, "http://" + hub + ":22/"},
			{"backend", l.backend, "http://" + l.backend + ":3000/"},
		}
		reach := func() (out []string) {
			for _, p := range probes {
				ping := strings.TrimSpace(l.admin(1, ":put [/ping "+p.host+" count=3]"))
				if !strings.HasSuffix(ping, "\n0") {
					out = append(out, p.name+" ping")
				}
				tcp := l.admin(1, `:do { /tool fetch url="`+p.url+`" keep-result=no; :put "FETCHED" } on-error={ :put "NOT FETCHED" }`)
				if strings.HasPrefix(tcp, "FETCHED") || strings.Contains(tcp, "\nFETCHED") {
					out = append(out, p.name+" tcp")
				}
			}
			return out
		}
		dropped := func() (n int) {
			for _, m := range regexp.MustCompile(`counter packets (\d+) .*(from routers|routers to hub)`).FindAllStringSubmatch(l.ctl("firewall-list"), -1) {
				var v int
				_, _ = fmt.Sscan(m[1], &v)
				if v == 0 {
					l.t.Errorf("rule %q dropped nothing", m[2])
				}
				n += v
			}
			return n
		}
		if got := reach(); len(got) != 0 {
			l.t.Errorf("reachable: %v", got)
		}
		n := dropped()
		l.t.Logf("firewall on: nothing reachable, %d packets dropped", n)
		l.ctl("firewall-open")
		if got := reach(); len(got) != 6 {
			l.t.Errorf("control without the drop rules: only %v reachable, so the check above proves nothing", got)
		} else {
			l.t.Logf("firewall open: %v", got)
		}
		l.ctl("firewall-on")
		if got := reach(); len(got) != 0 {
			l.t.Errorf("reachable after the rules returned: %v", got)
		}
		// The backend itself gets TCP and nothing else.
		if out, err := labCommand(l.t, 20*time.Second, "", "ping", "-c", "2", "-W", "1", second.Router.Host); err == nil {
			l.t.Errorf("backend can ping a router: %s", out)
		}
		l.waitReachable(second.Router.ID, labConnectLimit)
	})

	step("8 revoked", func(l *vpnLab) {
		r := second.Router
		dial := func() error {
			c, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", r.Host, r.Port), 2*time.Second)
			if err == nil {
				_ = c.Close()
			}
			return err
		}
		if err := dial(); err != nil {
			l.t.Fatalf("control: %v", err)
		}
		l.store.revoke(r.ID)
		start := time.Now()
		for dial() == nil {
			if time.Since(start) > labRevokeLimit {
				l.t.Fatalf("still reachable %s after revocation", labRevokeLimit)
			}
			time.Sleep(200 * time.Millisecond)
		}
		l.t.Logf("cut after %.1fs", time.Since(start).Seconds())
		for time.Since(start) < 25*time.Second { // RouterOS keeps trying
			if dial() == nil {
				l.t.Fatal("router came back after revocation")
			}
			time.Sleep(time.Second)
		}
		if _, err := l.routers.Check(context.Background(), testScope(l.t), first.Router.ID); err != nil {
			l.t.Errorf("router 1 suffered: %v", err)
		}
	})

	step("8 hub restart", func(l *vpnLab) {
		for _, a := range []string{"agent-stop", "openvpn-stop", "wireguard-stop"} {
			l.ctl(a)
		}
		time.Sleep(5 * time.Second)
		if _, err := l.routers.Check(context.Background(), testScope(l.t), first.Router.ID); err == nil {
			l.t.Fatal("control: router reachable without a hub")
		}
		for _, a := range []string{"wireguard-start", "agent-start", "openvpn-start"} {
			l.ctl(a)
		}
		l.waitReachable(first.Router.ID, labRestartLimit)
	})

	step("hub token replaced without a restart", func(l *vpnLab) {
		if err := os.WriteFile(filepath.Join(l.work, "hub", "token"), []byte("another-token-of-the-lab\n"), 0o600); err != nil {
			l.t.Fatal(err)
		}
		l.store.mu.Lock()
		l.store.token = "another-token-of-the-lab"
		l.store.mu.Unlock()
		before := time.Now().UTC()
		time.Sleep(12 * time.Second)
		l.store.mu.Lock()
		reported := l.store.statusAt
		l.store.mu.Unlock()
		if reported.Before(before) {
			l.t.Error("no report with the new token")
		}
	})

	step("router reboot", func(l *vpnLab) {
		times, _ := strconv.Atoi(os.Getenv("VPNLAB_REBOOTS"))
		hangs := 0
		for i := range max(times, 1) {
			time.Sleep(time.Duration(i) * 5 * time.Second) // not always at the same moment after a connect
			logins := l.consoleLogins(1)
			start := time.Now()
			l.admin(1, `:execute "/system reboot"`)
			// Emulated without KVM, a warm reboot now and then stops in the boot loader
			// ("Loading system" on the screen, nothing on the console), before RouterOS
			// and so anything of ours runs. That gets one press of the reset button and
			// is counted; the tunnel deadline starts when RouterOS is up.
			if !l.waitConsoleLogin(1, logins, 3*time.Minute) {
				l.ctl("vm-screen", "1")
				hangs++
				l.t.Logf("reboot %d: RouterOS did not start within 3m, screen saved as r1.screen.ppm; reset", i+1)
				l.ctl("vm-reset", "1")
				if !l.waitConsoleLogin(1, logins, 3*time.Minute) {
					l.t.Fatal("RouterOS did not start after a reset either")
				}
			}
			up := time.Since(start)
			l.waitReachable(first.Router.ID, labRestartLimit)
			l.t.Logf("reboot %d: RouterOS up after %.0fs", i+1, up.Seconds())
		}
		if hangs > 0 {
			l.t.Logf("%d of %d reboots stopped in the boot loader", hangs, max(times, 1))
		}
	})

	if l.major == 7 {
		step("switch protocol and back", func(l *vpnLab) {
			other := domain.VPNOpenVPN
			if l.protocol == other {
				other = domain.VPNWireGuard
			}
			l.setAPI(1, "no", "192.168.88.0/24")
			hubs := map[domain.VPNProtocol]string{domain.VPNOpenVPN: vpnOpenVPNHubIP, domain.VPNWireGuard: vpnWireGuardHubIP}
			for _, p := range []domain.VPNProtocol{l.protocol, other, l.protocol} {
				res := l.rotate(first.Router.ID, p)
				l.paste(1, false, res.Script, msgDone)
				l.waitReachable(res.Router.ID, labConnectLimit)
				if got, want := l.objects(1), l.wantObjects(p); got != want {
					l.t.Errorf("%s: objects = %s, want %s", p, got, want)
				}
				if got, want := l.apiAddresses(1), "false 192.168.88.0/24;"+hubs[p]+"/32"; got != want {
					l.t.Errorf("%s: API addresses %q, want %q", p, got, want)
				}
			}
			l.setAPI(1, "no", "")
		})
	}

	step("9 cleanup restores the router", func(l *vpnLab) {
		// Router 2 kept the owner's configuration the whole time; router 1 did not.
		l.admin(2, "/ip route remove [find where comment=hostile]")
		l.paste(2, true, RenderVPNCleanupScript(l.major), msgCleaned)
		l.sameAs(2, baseline, "cleanup")
	})

	step("power cut is noticed", func(l *vpnLab) {
		// Stopping the VM would close its TCP connection properly. Taking the link
		// away leaves the hub with a silent router, as a power cut does.
		l.waitReachable(first.Router.ID, labConnectLimit)
		l.ctl("link-down", "1")
		l.waitDisconnected(first.Router.ID, 200*time.Second)
	})
}
