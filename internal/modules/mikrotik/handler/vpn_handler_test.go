package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/mikrotik"
	"zyad.cloud/internal/modules/mikrotik/domain"
	"zyad.cloud/internal/modules/mikrotik/service"
)

const vpnTestScript = "/interface wireguard add name=zyad-vpn private-key=\"SECRET-KEY\""

type fakeVPNService struct {
	enabled   bool
	createErr error
	enableErr error
	rotateErr error
	calls     int
	created   service.VPNCreateInput
	enabledIn service.VPNRotateInput
	enabledID string
	rotated   service.VPNRotateInput
	rotatedID string
}

func (f *fakeVPNService) Enabled() bool { return f.enabled }
func (f *fakeVPNService) Create(_ context.Context, _ coretenant.Scope, in service.VPNCreateInput) (service.VPNScriptResult, error) {
	f.calls++
	f.created = in
	if f.createErr != nil {
		return service.VPNScriptResult{}, f.createErr
	}
	return service.VPNScriptResult{Router: vpnRouter(), Script: vpnTestScript}, nil
}
func (f *fakeVPNService) Enable(_ context.Context, _ coretenant.Scope, id string, in service.VPNRotateInput) (service.VPNScriptResult, error) {
	f.calls++
	f.enabledID, f.enabledIn = id, in
	if f.enableErr != nil {
		return service.VPNScriptResult{}, f.enableErr
	}
	return service.VPNScriptResult{Router: vpnRouter(), Script: vpnTestScript}, nil
}
func (f *fakeVPNService) Rotate(_ context.Context, _ coretenant.Scope, id string, in service.VPNRotateInput) (service.VPNScriptResult, error) {
	f.calls++
	f.rotatedID, f.rotated = id, in
	if f.rotateErr != nil {
		return service.VPNScriptResult{}, f.rotateErr
	}
	return service.VPNScriptResult{Router: vpnRouter(), Script: vpnTestScript}, nil
}

type fakeVPNRouters struct {
	router  domain.Router
	err     error
	dropped []string
}

func (f *fakeVPNRouters) Get(context.Context, coretenant.Scope, string) (domain.Router, error) {
	return f.router, f.err
}
func (f *fakeVPNRouters) DropStats(_ coretenant.Scope, id string) { f.dropped = append(f.dropped, id) }

func vpnRouter() domain.Router {
	r := sampleRouter()
	seen := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	r.VPN = &domain.RouterVPN{
		Protocol: domain.VPNWireGuard, PeerName: "r-secretpeername", Connected: true, LastSeenAt: &seen,
	}
	return r
}

const vpnRouterID = "22222222-2222-2222-2222-222222222222"

func vpnEngine(t *testing.T, svc VPNService, routers VPNRouters) *gin.Engine {
	r := newTestRouter(t)
	NewVPNHandler(svc, routers).RegisterRoutes(r.Group("/app/mikrotik"), nil, nil)
	return r
}

