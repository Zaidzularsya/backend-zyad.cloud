package handler

import (
	"context"
	"encoding/xml"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/landing/domain"
)

// SitemapPageLister returns published, public, active landing pages for one organization.
type SitemapPageLister interface {
	ListPublishedPublicPages(ctx context.Context, scope coretenant.Scope) ([]domain.LandingPage, error)
}

// PublicSEOHandler serves host-aware robots.txt and sitemap.xml for both the
// platform apex host (zyad.cloud) and every tenant subdomain / custom domain.
type PublicSEOHandler struct {
	pages SitemapPageLister
	now   func() time.Time
}

func NewPublicSEOHandler(pages SitemapPageLister) *PublicSEOHandler {
	return &PublicSEOHandler{pages: pages, now: time.Now}
}

func (h *PublicSEOHandler) RegisterRoutes(group *gin.RouterGroup) {
	group.GET("/robots.txt", h.RobotsTxt)
	group.GET("/sitemap.xml", h.SitemapXML)
}

func (h *PublicSEOHandler) RobotsTxt(c *gin.Context) {
	host := effectiveSEOHost(c)
	c.Header("Content-Type", "text/plain; charset=utf-8")
	c.Header("Cache-Control", "public, max-age=3600")
	c.Header("X-Content-Type-Options", "nosniff")

	// Non-production hosts (DEV zyad.online, localhost, raw IP) must not be indexed
	// to prevent duplicate content against zyad.cloud production.
	if isNonIndexableHost(host) {
		c.String(http.StatusOK, "User-agent: *\nDisallow: /\n")
		return
	}

	scheme := seoSchemeForHost(c, host)
	body := fmt.Sprintf(`User-agent: *
Allow: /
Disallow: /app/
Disallow: /platform/
Disallow: /auth/
Disallow: /api/
Disallow: /checkout/
Disallow: /isolir
Disallow: /preview/

Sitemap: %s://%s/sitemap.xml
`, scheme, host)
	c.String(http.StatusOK, body)
}

type xmlURLSet struct {
	XMLName xml.Name `xml:"urlset"`
	Xmlns   string   `xml:"xmlns,attr"`
	URLs    []xmlURL `xml:"url"`
}

type xmlURL struct {
	Loc        string `xml:"loc"`
	LastMod    string `xml:"lastmod,omitempty"`
	ChangeFreq string `xml:"changefreq,omitempty"`
	Priority   string `xml:"priority,omitempty"`
}

var platformStaticPaths = []struct {
	Path       string
	ChangeFreq string
	Priority   string
}{
	{Path: "/", ChangeFreq: "weekly", Priority: "1.0"},
	{Path: "/perusahaan", ChangeFreq: "weekly", Priority: "0.9"},
	{Path: "/legal/terms", ChangeFreq: "monthly", Priority: "0.4"},
	{Path: "/legal/privacy", ChangeFreq: "monthly", Priority: "0.4"},
	{Path: "/legal/refund", ChangeFreq: "monthly", Priority: "0.4"},
	{Path: "/legal/aup", ChangeFreq: "monthly", Priority: "0.4"},
}

