package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/landing/domain"
)

type fakeSitemapPages struct {
	pages []domain.LandingPage
}

func (f fakeSitemapPages) ListPublishedPublicPages(_ context.Context, _ coretenant.Scope) ([]domain.LandingPage, error) {
	return f.pages, nil
}

func setupSEORouter(t *testing.T, tc coretenant.Context, pages []domain.LandingPage) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(coretenant.WithContext(c.Request.Context(), tc))
		c.Next()
	})
	h := NewPublicSEOHandler(fakeSitemapPages{pages: pages})
	h.now = func() time.Time { return time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC) }
	h.RegisterRoutes(r.Group(""))
	return r
}

func mustVerifiedTenant(t *testing.T, orgType coretenant.OrganizationType, host string) coretenant.Context {
	t.Helper()
	tc, err := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
		OrganizationID:     "11111111-1111-1111-1111-111111111111",
		OrganizationSlug:   "isp-demo",
		OrganizationType:   orgType,
		OrganizationStatus: coretenant.OrganizationStatusActive,
		RequestHost:        host,
		ResolutionSource:   coretenant.ResolutionSourcePlatformHost,
		DataPlacement:      coretenant.DataPlacementShared,
	})
	if err != nil {
		t.Fatalf("NewVerifiedContext: %v", err)
	}
	return tc
}

func TestPublicSEOHandlerRobotsTxtProductionVsDev(t *testing.T) {
	prodTC := mustVerifiedTenant(t, coretenant.OrganizationTypePlatform, "zyad.cloud")
	r := setupSEORouter(t, prodTC, nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/robots.txt", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Allow: /", "Disallow: /app/", "Disallow: /platform/", "Disallow: /isolir", "Sitemap: https://zyad.cloud/sitemap.xml"} {
		if !strings.Contains(body, want) {
			t.Errorf("prod robots.txt missing %q:\n%s", want, body)
		}
	}

	// DEV zyad.online must disallow all crawlers to prevent duplicate content.
	devTC := mustVerifiedTenant(t, coretenant.OrganizationTypePlatform, "zyad.online")
	rDev := setupSEORouter(t, devTC, nil)
	recDev := httptest.NewRecorder()
	rDev.ServeHTTP(recDev, httptest.NewRequest(http.MethodGet, "/robots.txt", nil))
	if strings.TrimSpace(recDev.Body.String()) != "User-agent: *\nDisallow: /" {
		t.Fatalf("dev robots.txt must disallow all, got:\n%s", recDev.Body.String())
	}
}

func TestPublicSEOHandlerSitemapPlatformAndTenant(t *testing.T) {
	updated := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	// 1. Platform apex includes flagship + 4 legal pages.
	platTC := mustVerifiedTenant(t, coretenant.OrganizationTypePlatform, "zyad.cloud")
	rPlat := setupSEORouter(t, platTC, nil)
	rec := httptest.NewRecorder()
	rPlat.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "application/xml") {
		t.Fatalf("status=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	xmlBody := rec.Body.String()
	for _, loc := range []string{
		"<loc>https://zyad.cloud/</loc>",
		"<loc>https://zyad.cloud/perusahaan</loc>",
		"<loc>https://zyad.cloud/legal/terms</loc>",
		"<loc>https://zyad.cloud/legal/privacy</loc>",
		"<loc>https://zyad.cloud/legal/refund</loc>",
		"<loc>https://zyad.cloud/legal/aup</loc>",
	} {
		if !strings.Contains(xmlBody, loc) {
			t.Errorf("platform sitemap missing %s", loc)
		}
	}

	// 2. Tenant sitemap lists published public pages, excluding noindex & sitemap.include=false.
	tenantTC := mustVerifiedTenant(t, coretenant.OrganizationTypeCustomer, "nusafiber.zyad.cloud")
	pages := []domain.LandingPage{
		{Slug: "home", IsHomepage: true, Status: domain.PageStatusPublished, Visibility: domain.PageVisibilityPublic, UpdatedAt: updated},
		{Slug: "paket-fiber", Status: domain.PageStatusPublished, Visibility: domain.PageVisibilityPublic, UpdatedAt: updated, SEO: map[string]any{"sitemap": map[string]any{"priority": 0.9, "changefreq": "daily"}}},
		{Slug: "rahasia", Status: domain.PageStatusPublished, Visibility: domain.PageVisibilityPublic, SEO: map[string]any{"robots": map[string]any{"index": false}}},
		{Slug: "hidden-map", Status: domain.PageStatusPublished, Visibility: domain.PageVisibilityPublic, SEO: map[string]any{"sitemap": map[string]any{"include": false}}},
	}
	rTenant := setupSEORouter(t, tenantTC, pages)
	recT := httptest.NewRecorder()
	rTenant.ServeHTTP(recT, httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil))
	tBody := recT.Body.String()
	if !strings.Contains(tBody, "<loc>https://nusafiber.zyad.cloud/</loc>") ||
		!strings.Contains(tBody, "<loc>https://nusafiber.zyad.cloud/paket-fiber</loc>") ||
		!strings.Contains(tBody, "<priority>0.9</priority>") ||
		!strings.Contains(tBody, "<changefreq>daily</changefreq>") {
		t.Fatalf("tenant sitemap missing expected URLs:\n%s", tBody)
	}
	if strings.Contains(tBody, "rahasia") || strings.Contains(tBody, "hidden-map") {
		t.Fatalf("tenant sitemap leaked excluded pages:\n%s", tBody)
	}
}
