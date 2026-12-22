package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/modules/mikrotik/domain"
	"zyad.cloud/internal/modules/mikrotik/repository"
)

const hubTestToken = "example-hub-token-0123456789-abcdefghij"

type fakeHub struct {
	peers    []repository.VPNPeer
	statuses []repository.VPNPeerStatus
	saved    int
}

func (f *fakeHub) Peers(context.Context) ([]repository.VPNPeer, error) { return f.peers, nil }
func (f *fakeHub) SaveStatus(_ context.Context, s []repository.VPNPeerStatus) error {
	f.saved++
	f.statuses = s
	return nil
}

func hubEngine(hub *fakeHub, token string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	NewVPNHubHandler(hub, token).RegisterRoutes(r.Group("/api/v1"))
	return r
}

func hubRequest(r http.Handler, method, path, auth, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestHubAuth(t *testing.T) {
	r := hubEngine(&fakeHub{}, hubTestToken)
	const path = "/api/v1/internal/vpn/peers"
	var first string
	for _, auth := range []string{"", "Bearer ", "Bearer wrong", "Bearer " + hubTestToken + " ", "Basic " + hubTestToken, hubTestToken, "Bearer " + hubTestToken[:10]} {
		w := hubRequest(r, http.MethodGet, path, auth, "")
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("auth %q: status %d, want 401", auth, w.Code)
		}
		if first == "" {
			first = w.Body.String()
		} else if w.Body.String() != first {
			t.Fatalf("auth %q: body differs: %s vs %s", auth, w.Body, first)
		}
	}
	if w := hubRequest(r, http.MethodGet, path, "Bearer "+hubTestToken, ""); w.Code != http.StatusOK {
		t.Fatalf("valid token: status %d body %s", w.Code, w.Body)
	}
	if w := hubRequest(r, http.MethodPost, "/api/v1/internal/vpn/status", "", `{"peers":[]}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("status without token: %d", w.Code)
	}
	// An unconfigured token must never authenticate anything.
	empty := hubEngine(&fakeHub{}, "")
	if w := hubRequest(empty, http.MethodGet, path, "Bearer ", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("empty token: status %d", w.Code)
	}
}

func TestHubPeersEmptyArrays(t *testing.T) {
	w := hubRequest(hubEngine(&fakeHub{}, hubTestToken), http.MethodGet, "/api/v1/internal/vpn/peers", "Bearer "+hubTestToken, "")
	if got := w.Body.String(); !strings.Contains(got, `"openvpn":[]`) || !strings.Contains(got, `"wireguard":[]`) {
		t.Fatalf("body = %s", got)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", w.Header().Get("Cache-Control"))
	}
}

func TestHubPeersShape(t *testing.T) {
	hub := &fakeHub{peers: []repository.VPNPeer{
		{Name: "r-aaa", Protocol: domain.VPNOpenVPN, Address: mustAddr("198.18.0.2"), Credential: repository.VPNCredential{PasswordSHA256: strings.Repeat("a", 64)}},
		{Name: "r-bbb", Protocol: domain.VPNWireGuard, Address: mustAddr("198.18.64.2"), Credential: repository.VPNCredential{WireGuardPublicKey: "PUBKEY="}},
	}}
	w := hubRequest(hubEngine(hub, hubTestToken), http.MethodGet, "/api/v1/internal/vpn/peers", "Bearer "+hubTestToken, "")
	body := w.Body.String()
	for _, want := range []string{
		`"openvpn":[{"name":"r-aaa","password_sha256":"` + strings.Repeat("a", 64) + `","address":"198.18.0.2"}]`,
		`"wireguard":[{"name":"r-bbb","public_key":"PUBKEY=","address":"198.18.64.2"}]`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %s: %s", want, body)
		}
	}
}

func TestHubStatusLimits(t *testing.T) {
	post := func(body string) (*httptest.ResponseRecorder, *fakeHub) {
		hub := &fakeHub{}
		return hubRequest(hubEngine(hub, hubTestToken), http.MethodPost, "/api/v1/internal/vpn/status", "Bearer "+hubTestToken, body), hub
	}
	// Realistic entry: 22-character name plus last_seen_at, ~89 bytes each.
	peer := `{"name":"r-0123456789abcdef01","connected":true,"last_seen_at":"2026-12-21T10:00:00Z"}`
	atLimit := `{"peers":[` + strings.TrimSuffix(strings.Repeat(peer+",", maxHubStatusPeers), ",") + `]}`
	if w, hub := post(atLimit); w.Code != http.StatusNoContent || len(hub.statuses) != maxHubStatusPeers {
		t.Fatalf("at limit: status %d, saved %d", w.Code, len(hub.statuses))
	}
	if len(atLimit) <= 1<<20 || len(atLimit) > maxHubStatusBytes {
		t.Fatalf("test body is %d bytes, must exceed 1 MiB and fit the limit", len(atLimit))
	}
	over := `{"peers":[` + strings.TrimSuffix(strings.Repeat(peer+",", maxHubStatusPeers+1), ",") + `]}`
	if w, hub := post(over); w.Code != http.StatusUnprocessableEntity || hub.saved != 0 {
		t.Fatalf("too many peers: status %d saved %d", w.Code, hub.saved)
	}
	huge := `{"peers":[{"name":"` + strings.Repeat("x", maxHubStatusBytes) + `","connected":true}]}`
	if w, hub := post(huge); w.Code != http.StatusUnprocessableEntity || hub.saved != 0 {
		t.Fatalf("too large: status %d saved %d", w.Code, hub.saved)
	}
	for _, bad := range []string{``, `not json`, `{}`, `{"peers":null}`, `{"peers":[{"name":"r-a","connected":true,"last_seen_at":"yesterday"}]}`, `{"peers":[]} {"x":1}`} {
		if w, hub := post(bad); w.Code != http.StatusUnprocessableEntity || hub.saved != 0 {
			t.Errorf("%q: status %d saved %d, want 422", bad, w.Code, hub.saved)
		}
	}
}

func TestHubStatusEmptyArrayIsAccepted(t *testing.T) {
	hub := &fakeHub{}
	w := hubRequest(hubEngine(hub, hubTestToken), http.MethodPost, "/api/v1/internal/vpn/status", "Bearer "+hubTestToken, `{"peers":[]}`)
	if w.Code != http.StatusNoContent || hub.saved != 1 {
		t.Fatalf("status %d saved %d, want 204 and one save", w.Code, hub.saved)
	}
}

func TestHubStatusClampsFutureAndSkipsEmptyNames(t *testing.T) {
	hub := &fakeHub{}
	future := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	past := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	body := `{"peers":[{"name":"r-a","connected":true,"last_seen_at":"` + future + `"},` +
		`{"name":"r-b","connected":false,"last_seen_at":"` + past.Format(time.RFC3339) + `"},` +
		`{"name":"","connected":true},{"name":"r-c","connected":true}]}`
	before := time.Now()
	w := hubRequest(hubEngine(hub, hubTestToken), http.MethodPost, "/api/v1/internal/vpn/status", "Bearer "+hubTestToken, body)
	if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
		t.Fatalf("status %d body %s", w.Code, w.Body)
	}
	if len(hub.statuses) != 3 {
		t.Fatalf("saved %d statuses, want 3 (empty name skipped): %+v", len(hub.statuses), hub.statuses)
	}
	if a := hub.statuses[0]; a.Name != "r-a" || a.LastSeenAt == nil || a.LastSeenAt.Before(before) || a.LastSeenAt.After(time.Now()) {
		t.Fatalf("future last_seen_at not clamped to now: %+v", a)
	}
	if b := hub.statuses[1]; b.LastSeenAt == nil || !b.LastSeenAt.Equal(past) || b.Connected {
		t.Fatalf("past value changed: %+v", b)
	}
	if c := hub.statuses[2]; c.LastSeenAt != nil {
		t.Fatalf("omitted last_seen_at must stay nil: %+v", c)
	}
}

func mustAddr(s string) netip.Addr { return netip.MustParseAddr(s) }