func (h *PublicSEOHandler) SitemapXML(c *gin.Context) {
	tenantCtx, err := coretenant.RequireContext(c.Request.Context())
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	scope, err := coretenant.NewScope(tenantCtx)
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}

	host := effectiveSEOHost(c)
	scheme := seoSchemeForHost(c, host)
	baseURL := scheme + "://" + host
	today := h.now().UTC().Format("2006-01-02")

	var urls []xmlURL
	seen := map[string]bool{}
	add := func(loc, lastMod, changeFreq, priority string) {
		if loc == "" || seen[loc] {
			return
		}
		seen[loc] = true
		urls = append(urls, xmlURL{
			Loc:        loc,
			LastMod:    lastMod,
			ChangeFreq: changeFreq,
			Priority:   priority,
		})
	}

	isPlatform := tenantCtx.OrganizationType() == coretenant.OrganizationTypePlatform
	if isPlatform {
		for _, p := range platformStaticPaths {
			add(baseURL+p.Path, today, p.ChangeFreq, p.Priority)
		}
	}

	if h.pages != nil {
		pages, listErr := h.pages.ListPublishedPublicPages(c.Request.Context(), scope)
		if listErr == nil {
			for _, p := range pages {
				if !isPageIndexableInSitemap(p) {
					continue
				}
				if isPlatform && p.IsHomepage {
					continue
				}
				loc := baseURL + "/"
				defaultPrio := "1.0"
				if !p.IsHomepage {
					slug := strings.Trim(strings.TrimSpace(p.Slug), "/")
					if slug == "" {
						continue
					}
					loc = baseURL + "/" + slug
					defaultPrio = "0.8"
				}
				lastMod := today
				if !p.UpdatedAt.IsZero() {
					lastMod = p.UpdatedAt.UTC().Format("2006-01-02")
				}
				changeFreq, prio := extractSitemapHints(p.SEO, "weekly", defaultPrio)
				add(loc, lastMod, changeFreq, prio)
			}
		}
	}

	payload, err := xml.MarshalIndent(xmlURLSet{
		Xmlns: "http://www.sitemaps.org/schemas/sitemap/0.9",
		URLs:  urls,
	}, "", "  ")
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}

	c.Header("Content-Type", "application/xml; charset=utf-8")
	c.Header("Cache-Control", "public, max-age=900")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "application/xml; charset=utf-8", append([]byte(xml.Header), payload...))
}

func effectiveSEOHost(c *gin.Context) string {
	if tc, ok := coretenant.FromContext(c.Request.Context()); ok {
		if host := strings.TrimSpace(tc.RequestHost()); host != "" {
			return strings.ToLower(host)
		}
	}
	host := strings.TrimSpace(c.Request.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

func seoSchemeForHost(c *gin.Context, host string) string {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "127.0.0.1" {
		return "http"
	}
	if strings.EqualFold(strings.TrimSpace(c.GetHeader("X-Forwarded-Proto")), "http") && isNonIndexableHost(host) {
		return "http"
	}
	return "https"
}

func isNonIndexableHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") || h == "zyad.online" || strings.HasSuffix(h, ".zyad.online") {
		return true
	}
	if net.ParseIP(h) != nil {
		return true
	}
	return false
}

func isPageIndexableInSitemap(p domain.LandingPage) bool {
	if p.Status != domain.PageStatusPublished || p.Visibility != domain.PageVisibilityPublic || p.IsTemplate {
		return false
	}
	if p.SEO == nil {
		return true
	}
	if sm, ok := p.SEO["sitemap"].(map[string]any); ok {
		if include, ok := sm["include"].(bool); ok && !include {
			return false
		}
		if included, ok := sm["included"].(bool); ok && !included {
			return false
		}
	}
	switch robots := p.SEO["robots"].(type) {
	case map[string]any:
		if idx, ok := robots["index"].(bool); ok && !idx {
			return false
		}
	case string:
		if strings.Contains(strings.ToLower(robots), "noindex") {
			return false
		}
	}
	return true
}

func extractSitemapHints(seo map[string]any, fallbackFreq, fallbackPrio string) (string, string) {
	freq, prio := fallbackFreq, fallbackPrio
	if seo == nil {
		return freq, prio
	}
	sm, ok := seo["sitemap"].(map[string]any)
	if !ok {
		return freq, prio
	}
	if cf, ok := sm["changefreq"].(string); ok {
		switch strings.ToLower(strings.TrimSpace(cf)) {
		case "always", "hourly", "daily", "weekly", "monthly", "yearly", "never":
			freq = strings.ToLower(strings.TrimSpace(cf))
		}
	}
	if p, ok := sm["priority"].(float64); ok && p >= 0 && p <= 1 {
		prio = fmt.Sprintf("%.1f", p)
	}
	return freq, prio
}
