package vpnagent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type fakeBackend struct {
	applied   []Peers
	statuses  []PeerStatus
	applyErr  error
	statusErr error
	block     bool
}

func (f *fakeBackend) Apply(ctx context.Context, p Peers) error {
	f.applied = append(f.applied, p)
	if f.block {
		<-ctx.Done()
		return ctx.Err()
	}
	return f.applyErr
}
func (f *fakeBackend) Status(context.Context) ([]PeerStatus, error) { return f.statuses, f.statusErr }

type fakeAPI struct {
	peers  Peers
	err    error
	posted [][]PeerStatus
	calls  int
	onCall func(int)
}

func (f *fakeAPI) Peers(context.Context) (Peers, error) {
	f.calls++
	if f.onCall != nil {
		f.onCall(f.calls)
	}
	return f.peers, f.err
}
func (f *fakeAPI) SendStatus(_ context.Context, s []PeerStatus) error {
	f.posted = append(f.posted, s)
	return nil
}

func TestReconcileKeepsStateOnAPIFailure(t *testing.T) {
	respond := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			io.WriteString(w, body)
		}
	}
	empty := `{"success":true,"data":{"openvpn":[],"wireguard":[]}}`
	for name, h := range map[string]http.HandlerFunc{
		"500":            respond(500, empty),
		"204":            respond(204, ""),
		"201":            respond(201, empty),
		"broken json":    respond(200, `{"success":true,"data":{"openvpn":[`),
		"trailing data":  respond(200, empty+"x"),
		"empty body":     respond(200, ""),
		"not success":    respond(200, `{"success":false,"data":{"openvpn":[],"wireguard":[]}}`),
		"no data":        respond(200, `{"success":true}`),
		"null openvpn":   respond(200, `{"success":true,"data":{"openvpn":null,"wireguard":[]}}`),
		"null wireguard": respond(200, `{"success":true,"data":{"openvpn":[],"wireguard":null}}`),
		"missing list":   respond(200, `{"success":true,"data":{"openvpn":[]}}`),
		"too large":      respond(200, empty+strings.Repeat(" ", maxPeersBytes)),
		"timeout": func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(300 * time.Millisecond):
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := &fakeBackend{}
			c := testClient(t, h)
			c.http.Timeout = 100 * time.Millisecond
			if name == "too large" {
				c.http.Timeout = 2 * time.Second
			}
			err := Reconcile(testContext(t), c, []Backend{b})
			if err == nil || len(b.applied) != 0 {
				t.Fatalf("err = %v, applied = %v; want an error and no Apply", err, b.applied)
			}
			if name == "too large" && !strings.Contains(err.Error(), "too large") {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestReconcileAppliesEmptyList(t *testing.T) {
	b := &fakeBackend{}
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"success":true,"data":{"openvpn":[],"wireguard":[]}}`)
	}))
	if err := Reconcile(testContext(t), c, []Backend{b}); err != nil {
		t.Fatal(err)
	}
	if len(b.applied) != 1 || len(b.applied[0].OpenVPN) != 0 || len(b.applied[0].WireGuard) != 0 {
		t.Fatalf("applied = %+v, want one empty list", b.applied)
	}
}

func TestReconcileSkipsInvalidEntries(t *testing.T) {
	good, goodWG := ovpnPeer("a", "a", "198.18.0.10"), wgPeer("b", 1, "198.18.64.10")
	badHash, upperHash := ovpnPeer("c", "c", "198.18.0.11"), ovpnPeer("d", "d", "198.18.0.12")
	badHash.PasswordSHA256, upperHash.PasswordSHA256 = "abc", strings.ToUpper(upperHash.PasswordSHA256)
	badName := ovpnPeer("e", "e", "198.18.0.13")
	badName.Name = "../evil\nname"
	noAddr := ovpnPeer("f", "f", "198.18.0.14")
	noAddr.Address = netip.Addr{}
	badKey, dupKey := wgPeer("g", 2, "198.18.64.11"), wgPeer("h", 1, "198.18.64.12")
	badKey.PublicKey = "short"
	api := &fakeAPI{peers: Peers{
		OpenVPN: []OpenVPNPeer{
			good, badHash, upperHash, badName, noAddr,
			ovpnPeer("i", "i", "198.18.64.10"), // WireGuard subnet
			ovpnPeer("j", "j", "198.18.0.1"),   // hub
			ovpnPeer("k", "k", "198.18.0.0"),   // network
			ovpnPeer("l", "l", "198.18.63.255"),
			ovpnPeer("m", "m", "::ffff:198.18.0.20"),
			ovpnPeer("a", "x", "198.18.0.21"), // duplicate name
			ovpnPeer("n", "n", "198.18.0.10"), // duplicate address
		},
		WireGuard: []WireGuardPeer{
			goodWG, badKey, dupKey, wgPeer("o", 3, "198.18.0.30"), wgPeer("p", 4, "198.18.64.1"),
			wgPeer("a", 5, "198.18.64.13"), // name already used by an OpenVPN peer
		},
	}}
	b := &fakeBackend{}
	err := Reconcile(testContext(t), api, []Backend{b})
	want := Peers{OpenVPN: []OpenVPNPeer{good}, WireGuard: []WireGuardPeer{goodWG}}
	if len(b.applied) != 1 || !reflect.DeepEqual(b.applied[0], want) {
		t.Fatalf("applied = %+v\nwant      %+v", b.applied, want)
	}
	if err == nil {
		t.Fatal("skipped entries must be reported")
	}
	for _, c := range "cdfijklmnghop" {
		if !strings.Contains(err.Error(), peerName(string(c))) {
			t.Errorf("peer %c is not named in %v", c, err)
		}
	}
	if !strings.Contains(err.Error(), "openvpn[3]") || strings.Contains(err.Error(), "evil") {
		t.Errorf("an invalid name must be reported by index only: %v", err)
	}
	if strings.Contains(err.Error(), passwordHash("i")) || strings.Contains(err.Error(), publicKey(1)) {
		t.Errorf("error leaks credentials: %v", err)
	}
}

func TestReconcileReportsManySkipsBriefly(t *testing.T) {
	api := &fakeAPI{peers: Peers{OpenVPN: []OpenVPNPeer{ovpnPeer("a", "a", "198.18.0.10")}}}
	for range 5000 {
		api.peers.OpenVPN = append(api.peers.OpenVPN, OpenVPNPeer{})
	}
	err := Reconcile(testContext(t), api, []Backend{&fakeBackend{}})
	if err == nil || len(err.Error()) > 4096 || !strings.Contains(err.Error(), fmt.Sprint(5000-maxSkipDetails)+" more") {
		t.Errorf("err = %.200v", err)
	}
}

// A list without one usable entry points at a broken API, not at peers that
// were all revoked, so it must not disconnect anyone.
func TestReconcileListWithoutValidEntries(t *testing.T) {
	ovpn, wg := ovpnPeer("a", "a", "198.18.0.10"), wgPeer("b", 1, "198.18.64.10")
	badOVPN, badWG := ovpnPeer("c", "c", "192.0.2.1"), wgPeer("d", 2, "192.0.2.2")
	for _, c := range []struct {
		name  string
		in    Peers
		want  *Peers // nil: nothing may be applied
		clean bool
	}{
		{"all openvpn invalid", Peers{[]OpenVPNPeer{badOVPN, {}}, []WireGuardPeer{wg}}, nil, false},
		{"all wireguard invalid", Peers{[]OpenVPNPeer{ovpn}, []WireGuardPeer{badWG}}, nil, false},
		{"openvpn invalid, wireguard empty", Peers{[]OpenVPNPeer{badOVPN}, []WireGuardPeer{}}, nil, false},
		{"one valid among invalid", Peers{[]OpenVPNPeer{badOVPN, ovpn}, []WireGuardPeer{badWG, wg}},
			&Peers{[]OpenVPNPeer{ovpn}, []WireGuardPeer{wg}}, false},
		{"one list empty", Peers{[]OpenVPNPeer{}, []WireGuardPeer{wg}}, &Peers{nil, []WireGuardPeer{wg}}, true},
		{"both lists empty", Peers{[]OpenVPNPeer{}, []WireGuardPeer{}}, &Peers{}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			first, second, api := &fakeBackend{}, &fakeBackend{}, &fakeAPI{peers: c.in}
			err := Reconcile(testContext(t), api, []Backend{first, second})
			if (err == nil) != c.clean {
				t.Errorf("err = %v, want clean=%v", err, c.clean)
			}
			for _, b := range []*fakeBackend{first, second} {
				if c.want == nil && len(b.applied) != 0 {
					t.Errorf("applied = %+v, want nothing", b.applied)
				}
				if c.want != nil && (len(b.applied) != 1 || !reflect.DeepEqual(b.applied[0], *c.want)) {
					t.Errorf("applied = %+v, want %+v", b.applied, *c.want)
				}
			}
			if c.want == nil && api.posted != nil {
				t.Errorf("posted = %+v, want none, as for any API failure", api.posted)
			}
		})
	}
}

func TestReconcileBackendsAreIndependent(t *testing.T) {
	up := []PeerStatus{{Name: peerName("a"), Connected: true}}
	broken := &fakeBackend{applyErr: errors.New("apply broke"), statusErr: errors.New("status broke"),
		statuses: []PeerStatus{{Name: peerName("b")}}}
	half := &fakeBackend{applyErr: errors.New("half broke"), statuses: []PeerStatus{{Name: peerName("c")}}}
	works := &fakeBackend{statuses: up}
	api := &fakeAPI{}
	err := Reconcile(testContext(t), api, []Backend{broken, half, works})
	for _, want := range []string{"apply broke", "status broke", "half broke"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
	want := [][]PeerStatus{{{Name: peerName("c")}, up[0]}}
	if len(works.applied) != 1 || !reflect.DeepEqual(api.posted, want) {
		t.Errorf("posted = %+v, want %+v", api.posted, want)
	}

	// Nothing could be read: there is nothing to report.
	api = &fakeAPI{}
	_ = Reconcile(testContext(t), api, []Backend{broken})
	if api.posted != nil {
		t.Errorf("posted = %+v, want none", api.posted)
	}
}

func TestReconcileHungBackendDoesNotStarveOthers(t *testing.T) {
	defer func(d time.Duration) { applyTimeout = d }(applyTimeout)
	applyTimeout = 50 * time.Millisecond
	hung, works := &fakeBackend{block: true}, &fakeBackend{}
	api := &fakeAPI{}
	if err := Reconcile(testContext(t), api, []Backend{hung, works}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if len(works.applied) != 1 || len(api.posted) != 1 {
		t.Errorf("applied = %d, posted = %d", len(works.applied), len(api.posted))
	}
}

func TestRunLogsRepeatedErrorOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(testContext(t))
	log, buf := bufferLogger()
	api := &fakeAPI{}
	api.onCall = func(n int) {
		switch {
		case n <= 4: // only the ephemeral port differs
			api.err = fmt.Errorf("read tcp 192.0.2.1:%d->192.0.2.2:443: refused", 40000+n)
		case n <= 6:
			api.err = nil
		case n == 7:
			api.err = errors.New("another failure")
		default:
			cancel()
		}
	}
	b := &fakeBackend{}
	Run(ctx, api, []Backend{b}, time.Millisecond, log)
	out := buf.String()
	for text, want := range map[string]int{"refused": 1, "another failure": 1, "recovered": 1, "stopped": 1, "level=": 5} {
		if got := strings.Count(out, text); got != want {
			t.Errorf("%q logged %d times, want %d:\n%s", text, got, want, out)
		}
	}
	if api.calls != 8 || len(b.applied) != 2 {
		t.Errorf("calls = %d, applied = %d", api.calls, len(b.applied))
	}
}

func TestRunStopsWithoutRemovingPeers(t *testing.T) {
	ctx, cancel := context.WithCancel(testContext(t))
	f := newFakeWG()
	w := newTestWireGuard(t, f)
	log, _ := bufferLogger()
	api := &fakeAPI{peers: Peers{WireGuard: []WireGuardPeer{wgPeer("a", 1, "198.18.64.10")}}}
	api.onCall = func(n int) {
		if n == 2 {
			cancel()
			api.peers, api.err = Peers{}, context.Canceled
		}
	}
	Run(ctx, api, []Backend{w}, time.Millisecond, log)
	if len(f.peers) != 1 {
		t.Errorf("peers = %v, want the peer kept", f.peers)
	}
}

func TestNoSecretsInLogs(t *testing.T) {
	log, buf := bufferLogger()
	peer, wg := ovpnPeer("a", "s3cret", "198.18.0.10"), wgPeer("b", 1, "198.18.64.10")
	failWG := wgPeer("c", 2, "198.18.64.11")
	ctx, cancel := context.WithCancel(testContext(t))
	defer cancel()
	requests := 0
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := fmt.Sprintf(`"data":{"openvpn":[{"name":%q,"password_sha256":%q,"address":"198.18.0.10"},{"name":%q,"password_sha256":%q,"address":"192.0.2.1"}],
			"wireguard":[{"name":%q,"public_key":%q,"address":"198.18.64.10"},{"name":%q,"public_key":%q,"address":"198.18.64.11"}]}`,
			peer.Name, peer.PasswordSHA256, peerName("d"), peer.PasswordSHA256, wg.Name, wg.PublicKey, failWG.Name, failWG.PublicKey)
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		requests++
		switch requests {
		case 1:
			w.WriteHeader(500)
			io.WriteString(w, testToken+body)
		case 2:
			io.WriteString(w, `{"success":true,`+body+`}`)
		default:
			cancel()
		}
	}))
	m := newFakeManagement(t, fakeSession{peer.Name, "198.18.0.10", 1}, fakeSession{peerName("z"), "198.18.0.99", 1})
	f := newFakeWG()
	f.add(publicKey(9), "198.18.64.99/32", 0)
	f.failSet = failWG.PublicKey
	ovpn := NewOpenVPN(filepath.Join(t.TempDir(), "state"), m.path, log)
	wireguard := NewWireGuard("wg-routers", t.TempDir(), log)
	wireguard.run = f.run
	Run(ctx, c, []Backend{ovpn, wireguard}, time.Millisecond, log)

	out := buf.String()
	for _, want := range []string{"status 500", peerName("c"), peerName("d"), peerName("z")} {
		if !strings.Contains(out, want) {
			t.Errorf("log does not mention %q:\n%s", want, out)
		}
	}
	for _, secret := range []string{testToken, "s3cret", peer.PasswordSHA256, wg.PublicKey, failWG.PublicKey, publicKey(9), fakePrivateKey} {
		if strings.Contains(out, secret) {
			t.Errorf("log contains secret %q:\n%s", secret, out)
		}
	}
}
