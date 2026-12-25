package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/config"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
	mikrotikdomain "zyad.cloud/internal/modules/mikrotik/domain"
	mikrotikhandler "zyad.cloud/internal/modules/mikrotik/handler"
	mikrotikservice "zyad.cloud/internal/modules/mikrotik/service"
)

const vpnTestOrg = "11111111-1111-1111-1111-111111111111"

// allowOnly grants exactly the listed permissions.
type allowOnly map[string]bool

func (a allowOnly) check(perms []string) error {
	for _, p := range perms {
		if !a[p] {
			return errors.New("denied")
		}
	}
	return nil
}
func (a allowOnly) Can(_ context.Context, _ string, perms []string) error { return a.check(perms) }
func (a allowOnly) CanOrganization(_ context.Context, _, _ string, perms []string) error {
	return a.check(perms)
}

type fakeVPNSvc struct{ enabled bool }

func (f fakeVPNSvc) Enabled() bool { return f.enabled }
func (f fakeVPNSvc) Create(context.Context, coretenant.Scope, mikrotikservice.VPNCreateInput) (mikrotikservice.VPNScriptResult, error) {
	return mikrotikservice.VPNScriptResult{Router: mikrotikdomain.Router{ID: "r"}, Script: "script"}, nil
}
func (f fakeVPNSvc) Enable(context.Context, coretenant.Scope, string, mikrotikservice.VPNRotateInput) (mikrotikservice.VPNScriptResult, error) {
	return mikrotikservice.VPNScriptResult{Router: mikrotikdomain.Router{ID: "r"}, Script: "script"}, nil
}
func (f fakeVPNSvc) Rotate(context.Context, coretenant.Scope, string, mikrotikservice.VPNRotateInput) (mikrotikservice.VPNScriptResult, error) {
	return mikrotikservice.VPNScriptResult{Router: mikrotikdomain.Router{ID: "r"}, Script: "script"}, nil
}

type fakeVPNRouterReader struct{}

func (fakeVPNRouterReader) Get(context.Context, coretenant.Scope, string) (mikrotikdomain.Router, error) {
	return mikrotikdomain.Router{}, nil
}
func (fakeVPNRouterReader) DropStats(coretenant.Scope, string) {}

func vpnRoutesEngine(t *testing.T, allow bool, perms allowOnly, enabled bool) (*gin.Engine, *countingRouterService) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc := &countingRouterService{}
	engine := gin.New()
	protected := engine.Group("/api/v1")
	protected.Use(func(c *gin.Context) {
		tc := mikrotikTenantContext(t, vpnTestOrg)
		c.Request = c.Request.WithContext(coretenant.WithContext(c.Request.Context(), tc))
		permissionmiddleware.SetUserID(c, "user-1")
		c.Next()
	})
	registerMikrotikRoutes(protected, Dependencies{
		CRMEntitlementChecker: &recordingEntitlements{allow: allow},
		PermissionChecker:     perms,
		MikrotikRouterHandler: mikrotikhandler.NewRouterHandler(svc),
		MikrotikVPNHandler:    mikrotikhandler.NewVPNHandler(fakeVPNSvc{enabled: enabled}, fakeVPNRouterReader{}),
		MikrotikRateCounter:   &fakeMikrotikCounter{counts: map[string]int64{}},
	})
	return engine, svc
}

