package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"zyad.cloud/internal/config"
	"zyad.cloud/internal/modules/region"
	regiondomain "zyad.cloud/internal/modules/region/domain"
	regionhandler "zyad.cloud/internal/modules/region/handler"
	regionservice "zyad.cloud/internal/modules/region/service"
)

type fakePublicRegions struct{}

func (fakePublicRegions) Children(context.Context, string) ([]regiondomain.Region, error) {
	return []regiondomain.Region{{Code: "32", Level: regiondomain.LevelProvince, Name: "Jawa Barat", Active: true}}, nil
}

func (fakePublicRegions) Search(context.Context, string, regiondomain.Level, int) ([]regionservice.RegionWithAncestors, error) {
	return nil, nil
}

func (fakePublicRegions) Resolve(context.Context, regionservice.ResolveInput) (regionservice.ResolveResult, error) {
	return regionservice.ResolveResult{Status: regionservice.ResolveStatusNotFound}, nil
}

func TestRegionRoutesAreMountedWithoutAuth(t *testing.T) {
	counter := &fakeMikrotikCounter{counts: map[string]int64{}}
	router, err := newRouter(Dependencies{
		Config:               config.Config{App: config.AppConfig{Env: "test"}},
		Authenticator:        fakeSocialAuthenticator{},
		OrganizationResolver: noOrganizationResolver{},
		RegionHandlers:       region.Handlers{Public: regionhandler.NewPublicHandler(fakePublicRegions{}, counter)},
	})
	if err != nil {
		t.Fatalf("newRouter: %v", err)
	}
	for _, r := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/public/regions", ""},
		{http.MethodGet, "/api/v1/public/regions/search?q=cikarang", ""},
		{http.MethodPost, "/api/v1/public/regions/resolve", `{"district":"Setu"}`},
	} {
		req := httptest.NewRequest(r.method, r.path, strings.NewReader(r.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", r.method, r.path, w.Code, w.Body)
		}
	}
	for k := range counter.counts {
		if !strings.HasPrefix(k, "rl:region:ip:") {
			t.Fatalf("rate limit key %q", k)
		}
	}
}