func TestVPNStatusEndpoint(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		r := vpnEngine(t, &fakeVPNService{enabled: enabled}, &fakeVPNRouters{})
		w := performJSON(r, http.MethodGet, "/app/mikrotik/vpn", "")
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d", w.Code)
		}
		var body struct {
			Data struct {
				Enabled bool `json:"enabled"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Data.Enabled != enabled {
			t.Fatalf("enabled = %v (want %v), body %s", body.Data.Enabled, enabled, w.Body)
		}
	}
}

func TestVPNCreate(t *testing.T) {
	svc := &fakeVPNService{enabled: true}
	r := vpnEngine(t, svc, &fakeVPNRouters{})
	w := performJSON(r, http.MethodPost, "/app/mikrotik/routers/vpn", `{"name":" edge ","version":"v7","port":8729}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d body %s", w.Code, w.Body)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	var body struct {
		Data struct {
			Router map[string]any `json:"router"`
			Script string         `json:"script"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Data.Script != vpnTestScript {
		t.Fatalf("script = %q", body.Data.Script)
	}
	vpn, _ := body.Data.Router["vpn"].(map[string]any)
	if vpn["protocol"] != "wireguard" || vpn["connected"] != true || vpn["last_seen_at"] == nil {
		t.Fatalf("router.vpn = %v", body.Data.Router["vpn"])
	}
	if strings.Contains(w.Body.String(), "r-secretpeername") || strings.Contains(w.Body.String(), "peer_name") {
		t.Fatalf("peer name leaked: %s", w.Body)
	}
	if svc.created.Name != " edge " || svc.created.Version != "v7" || svc.created.Port != 8729 {
		t.Fatalf("service input = %+v", svc.created)
	}
}

func TestVPNEnableDropsStatsAndNoStore(t *testing.T) {
	svc := &fakeVPNService{enabled: true}
	routers := &fakeVPNRouters{}
	r := vpnEngine(t, svc, routers)
	w := performJSON(r, http.MethodPost, "/app/mikrotik/routers/"+vpnRouterID+"/vpn", `{"version":"v6","protocol":"openvpn","port":8728}`)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status = %d cache = %q body %s", w.Code, w.Header().Get("Cache-Control"), w.Body)
	}
	if svc.enabledID != vpnRouterID || svc.enabledIn.Version != "v6" || svc.enabledIn.Protocol != "openvpn" || svc.enabledIn.Port != 8728 {
		t.Fatalf("enable input = %q %+v", svc.enabledID, svc.enabledIn)
	}
	if len(routers.dropped) != 1 || routers.dropped[0] != vpnRouterID {
		t.Fatalf("dropped = %v", routers.dropped)
	}
}

func TestVPNRotateDropsStatsAndNoStore(t *testing.T) {
	svc := &fakeVPNService{enabled: true}
	routers := &fakeVPNRouters{}
	r := vpnEngine(t, svc, routers)
	w := performJSON(r, http.MethodPost, "/app/mikrotik/routers/"+vpnRouterID+"/vpn/script", `{"version":"v6","protocol":"openvpn"}`)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status = %d cache = %q body %s", w.Code, w.Header().Get("Cache-Control"), w.Body)
	}
	if svc.rotatedID != vpnRouterID || svc.rotated.Version != "v6" || svc.rotated.Protocol != "openvpn" {
		t.Fatalf("rotate input = %q %+v", svc.rotatedID, svc.rotated)
	}
	if len(routers.dropped) != 1 || routers.dropped[0] != vpnRouterID {
		t.Fatalf("dropped = %v", routers.dropped)
	}
}

func TestVPNPostValidation(t *testing.T) {
	for _, body := range []string{
		`{}`, `{"name":"a"}`, `{"name":"a","version":"v5"}`, `{"name":"a","version":"v7","protocol":"ipsec"}`,
		`{"name":"a","version":"v7","port":70000}`,
	} {
		svc := &fakeVPNService{enabled: true}
		w := performJSON(vpnEngine(t, svc, &fakeVPNRouters{}), http.MethodPost, "/app/mikrotik/routers/vpn", body)
		if w.Code != http.StatusUnprocessableEntity || svc.calls != 0 {
			t.Errorf("%s: status %d calls %d, want 422 and no service call", body, w.Code, svc.calls)
		}
	}
}

func TestVPNPostsRefusedWhenDisabled(t *testing.T) {
	svc := &fakeVPNService{enabled: false}
	r := vpnEngine(t, svc, &fakeVPNRouters{})
	for _, path := range []string{"/app/mikrotik/routers/vpn", "/app/mikrotik/routers/" + vpnRouterID + "/vpn", "/app/mikrotik/routers/" + vpnRouterID + "/vpn/script"} {
		w := performJSON(r, http.MethodPost, path, `{"name":"a","version":"v7"}`)
		code, _ := errorBody(t, w.Body.Bytes())
		if w.Code != http.StatusConflict || code != "MIKROTIK_VPN_DISABLED" || svc.calls != 0 {
			t.Errorf("%s: status %d code %q calls %d", path, w.Code, code, svc.calls)
		}
	}
}

func TestVPNErrorMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{mikrotik.ErrVPNDisabled, http.StatusConflict, "MIKROTIK_VPN_DISABLED"},
		{mikrotik.ErrNotVPNRouter, http.StatusConflict, "MIKROTIK_NOT_VPN_ROUTER"},
		{mikrotik.ErrAlreadyVPNRouter, http.StatusConflict, "MIKROTIK_ALREADY_VPN_ROUTER"},
		{mikrotik.ErrVPNAddressExhausted, http.StatusServiceUnavailable, "MIKROTIK_VPN_ADDRESS_EXHAUSTED"},
		{mikrotik.ErrRouterNotFound, http.StatusNotFound, "MIKROTIK_ROUTER_NOT_FOUND"},
	}
	for _, tc := range cases {
		svc := &fakeVPNService{enabled: true, rotateErr: tc.err}
		w := performJSON(vpnEngine(t, svc, &fakeVPNRouters{}), http.MethodPost,
			"/app/mikrotik/routers/"+vpnRouterID+"/vpn/script", `{"version":"v7"}`)
		code, _ := errorBody(t, w.Body.Bytes())
		if w.Code != tc.status || code != tc.code {
			t.Errorf("%v: status %d code %q, want %d %s", tc.err, w.Code, code, tc.status, tc.code)
		}
	}
}

func TestVPNCleanupScript(t *testing.T) {
	get := func(r domain.Router, err error, enabled bool) (int, string, string) {
		eng := vpnEngine(t, &fakeVPNService{enabled: enabled}, &fakeVPNRouters{router: r, err: err})
		w := performJSON(eng, http.MethodGet, "/app/mikrotik/routers/"+vpnRouterID+"/vpn/cleanup-script", "")
		code, _ := errorBody(t, w.Body.Bytes())
		var body struct {
			Data struct {
				Script string `json:"script"`
			} `json:"data"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return w.Code, code, body.Data.Script
	}
	wg := vpnRouter()
	if status, _, script := get(wg, nil, false); status != http.StatusOK || script != service.RenderVPNCleanupScript(7) {
		t.Fatalf("wireguard router with flag off: status %d, script match %v", status, script == service.RenderVPNCleanupScript(7))
	}
	ov6 := vpnRouter()
	ov6.VPN.Protocol, ov6.RouterOSVersion = domain.VPNOpenVPN, "6.49.10 (long-term)"
	if status, _, script := get(ov6, nil, true); status != http.StatusOK || script != service.RenderVPNCleanupScript(6) {
		t.Fatalf("openvpn v6: status %d", status)
	}
	ov7 := vpnRouter()
	ov7.VPN.Protocol, ov7.RouterOSVersion = domain.VPNOpenVPN, "7.8 (stable)"
	if status, _, script := get(ov7, nil, true); status != http.StatusOK || script != service.RenderVPNCleanupScript(7) {
		t.Fatalf("openvpn v7: status %d", status)
	}
	// An unchecked v7+OpenVPN router can explicitly request ?version=v7.
	unchecked := vpnRouter()
	unchecked.VPN.Protocol, unchecked.RouterOSVersion = domain.VPNOpenVPN, ""
	eng := vpnEngine(t, &fakeVPNService{enabled: true}, &fakeVPNRouters{router: unchecked})
	w := performJSON(eng, http.MethodGet, "/app/mikrotik/routers/"+vpnRouterID+"/vpn/cleanup-script?version=v7", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "wireguard") {
		t.Fatalf("unchecked openvpn ?version=v7: status %d body %s", w.Code, w.Body)
	}
	wBad := performJSON(eng, http.MethodGet, "/app/mikrotik/routers/"+vpnRouterID+"/vpn/cleanup-script?version=v5", "")
	if wBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid version query: status %d, want 422", wBad.Code)
	}
	regular := sampleRouter()
	if status, code, _ := get(regular, nil, true); status != http.StatusConflict || code != "MIKROTIK_NOT_VPN_ROUTER" {
		t.Fatalf("regular router: status %d code %q", status, code)
	}
	if status, code, _ := get(domain.Router{}, mikrotik.ErrRouterNotFound, true); status != http.StatusNotFound || code != "MIKROTIK_ROUTER_NOT_FOUND" {
		t.Fatalf("missing router: status %d code %q", status, code)
	}
}

