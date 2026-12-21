package vpnagent

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func newTestWireGuard(t *testing.T, f *fakeWG) *WireGuard {
	log, _ := bufferLogger()
	w := NewWireGuard("wg-routers", t.TempDir(), log)
	w.run = f.run
	w.now = func() time.Time { return ovpnNow }
	return w
}

func TestWireGuardApply(t *testing.T) {
	f := newFakeWG()
	f.add(publicKey(1), "198.18.64.10/32", 0)                // correct
	f.add(publicKey(2), "198.18.64.99/32", 0)                // wrong address
	f.add(publicKey(3), "198.18.64.12/32,192.168.0.0/16", 0) // too much
	f.add(publicKey(4), "198.18.64.13/32", 0)                // no longer wanted
	f.add(publicKey(5), "(none)", 0)                         // nothing
	w := newTestWireGuard(t, f)
	desired := Peers{WireGuard: []WireGuardPeer{
		wgPeer("a", 1, "198.18.64.10"), wgPeer("b", 2, "198.18.64.11"), wgPeer("c", 3, "198.18.64.12"),
		wgPeer("e", 5, "198.18.64.14"), wgPeer("f", 6, "198.18.64.13"), // takes over the removed peer's address
	}}
	mustApply(t, w, desired)
	want := []string{
		"wg set wg-routers peer " + publicKey(4) + " remove",
		"wg set wg-routers peer " + publicKey(2) + " allowed-ips 198.18.64.11/32",
		"wg set wg-routers peer " + publicKey(3) + " allowed-ips 198.18.64.12/32",
		"wg set wg-routers peer " + publicKey(5) + " allowed-ips 198.18.64.14/32",
		"wg set wg-routers peer " + publicKey(6) + " allowed-ips 198.18.64.13/32",
	}
	if !reflect.DeepEqual(f.commands, want) {
		t.Errorf("commands = %q\nwant       %q", f.commands, want)
	}

	f.commands = nil
	mustApply(t, w, desired)
	if f.commands != nil {
		t.Errorf("second apply ran %q", f.commands)
	}
}

func TestWireGuardApplyContinuesAfterFailure(t *testing.T) {
	f := newFakeWG()
	f.failSet = publicKey(1)
	w := newTestWireGuard(t, f)
	err := w.Apply(testContext(t), Peers{WireGuard: []WireGuardPeer{wgPeer("a", 1, "198.18.64.10"), wgPeer("b", 2, "198.18.64.11")}})
	if err == nil || !strings.Contains(err.Error(), peerName("a")) || strings.Contains(err.Error(), publicKey(1)) {
		t.Errorf("err = %v, want the peer name and no key", err)
	}
	if f.peers[publicKey(2)] == nil {
		t.Error("the second peer was not set")
	}
}

// After a hub restart the interface has no peers. The router notices only when
// its session is about two minutes old, so the hub has to speak first.
func TestWireGuardCallsRoutersBackAfterRestart(t *testing.T) {
	f := newFakeWG()
	f.add(publicKey(1), "198.18.64.10/32", ovpnNow.Unix())
	f.add(publicKey(2), "198.18.64.11/32", ovpnNow.Unix())
	w := newTestWireGuard(t, f)
	both := Peers{WireGuard: []WireGuardPeer{wgPeer("a", 1, "198.18.64.10"), wgPeer("b", 2, "198.18.64.11")}}
	mustApply(t, w, both)
	mustApply(t, w, Peers{WireGuard: both.WireGuard[:1]}) // the second is revoked: forgotten

	restarted := newFakeWG()
	log, _ := bufferLogger()
	again := NewWireGuard("wg-routers", w.stateDir, log)
	again.run = restarted.run
	mustApply(t, again, both)
	want := []string{
		"wg set wg-routers peer " + publicKey(1) + " allowed-ips 198.18.64.10/32 endpoint 192.0.2.9:4000 persistent-keepalive 25",
		"wg set wg-routers peer " + publicKey(1) + " persistent-keepalive 0",
		"wg set wg-routers peer " + publicKey(2) + " allowed-ips 198.18.64.11/32",
	}
	if !reflect.DeepEqual(restarted.commands, want) {
		t.Errorf("commands = %q\nwant       %q", restarted.commands, want)
	}
}

func TestWireGuardIgnoresDamagedEndpoints(t *testing.T) {
	for _, content := range []string{"", "{", `{"` + publicKey(1) + `":"--help"}`} {
		f := newFakeWG()
		w := newTestWireGuard(t, f)
		if err := os.WriteFile(filepath.Join(w.stateDir, wgEndpointsFile), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		mustApply(t, w, Peers{WireGuard: []WireGuardPeer{wgPeer("a", 1, "198.18.64.10")}})
		if want := []string{"wg set wg-routers peer " + publicKey(1) + " allowed-ips 198.18.64.10/32"}; !reflect.DeepEqual(f.commands, want) {
			t.Errorf("%q: commands = %q", content, f.commands)
		}
	}
}

func TestWireGuardConnected(t *testing.T) {
	f := newFakeWG()
	now := ovpnNow.Unix()
	f.add(publicKey(1), "198.18.64.10/32", now-179)
	f.add(publicKey(2), "198.18.64.11/32", now-181)
	f.add(publicKey(3), "198.18.64.12/32", 0)
	w := newTestWireGuard(t, f)
	mustApply(t, w, Peers{WireGuard: []WireGuardPeer{
		wgPeer("a", 1, "198.18.64.10"), wgPeer("b", 2, "198.18.64.11"), wgPeer("c", 3, "198.18.64.12")}})
	got, err := w.Status(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	seenA, seenB := ovpnNow.Add(-179*time.Second), ovpnNow.Add(-181*time.Second)
	want := []PeerStatus{{peerName("a"), true, &seenA}, {peerName("b"), false, &seenB}, {peerName("c"), false, nil}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("status = %+v\nwant     %+v", got, want)
	}
}

func TestWireGuardDumpFailure(t *testing.T) {
	f := newFakeWG()
	f.failShow = errors.New("no such device")
	w := newTestWireGuard(t, f)
	if err := w.Apply(testContext(t), Peers{}); err == nil {
		t.Error("Apply must fail")
	}
	if _, err := w.Status(testContext(t)); err == nil {
		t.Error("Status must fail")
	}
	for _, dump := range []string{"", "a\tb\n", fakePrivateKey + "\tpub\t51820\toff\nkey\tbad\n",
		fakePrivateKey + "\tpub\t51820\toff\nkey\t(none)\t(none)\t(none)\tsoon\t0\t0\toff\n"} {
		_, err := parseWireGuardDump([]byte(dump))
		if err == nil || strings.Contains(err.Error(), fakePrivateKey) {
			t.Errorf("parse(%q) = %v", dump, err)
		}
	}
}

func TestRunCommand(t *testing.T) {
	out, err := runCommand(testContext(t), "printf", "%s", "$(id); a b")
	if err != nil || string(out) != "$(id); a b" {
		t.Errorf("out = %q, %v; arguments must not reach a shell", out, err)
	}
	if _, err := runCommand(testContext(t), "ls", "/does-not-exist"); err == nil || !strings.Contains(err.Error(), "does-not-exist") {
		t.Errorf("err = %v, want stderr in it", err)
	}
}
