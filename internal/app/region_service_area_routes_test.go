package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"zyad.cloud/internal/config"
	coreerrors "zyad.cloud/internal/core/errors"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/region"
	regiondomain "zyad.cloud/internal/modules/region/domain"
	regionhandler "zyad.cloud/internal/modules/region/handler"
	regionservice "zyad.cloud/internal/modules/region/service"
)

const (
	areaCustomerOrg = "0b6c3f0e-7a4e-4f3a-9a51-1f2d3c4b5a69"
	areaPlatformOrg = "9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d"
)

type fakeServiceAreas struct {
	replaced []string // org/actor/codes
	err      error
}

func (f *fakeServiceAreas) List(_ context.Context, tc coretenant.Context) (regionservice.ServiceAreaView, error) {
	limit := int64(10)
	return regionservice.ServiceAreaView{
		Items: []regionservice.RegionWithAncestors{{Region: regiondomain.Region{Code: "32.16.09", Level: regiondomain.LevelDistrict, Name: "Cikarang Utara"},
			RegencyName: "Kabupaten Bekasi", ProvinceName: "Jawa Barat"}},
		Used: 1, Limit: &limit,
	}, nil
}

func (f *fakeServiceAreas) Replace(_ context.Context, tc coretenant.Context, actor string, codes []string) (regionservice.ServiceAreaView, error) {
	if f.err != nil {
		return regionservice.ServiceAreaView{}, f.err
	}
	f.replaced = append(f.replaced, tc.OrganizationID()+"/"+actor+"/"+strings.Join(codes, ","))
	return regionservice.ServiceAreaView{Items: []regionservice.RegionWithAncestors{}}, nil
}

type fakeAreaTenants struct{}

func (fakeAreaTenants) TenantContext(_ context.Context, id string) (coretenant.Context, bool, error) {
	if id != areaCustomerOrg {
		return coretenant.Context{}, false, nil
	}
	tc, err := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
		OrganizationID: id, OrganizationSlug: "isp",
		OrganizationType: coretenant.OrganizationTypeCustomer, OrganizationStatus: coretenant.OrganizationStatusActive,
		ResolutionSource: coretenant.ResolutionSourceInternal, DataPlacement: coretenant.DataPlacementShared,
	})
	return tc, err == nil, err
}

// areaOrgResolver: tokens starting with "p" act inside the platform organization.
type areaOrgResolver struct{}

func (areaOrgResolver) ResolveAuthenticatedOrganization(_ context.Context, userID, _, _, _ string) (coretenant.Context, bool, error) {
	orgID, typ := areaCustomerOrg, coretenant.OrganizationTypeCustomer
	if strings.HasPrefix(userID, "user-p") {
		orgID, typ = areaPlatformOrg, coretenant.OrganizationTypePlatform
	}
	tc, err := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
		OrganizationID: orgID, OrganizationSlug: "org", OrganizationType: typ,
		OrganizationStatus: coretenant.OrganizationStatusActive,
		MembershipID:       "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", MembershipStatus: "active", MembershipVersion: 1,
		ResolutionSource: coretenant.ResolutionSourceSession, DataPlacement: coretenant.DataPlacementShared,
	})
	return tc, true, err
}

// areaPermissions grants by user id: "user-owner" has service_area.manage in its
// organization, "user-padmin" has platform.organization.manage globally.
type areaPermissions struct{}

func (areaPermissions) Can(_ context.Context, userID string, perms []string) error {
	if userID == "user-padmin" && perms[0] == "platform.organization.manage" {
		return nil
	}
	return coreerrors.New("FORBIDDEN", "insufficient permissions", http.StatusForbidden)
}

func (areaPermissions) CanOrganization(_ context.Context, userID, _ string, perms []string) error {
	if userID == "user-owner" && perms[0] == "service_area.manage" {
		return nil
	}
	return coreerrors.New("FORBIDDEN", "insufficient permissions", http.StatusForbidden)
}

