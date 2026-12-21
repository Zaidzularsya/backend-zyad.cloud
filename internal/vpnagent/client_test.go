package vpnagent

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testToken = "example-hub-token-0123456789"

func tokenFile(t *testing.T, token string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func testClient(t *testing.T, h http.Handler) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := NewClient(srv.URL+"/api/v1", tokenFile(t, testToken))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestClientRequiresHTTPS(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://api.example.test/api/v1": true,
		"http://127.0.0.1:3000/api/v1":    true,
		"http://localhost:3000":           true,
		"http://api.example.test":         false,
		"http://localhost.example.test":   false,
		"http://127.0.0.1.example.test":   false,
		"http://127.0.0.1@example.test":   false,
		"https://user:pw@example.test":    false,
		"https://api.example.test/?a=b":   false,
		"ftp://127.0.0.1":                 false,
		"api.example.test":                false,
		"https://":                        false,
	} {
		_, err := NewClient(raw, "/token")
		if (err == nil) != ok {
			t.Errorf("NewClient(%q) error = %v, want ok=%v", raw, err, ok)
		}
		if err != nil && strings.Contains(err.Error(), "pw") {
			t.Errorf("error leaks the url password: %v", err)
		}
	}
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	followed := false
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed = true
			io.WriteString(w, `{"success":true,"data":{"openvpn":[],"wireguard":[]}}`)
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	if _, err := c.Peers(testContext(t)); err == nil || followed {
		t.Fatalf("err = %v, followed = %v", err, followed)
	}
}

func TestClientPeers(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/internal/vpn/peers" ||
			r.Header.Get("Authorization") != "Bearer "+testToken || r.UserAgent() != "vpnagent" {
			t.Errorf("unexpected request %s %s %v", r.Method, r.URL, r.Header)
		}
		io.WriteString(w, `{"success":true,"message":"success","data":{
			"openvpn":[{"name":"`+peerName("a")+`","password_sha256":"`+passwordHash("x")+`","address":"198.18.0.10"}],
			"wireguard":[{"name":"`+peerName("b")+`","public_key":"`+publicKey(1)+`","address":"nonsense"}]}}`)
	}))
	got, err := c.Peers(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.OpenVPN) != 1 || got.OpenVPN[0] != ovpnPeer("a", "x", "198.18.0.10") {
		t.Errorf("openvpn = %+v", got.OpenVPN)
	}
	// One unreadable address must not reject the list: it arrives as the zero
	// Addr, which validation skips.
	want := WireGuardPeer{Name: peerName("b"), PublicKey: publicKey(1), Address: netip.Addr{}}
	if len(got.WireGuard) != 1 || got.WireGuard[0] != want {
		t.Errorf("wireguard = %+v", got.WireGuard)
	}
}

func TestClientSendStatus(t *testing.T) {
	var body map[string]any
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/internal/vpn/status" ||
			r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Authorization") != "Bearer "+testToken {
			t.Errorf("unexpected request %s %s %v", r.Method, r.URL, r.Header)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	seen := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	err := c.SendStatus(testContext(t), []PeerStatus{{Name: "x", Connected: true, LastSeenAt: &seen}, {Name: "y"}})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(body)
	want := `{"peers":[{"connected":true,"last_seen_at":"2026-12-21T10:00:00Z","name":"x"},{"connected":false,"last_seen_at":null,"name":"y"}]}`
	if string(got) != want {
		t.Errorf("body = %s\nwant   %s", got, want)
	}

	// The API rejects a null list, so nil must be sent as [].
	if err := c.SendStatus(testContext(t), nil); err != nil {
		t.Fatal(err)
	}
	if list, ok := body["peers"].([]any); !ok || len(list) != 0 {
		t.Errorf("peers = %#v, want an empty array", body["peers"])
	}
}

func TestClientSendStatusFailure(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(422) }))
	if err := c.SendStatus(testContext(t), nil); err == nil {
		t.Fatal("422 must be an error")
	}
}

func TestClientRereadsToken(t *testing.T) {
	var got []string
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusNoContent)
	}))
	_ = c.SendStatus(testContext(t), nil)
	if err := os.WriteFile(c.tokenFile, []byte("rotated"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = c.SendStatus(testContext(t), nil)
	if len(got) != 2 || got[0] != "Bearer "+testToken || got[1] != "Bearer rotated" {
		t.Fatalf("authorization = %q", got)
	}

	for _, bad := range []string{"", "two words", "bad\x01byte"} {
		if err := os.WriteFile(c.tokenFile, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		err := c.SendStatus(testContext(t), nil)
		if err == nil || (bad != "" && strings.Contains(err.Error(), bad)) {
			t.Errorf("token %q: err = %v", bad, err)
		}
	}
	if len(got) != 2 {
		t.Errorf("a bad token was sent: %q", got)
	}
}