func vpnDo(engine http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

const (
	vpnBase   = "/api/v1/app/mikrotik"
	vpnRouter = "33333333-3333-3333-3333-333333333333"
	vpnBody   = `{"name":"edge","version":"v7"}`
)

func TestVPNRoutesGates(t *testing.T) {
	all := allowOnly{"mikrotik_router.read": true, "mikrotik_router.create": true, "mikrotik_router.update": true}
	for _, rt := range []struct{ method, path string }{
		{http.MethodGet, vpnBase + "/vpn"},
		{http.MethodPost, vpnBase + "/routers/vpn"},
		{http.MethodPost, vpnBase + "/routers/" + vpnRouter + "/vpn"},
		{http.MethodPost, vpnBase + "/routers/" + vpnRouter + "/vpn/script"},
		{http.MethodGet, vpnBase + "/routers/" + vpnRouter + "/vpn/cleanup-script"},
	} {
		if engine, _ := vpnRoutesEngine(t, false, all, true); vpnDo(engine, rt.method, rt.path, vpnBody).Code != http.StatusForbidden {
			t.Errorf("%s %s without mikrotik.enabled must be 403", rt.method, rt.path)
		}
		if engine, _ := vpnRoutesEngine(t, true, allowOnly{}, true); vpnDo(engine, rt.method, rt.path, vpnBody).Code != http.StatusForbidden {
			t.Errorf("%s %s without permission must be 403", rt.method, rt.path)
		}
	}
	// create permission alone does not open the rotate route, and vice versa.
	engine, _ := vpnRoutesEngine(t, true, allowOnly{"mikrotik_router.create": true}, true)
	if w := vpnDo(engine, http.MethodPost, vpnBase+"/routers/"+vpnRouter+"/vpn/script", vpnBody); w.Code != http.StatusForbidden {
		t.Errorf("rotate with create-only permission: %d", w.Code)
	}
	engine, _ = vpnRoutesEngine(t, true, allowOnly{"mikrotik_router.update": true}, true)
	if w := vpnDo(engine, http.MethodPost, vpnBase+"/routers/vpn", vpnBody); w.Code != http.StatusForbidden {
		t.Errorf("create with update-only permission: %d", w.Code)
	}
	engine, _ = vpnRoutesEngine(t, true, all, true)
	if w := vpnDo(engine, http.MethodPost, vpnBase+"/routers/vpn", vpnBody); w.Code != http.StatusCreated {
		t.Errorf("create with permission: %d %s", w.Code, w.Body)
	}
}

func TestVPNScriptRoutesShareProbeLimit(t *testing.T) {
	all := allowOnly{"mikrotik_router.read": true, "mikrotik_router.create": true, "mikrotik_router.update": true}
	for _, path := range []string{vpnBase + "/routers/vpn", vpnBase + "/routers/" + vpnRouter + "/vpn", vpnBase + "/routers/" + vpnRouter + "/vpn/script"} {
		engine, _ := vpnRoutesEngine(t, true, all, true)
		for i := 1; i <= mikrotikProbeLimit; i++ {
			if w := vpnDo(engine, http.MethodPost, path, vpnBody); w.Code >= 400 {
				t.Fatalf("%s request %d: %d", path, i, w.Code)
			}
		}
		if w := vpnDo(engine, http.MethodPost, path, vpnBody); w.Code != http.StatusTooManyRequests {
			t.Errorf("%s request %d: status %d, want 429", path, mikrotikProbeLimit+1, w.Code)
		}
	}
}

// The static /routers/vpn must coexist with /routers/:id in Gin.
func TestVPNStaticRouteCoexistsWithRouterID(t *testing.T) {
	all := allowOnly{"mikrotik_router.read": true, "mikrotik_router.create": true, "mikrotik_router.update": true}
	engine, svc := vpnRoutesEngine(t, true, all, true)
	if w := vpnDo(engine, http.MethodPost, vpnBase+"/routers/vpn", vpnBody); w.Code != http.StatusCreated || svc.calls != 0 {
		t.Fatalf("POST /routers/vpn: %d calls %d", w.Code, svc.calls)
	}
	if w := vpnDo(engine, http.MethodPost, vpnBase+"/routers/"+vpnRouter+"/vpn", `{"version":"v6"}`); w.Code != http.StatusOK || svc.calls != 0 {
		t.Fatalf("POST /routers/:id/vpn: %d calls %d", w.Code, svc.calls)
	}
	if w := vpnDo(engine, http.MethodGet, vpnBase+"/routers/"+vpnRouter, ""); w.Code != http.StatusOK || svc.calls != 1 {
		t.Fatalf("GET /routers/:id: %d calls %d", w.Code, svc.calls)
	}
	if w := vpnDo(engine, http.MethodPost, vpnBase+"/routers/"+vpnRouter+"/check", "{}"); w.Code != http.StatusOK || svc.calls != 2 {
		t.Fatalf("POST /routers/:id/check: %d calls %d", w.Code, svc.calls)
	}
}

func TestVPNStatusFlagOff(t *testing.T) {
	all := allowOnly{"mikrotik_router.read": true, "mikrotik_router.create": true, "mikrotik_router.update": true}
	engine, _ := vpnRoutesEngine(t, true, all, false)
	if w := vpnDo(engine, http.MethodGet, vpnBase+"/vpn", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatalf("status: %d %s", w.Code, w.Body)
	}
	for _, path := range []string{vpnBase + "/routers/vpn", vpnBase + "/routers/" + vpnRouter + "/vpn", vpnBase + "/routers/" + vpnRouter + "/vpn/script"} {
		if w := vpnDo(engine, http.MethodPost, path, vpnBody); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "MIKROTIK_VPN_DISABLED") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
}

func TestHubRoutesAbsentWhenDisabled(t *testing.T) {
	for _, withHub := range []bool{false, true} {
		deps := Dependencies{Logger: slog.Default()}
		if withHub {
			deps.MikrotikVPNHubHandler = mikrotikhandler.NewVPNHubHandler(nil, "example-hub-token-0123456789-abcdefghij")
		}
		engine, err := newRouter(deps)
		if err != nil {
			t.Fatal(err)
		}
		w := vpnDo(engine, http.MethodGet, "/api/v1/internal/vpn/peers", "")
		want := http.StatusNotFound
		if withHub {
			want = http.StatusUnauthorized
		}
		if w.Code != want {
			t.Errorf("hub wired=%v: status %d, want %d", withHub, w.Code, want)
		}
	}
}

func TestBuildMikrotikVPNWiring(t *testing.T) {
	m, err := buildMikrotik(config.Config{}, nil, mikrotikBuild{Accounts: &fakeAccounts{}, Contacts: &fakeContacts{}, Products: fakeProducts{}})
	if err != nil {
		t.Fatal(err)
	}
	if m.VPN == nil || m.VPNHub != nil {
		t.Fatalf("flag off: VPN handler must exist and hub must not: %+v %+v", m.VPN, m.VPNHub)
	}
	cfg := config.Config{}
	cfg.Mikrotik.VPN = config.MikrotikVPNConfig{
		Enabled: true, Endpoint: "vpn.example.test", OpenVPNCAFile: "/nonexistent/ca.pem",
		WireGuardPubKey: "pubkey", HubToken: "example-hub-token-0123456789-abcdefghij",
	}
	if _, err := buildMikrotik(cfg, nil, mikrotikBuild{Accounts: &fakeAccounts{}, Contacts: &fakeContacts{}, Products: fakeProducts{}}); err == nil ||
		!strings.Contains(err.Error(), "MIKROTIK_VPN_OPENVPN_CA_FILE") {
		t.Fatalf("missing CA file must fail naming the variable, got %v", err)
	}
}