func TestServiceAreaRoutes(t *testing.T) {
	areas := &fakeServiceAreas{}
	counter := &fakeMikrotikCounter{counts: map[string]int64{}}
	router, err := newRouter(Dependencies{
		Config:               config.Config{App: config.AppConfig{Env: "test"}},
		Authenticator:        fakeSocialAuthenticator{},
		OrganizationResolver: areaOrgResolver{},
		PermissionChecker:    areaPermissions{},
		RegionHandlers: region.Handlers{
			Tenant:   regionhandler.NewTenantHandler(areas, counter),
			Platform: regionhandler.NewPlatformHandler(areas, fakeAreaTenants{}),
		},
	})
	if err != nil {
		t.Fatalf("newRouter: %v", err)
	}
	do := func(method, path, body, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	const tenantPath = "/api/v1/app/service-areas"
	const body = `{"region_codes":["32.16.09"]}`

	if w := do(http.MethodGet, tenantPath, "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous GET: %d", w.Code)
	}
	// Any member reads.
	w := do(http.MethodGet, tenantPath, "", "member")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"limit":10`) || !strings.Contains(w.Body.String(), `"over_limit":false`) ||
		!strings.Contains(w.Body.String(), `"regency_name":"Kabupaten Bekasi"`) || !strings.Contains(w.Body.String(), `"used":1`) {
		t.Fatalf("member GET: %d %s", w.Code, w.Body)
	}
	// Writing needs service_area.manage; the forbidden attempt does not consume the rate limit.
	if w := do(http.MethodPut, tenantPath, body, "member"); w.Code != http.StatusForbidden {
		t.Fatalf("member PUT: %d %s", w.Code, w.Body)
	}
	if len(areas.replaced) != 0 || len(counter.counts) != 0 {
		t.Fatalf("forbidden PUT reached service/limiter: %v %v", areas.replaced, counter.counts)
	}
	if w := do(http.MethodPut, tenantPath, `{}`, "owner"); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PUT without region_codes: %d %s", w.Code, w.Body)
	}
	for i := 2; i <= 30; i++ {
		if w := do(http.MethodPut, tenantPath, body, "owner"); w.Code != http.StatusOK {
			t.Fatalf("PUT %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := do(http.MethodPut, tenantPath, body, "owner"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("PUT 31: %d, want 429", w.Code)
	}
	if want := areaCustomerOrg + "/user-owner/32.16.09"; areas.replaced[0] != want {
		t.Fatalf("replaced = %v, want %s", areas.replaced[0], want)
	}
	for k := range counter.counts {
		if !strings.HasPrefix(k, "rl:region:areas:org:"+areaCustomerOrg+":") {
			t.Fatalf("rate limit key %q", k)
		}
	}

	// Platform routes.
	platformPath := "/api/v1/platform/organizations/" + areaCustomerOrg + "/service-areas"
	if w := do(http.MethodGet, platformPath, "", "owner"); w.Code != http.StatusForbidden {
		t.Fatalf("tenant user on platform route: %d", w.Code)
	}
	if w := do(http.MethodPut, platformPath, body, "pviewer"); w.Code != http.StatusForbidden {
		t.Fatalf("platform user without manage: %d", w.Code)
	}
	if w := do(http.MethodPut, "/api/v1/platform/organizations/not-a-uuid/service-areas", body, "padmin"); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("non-UUID id: %d %s", w.Code, w.Body)
	}
	if w := do(http.MethodGet, "/api/v1/platform/organizations/11111111-1111-1111-1111-111111111111/service-areas", "", "padmin"); w.Code != http.StatusNotFound {
		t.Fatalf("unknown org: %d %s", w.Code, w.Body)
	}
	if w := do(http.MethodGet, platformPath, "", "padmin"); w.Code != http.StatusOK {
		t.Fatalf("platform GET: %d %s", w.Code, w.Body)
	}
	before := len(areas.replaced)
	if w := do(http.MethodPut, platformPath, body, "padmin"); w.Code != http.StatusOK || areas.replaced[before] != areaCustomerOrg+"/user-padmin/32.16.09" {
		t.Fatalf("platform PUT: %d %s %v", w.Code, w.Body, areas.replaced)
	}
}

func TestServiceAreaRouteErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&regiondomain.InvalidRegionCodeError{Code: "32"}, `"code":"REGION_INVALID"`},
		{&regiondomain.ServiceAreaLimitExceededError{Limit: 10}, `"code":"SERVICE_AREA_LIMIT_EXCEEDED"`},
	} {
		areas := &fakeServiceAreas{err: tc.err}
		router, err := newRouter(Dependencies{
			Config:               config.Config{App: config.AppConfig{Env: "test"}},
			Authenticator:        fakeSocialAuthenticator{},
			OrganizationResolver: areaOrgResolver{},
			PermissionChecker:    areaPermissions{},
			RegionHandlers: region.Handlers{
				Tenant: regionhandler.NewTenantHandler(areas, &fakeMikrotikCounter{counts: map[string]int64{}}),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPut, "/api/v1/app/service-areas", strings.NewReader(`{"region_codes":["32"]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer owner")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatalf("%T: %d %s", tc.err, w.Code, w.Body)
		}
	}
}