func TestVPNRoutesRequirePermissions(t *testing.T) {
	routes := []struct{ method, path, perm string }{
		{http.MethodGet, "/app/mikrotik/vpn", "mikrotik_router.read"},
		{http.MethodPost, "/app/mikrotik/routers/vpn", "mikrotik_router.create"},
		{http.MethodPost, "/app/mikrotik/routers/" + vpnRouterID + "/vpn", "mikrotik_router.update"},
		{http.MethodPost, "/app/mikrotik/routers/" + vpnRouterID + "/vpn/script", "mikrotik_router.update"},
		{http.MethodGet, "/app/mikrotik/routers/" + vpnRouterID + "/vpn/cleanup-script", "mikrotik_router.read"},
	}
	for _, rt := range routes {
		checker := &recordingChecker{}
		svc := &fakeVPNService{enabled: true}
		r := newTestRouter(t)
		r.Use(func(c *gin.Context) { permissionmiddleware.SetUserID(c, "user-1") })
		NewVPNHandler(svc, &fakeVPNRouters{router: vpnRouter()}).RegisterRoutes(r.Group("/app/mikrotik"), checker, nil)
		w := performJSON(r, rt.method, rt.path, `{"name":"a","version":"v7"}`)
		if w.Code != http.StatusForbidden || svc.calls != 0 {
			t.Errorf("%s %s: status %d calls %d, want 403", rt.method, rt.path, w.Code, svc.calls)
		}
		if len(checker.asked) == 0 || checker.asked[0] != rt.perm {
			t.Errorf("%s %s: asked %v, want %s", rt.method, rt.path, checker.asked, rt.perm)
		}
	}
}

func TestRouterResponsesNeverContainScript(t *testing.T) {
	withVPN := vpnRouter()
	withVPN.PasswordEncrypted = "v1:ciphertext"
	r := routerFor(t, &fakeService{
		getFn: func(string) (domain.Router, error) { return withVPN, nil },
		listFn: func(int, int) ([]domain.Router, int64, error) {
			return []domain.Router{withVPN, sampleRouter()}, 2, nil
		},
	})
	for _, path := range []string{"/app/mikrotik/routers", "/app/mikrotik/routers/" + vpnRouterID} {
		w := performJSON(r, http.MethodGet, path, "")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d", path, w.Code)
		}
		for _, banned := range []string{`"script"`, `"password"`, "peer_name", "r-secretpeername", "private"} {
			if strings.Contains(w.Body.String(), banned) {
				t.Errorf("%s: response contains %q: %s", path, banned, w.Body)
			}
		}
		if !strings.Contains(w.Body.String(), `"vpn"`) {
			t.Errorf("%s: response has no vpn field", path)
		}
	}
	// A regular router reports vpn: null.
	w := performJSON(r, http.MethodGet, "/app/mikrotik/routers", "")
	if !strings.Contains(w.Body.String(), `"vpn":null`) {
		t.Errorf("regular router must carry \"vpn\":null: %s", w.Body)
	}
}
