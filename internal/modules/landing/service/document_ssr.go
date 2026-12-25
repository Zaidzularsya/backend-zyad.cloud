package service

import (
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/landing/domain"
)

// document_ssr.go renders a published GrapesJS page as a full, script-free HTML
// document for crawlers / no-JS clients (GET /public/landing/render). The
// HTML/CSS in ResolvedPage is already sanitised by the resolver; here we only
// wrap it in <head> metadata and substitute the tenant-chrome sentinels
// (data-zyad-slot) server-side — the same job GrapesPageFrame.vue does client
// side, so both render identically.

const ssrBaseCSS = `*,*::before,*::after{box-sizing:border-box}
html,body{margin:0;padding:0}
img,video,iframe{max-width:100%}`

const ssrChromeCSS = `.zyad-tenant-header{padding:14px 24px;font-family:var(--zy-font-body,'Inter','Segoe UI',system-ui,sans-serif)}
.zyad-tenant-header--solid{background:#fff;border-bottom:1px solid #e5e7eb}
.zyad-tenant-header--glass{background:rgba(255,255,255,.72);backdrop-filter:blur(8px);border-bottom:1px solid #e5e7eb}
.zyad-tenant-header--transparent{background:transparent}
.zyad-tenant-header--sticky{position:sticky;top:0;z-index:50}
.zyad-tenant-header--fixed{position:fixed;top:0;left:0;right:0;z-index:50}
.zyad-tenant-header__inner{display:flex;align-items:center;gap:24px;width:100%}
.zyad-tenant-header--container .zyad-tenant-header__inner{max-width:1120px;margin:0 auto}
.zyad-tenant-header--group-left .zyad-tenant-header__inner{justify-content:flex-start}
.zyad-tenant-header--group-center .zyad-tenant-header__inner{justify-content:center}
.zyad-tenant-header--group-right .zyad-tenant-header__inner{justify-content:flex-end}
.zyad-tenant-header--split .zyad-tenant-header__nav{margin-left:auto}
.zyad-tenant-header--spread .zyad-tenant-header__nav{flex:1;justify-content:center}
.zyad-tenant-header__brand{display:flex;flex:0 0 auto;align-items:center;gap:8px;font-weight:700;color:var(--zyad-header-brand-color,#0f172a);text-decoration:none;font-size:16px}
.zyad-tenant-header__brand img{height:28px;width:auto;display:block}
.zyad-tenant-header__nav{display:flex;align-items:center;gap:22px;flex-wrap:wrap}
.zyad-tenant-header__nav a{color:var(--zyad-header-nav-color,#475569);text-decoration:none;font-size:14px;font-weight:500}
.zyad-tenant-header__action{display:inline-block;flex:0 0 auto;padding:9px 18px;border-radius:var(--zy-radius,8px);background:var(--zy-primary,#0058be);color:#fff;font-weight:600;font-size:14px;text-decoration:none;white-space:nowrap}
.zyad-tenant-footer{padding:48px 24px;background:var(--zy-footer-bg,#0b1f3a);color:var(--zy-footer-ink,#cbd5e1);font-family:var(--zy-font-body,'Inter','Segoe UI',system-ui,sans-serif);font-size:14px}
.zyad-tenant-footer__top{max-width:1120px;margin:0 auto;display:flex;flex-wrap:wrap;gap:32px;justify-content:space-between}
.zyad-tenant-footer__brand-wrap{max-width:300px;display:flex;flex-direction:column;gap:10px}
.zyad-tenant-footer__brand{display:flex;align-items:center;gap:10px;color:#fff;font-weight:800;font-size:16px}
.zyad-tenant-footer__brand img{height:28px;width:auto}
.zyad-tenant-footer__desc{margin:0;color:var(--zy-footer-ink,#cbd5e1);font-size:13px;line-height:1.6;opacity:.85}
.zyad-tenant-footer__title{color:#fff;font-weight:600;margin:0 0 10px}
.zyad-tenant-footer__col nav{display:flex;flex-direction:column;gap:6px}
.zyad-tenant-footer__col a{color:var(--zy-footer-ink,#cbd5e1);text-decoration:none}
.zyad-tenant-footer__copyright{max-width:1120px;margin:28px auto 0;border-top:1px solid rgba(255,255,255,.14);padding-top:16px;font-size:13px}
.zyad-pricing-plans{padding:64px 24px;font-family:var(--zy-font-body,'Inter','Segoe UI',system-ui,sans-serif)}
.zyad-pricing-plans__grid{max-width:1120px;margin:0 auto;display:grid;grid-template-columns:repeat(auto-fit,minmax(260px,1fr));gap:24px}
.zyad-pricing-plans__card{padding:32px 28px;border:1px solid #e2e8f0;border-radius:var(--zy-radius,16px);background:var(--zy-surface,#fff)}
.zyad-pricing-plans__card--featured{border-color:var(--zy-primary,#0058be);box-shadow:0 12px 32px rgba(0,88,190,.14)}
.zyad-pricing-plans__badge{display:inline-block;margin:0 0 12px;padding:4px 10px;border-radius:999px;background:var(--zy-primary,#0058be);color:#fff;font-size:12px;font-weight:600}
.zyad-pricing-plans__name{margin:0 0 8px;font-size:18px;font-weight:700;color:var(--zy-ink,#0b1f3a)}
.zyad-pricing-plans__price{margin:0 0 4px;font-size:32px;font-weight:800;color:var(--zy-ink,#0b1f3a)}
.zyad-pricing-plans__interval{font-size:14px;font-weight:500;color:var(--zy-muted,#64748b)}
.zyad-pricing-plans__desc{margin:8px 0 20px;font-size:14px;color:var(--zy-muted,#475569)}
.zyad-pricing-plans__features{list-style:none;margin:0 0 24px;padding:0;display:flex;flex-direction:column;gap:10px;font-size:14px;color:#334155}
.zyad-pricing-plans__cta{display:block;text-align:center;padding:11px 20px;border-radius:var(--zy-radius,10px);border:1px solid var(--zy-primary,#0058be);background:transparent;color:var(--zy-primary,#0058be);font-weight:600;text-decoration:none}
.zyad-pricing-plans__card--featured .zyad-pricing-plans__cta{background:var(--zy-primary,#0058be);color:#fff}`

var (
	navSentinelRe            = regexp.MustCompile(`(?is)<div\b[^>]*\bdata-zyad-slot="tenant-nav"[^>]*>.*?</div>`)
	footerSentinelRe         = regexp.MustCompile(`(?is)<div\b[^>]*\bdata-zyad-slot="tenant-footer"[^>]*>.*?</div>`)
	pricingSentinelRe        = regexp.MustCompile(`(?is)<div\b[^>]*\bdata-zyad-slot="pricing-plans"[^>]*>.*?</div>`)
	catalogPricingSentinelRe = regexp.MustCompile(`(?is)<div\b[^>]*\bdata-zyad-slot="catalog-pricing"[^>]*>.*?</div>`)
	sentinelOpenTagRe        = regexp.MustCompile(`(?is)^<div\b[^>]*>`)
	safeSSRHrefRe            = regexp.MustCompile(`^(#|/(?:[^/]|$)|https?://|mailto:|tel:)`)
	dataZyadHeaderRe         = regexp.MustCompile(`(?is)\bdata-zyad-header\s*=\s*("([^"]*)"|'([^']*)')`)
	dataZyadConfigRe         = regexp.MustCompile(`(?is)\bdata-zyad-config\s*=\s*("([^"]*)"|'([^']*)')`)
)

// sentinelOpenTag returns the sentinel's original opening tag (e.g.
// `<div data-zyad-slot="tenant-nav" class="my-style" id="ihq2">`) with the
// now-consumed data-zyad-header attribute stripped, so any class/id/inline
// style the author added via the GrapesJS Style Manager survives the fill —
// only the actual chrome content is replaced, not the tag carrying it.
func sentinelOpenTag(sentinel string) string {
	tag := sentinelOpenTagRe.FindString(sentinel)
	return dataZyadHeaderRe.ReplaceAllString(tag, "")
}

// ssrHeaderPresentation mirrors the FE TenantHeaderPresentation (per-page).
type ssrHeaderPresentation struct {
	Position    string `json:"position"`
	Variant     string `json:"variant"`
	Layout      string `json:"layout"`
	GroupAlign  string `json:"groupAlign"`
	Container   bool   `json:"container"`
	ShowAction  bool   `json:"showAction"`
	ActionLabel string `json:"actionLabel"`
	ActionURL   string `json:"actionUrl"`
	BrandColor  string `json:"brandColor"`
	NavColor    string `json:"navColor"`
}

func defaultSSRHeaderPresentation() ssrHeaderPresentation {
	return ssrHeaderPresentation{
		Position: "sticky", Variant: "solid", Layout: "grouped", GroupAlign: "left", Container: true,
		ShowAction: true, ActionLabel: "Masuk", ActionURL: "/login",
		BrandColor: "#0f172a", NavColor: "#475569",
	}
}

var (
	validSSRPositions   = map[string]bool{"static": true, "sticky": true, "fixed": true}
	validSSRVariants    = map[string]bool{"solid": true, "transparent": true, "glass": true}
	validSSRLayouts     = map[string]bool{"grouped": true, "split": true, "spread": true}
	validSSRGroupAligns = map[string]bool{"left": true, "center": true, "right": true}
	// Accepts hex/rgb(a)()/hsl(a)()/bare CSS color keywords — rejects anything
	// else so a stored value can never break out of the CSS custom property
	// it's substituted into. Mirrors grapes.header-component.ts's
	// `safeHeaderColor` and GrapesPageFrame.vue's `safeColor`. Keep in sync.
	safeSSRColorRe = regexp.MustCompile(`^(#[0-9a-fA-F]{3,8}|[a-zA-Z]{3,24}|(?:rgb|rgba|hsl|hsla)\([\d.,%\s/]+\))$`)
)

func safeSSRColor(raw, fallback string) string {
	v := strings.TrimSpace(raw)
	if v == "" || !safeSSRColorRe.MatchString(v) {
		return fallback
	}
	return v
}

// parseSSRHeaderPresentation pulls the data-zyad-header JSON out of a matched
// sentinel opening tag (bluemonday entity-encodes the value). Mirrors
// grapes.header-component.ts parseHeaderPresentation() — keep both in sync,
// including the legacy sticky/align migration: presentations saved before
// this field set only had `sticky: boolean` + `align`, and that old behavior
// (whole bar shifts as one group) is exactly today's 'grouped' layout, so
// legacy `align` maps onto `groupAlign` under layout:'grouped'.
func parseSSRHeaderPresentation(sentinel string) ssrHeaderPresentation {
	d := defaultSSRHeaderPresentation()
	m := dataZyadHeaderRe.FindStringSubmatch(sentinel)
	if m == nil {
		return d
	}
	raw := m[2]
	if raw == "" {
		raw = m[3]
	}
	raw = html.UnescapeString(raw)
	if raw == "" {
		return d
	}

	var p map[string]any
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return d
	}

	legacyAlign, hasLegacyAlign := p["align"].(string)
	legacySticky, hasLegacySticky := p["sticky"].(bool)

	position := d.Position
	if v, ok := p["position"].(string); ok && validSSRPositions[v] {
		position = v
	} else if hasLegacySticky {
		if legacySticky {
			position = "sticky"
		} else {
			position = "static"
		}
	}

	layout := d.Layout
	if v, ok := p["layout"].(string); ok && validSSRLayouts[v] {
		layout = v
	}

	groupAlign := d.GroupAlign
	if v, ok := p["groupAlign"].(string); ok && validSSRGroupAligns[v] {
		groupAlign = v
	} else if hasLegacyAlign && validSSRGroupAligns[legacyAlign] {
		groupAlign = legacyAlign
	}

	variant := d.Variant
	if v, ok := p["variant"].(string); ok && validSSRVariants[v] {
		variant = v
	}

	container := d.Container
	if v, ok := p["container"].(bool); ok {
		container = v
	}

	showAction := d.ShowAction
	if v, ok := p["showAction"].(bool); ok {
		showAction = v
	}

	actionLabel := d.ActionLabel
	if v, ok := p["actionLabel"].(string); ok {
		actionLabel = v
	}

	actionURL := d.ActionURL
	if v, ok := p["actionUrl"].(string); ok {
		actionURL = v
	}

	brandColor := d.BrandColor
	if v, ok := p["brandColor"].(string); ok {
		brandColor = safeSSRColor(v, d.BrandColor)
	}

	navColor := d.NavColor
	if v, ok := p["navColor"].(string); ok {
		navColor = safeSSRColor(v, d.NavColor)
	}

	return ssrHeaderPresentation{
		Position: position, Variant: variant, Layout: layout, GroupAlign: groupAlign,
		Container: container, ShowAction: showAction, ActionLabel: actionLabel, ActionURL: actionURL,
		BrandColor: brandColor, NavColor: navColor,
	}
}

type ssrChromeLink struct {
	Label  string
	Href   string
	Target string
}

type ssrChromeColumn struct {
	Title string
	Links []ssrChromeLink
}

// RenderGrapesDocument builds the full HTML document for a resolved GrapesJS
// page. Returns "" when the page is not a GrapesJS page (no HTML to render).
func RenderGrapesDocument(resolved ResolvedPage) string {
	if strings.TrimSpace(resolved.HTML) == "" {
		return ""
	}

	page := resolved.Page
	title := seoString(page.SEO, "meta_title")
	if title == "" {
		title = page.Title
	}
	description := seoString(page.SEO, "meta_description")
	canonicalURL := seoString(page.SEO, "canonical_url")
	ogTitle := title
	ogDescription := description
	ogImage := seoString(page.SEO, "og_image_url")
	if og, ok := page.SEO["open_graph"].(map[string]any); ok {
		if v, ok := og["title"].(string); ok && strings.TrimSpace(v) != "" {
			ogTitle = strings.TrimSpace(v)
		}
		if v, ok := og["description"].(string); ok && strings.TrimSpace(v) != "" {
			ogDescription = strings.TrimSpace(v)
		}
		if v, ok := og["image_url"].(string); ok && strings.TrimSpace(v) != "" {
			ogImage = strings.TrimSpace(v)
		}
	}

	if ogImage == "" {
		ogImage = strings.TrimSpace(resolved.Branding.SocialImageURL)
	}

	robots := resolveSSRRobots(page)

	body := fillGrapesSentinels(resolved.HTML, resolved.Menus, resolved.PricingPlans, resolved.Branding, page, resolved.OrganizationType)
	css := strings.ReplaceAll(resolved.CSS, "</style", `<\/style`)

	var b strings.Builder
	b.WriteString("<!doctype html>\n<html lang=\"id\">\n<head>\n")
	b.WriteString(`<meta charset="utf-8">` + "\n")
	b.WriteString(`<meta name="viewport" content="width=device-width, initial-scale=1">` + "\n")
	b.WriteString("<title>" + html.EscapeString(title) + "</title>\n")
	if description != "" {
		b.WriteString(`<meta name="description" content="` + html.EscapeString(description) + `">` + "\n")
	}
	b.WriteString(`<meta name="robots" content="` + robots + `">` + "\n")
	if canonicalURL != "" && (strings.HasPrefix(canonicalURL, "https://") || strings.HasPrefix(canonicalURL, "http://")) {
		b.WriteString(`<link rel="canonical" href="` + html.EscapeString(canonicalURL) + `">` + "\n")
	}
	b.WriteString(`<meta property="og:type" content="website">` + "\n")
	b.WriteString(`<meta property="og:locale" content="id_ID">` + "\n")
	if siteName := strings.TrimSpace(resolved.Branding.CompanyName); siteName != "" {
		b.WriteString(`<meta property="og:site_name" content="` + html.EscapeString(siteName) + `">` + "\n")
	}
	if canonicalURL != "" && (strings.HasPrefix(canonicalURL, "https://") || strings.HasPrefix(canonicalURL, "http://")) {
		b.WriteString(`<meta property="og:url" content="` + html.EscapeString(canonicalURL) + `">` + "\n")
	}
	if ogTitle != "" {
		b.WriteString(`<meta property="og:title" content="` + html.EscapeString(ogTitle) + `">` + "\n")
	}
	if ogDescription != "" {
		b.WriteString(`<meta property="og:description" content="` + html.EscapeString(ogDescription) + `">` + "\n")
	}
	if ogImage != "" && strings.HasPrefix(ogImage, "http") {
		b.WriteString(`<meta property="og:image" content="` + html.EscapeString(ogImage) + `">` + "\n")
		b.WriteString(`<meta name="twitter:card" content="summary_large_image">` + "\n")
		b.WriteString(`<meta name="twitter:image" content="` + html.EscapeString(ogImage) + `">` + "\n")
	} else {
		b.WriteString(`<meta name="twitter:card" content="summary">` + "\n")
	}
	if ogTitle != "" {
		b.WriteString(`<meta name="twitter:title" content="` + html.EscapeString(ogTitle) + `">` + "\n")
	}
	if ogDescription != "" {
		b.WriteString(`<meta name="twitter:description" content="` + html.EscapeString(ogDescription) + `">` + "\n")
	}
	themeCSS := buildSSRThemeCSS(resolved.Branding)
	b.WriteString("<style>\n" + ssrBaseCSS + "\n" + themeCSS + "\n" + ssrChromeCSS + "\n" + css + "\n</style>\n")
	b.WriteString("</head>\n<body>\n")
	b.WriteString(body)
	b.WriteString("\n</body>\n</html>\n")
	return b.String()
}

func resolveSSRRobots(page domain.LandingPage) string {
	if page.Visibility != domain.PageVisibilityPublic {
		return "noindex, nofollow"
	}
	if page.SEO == nil {
		return "index, follow"
	}
	if rMap, ok := page.SEO["robots"].(map[string]any); ok {
		indexPart, followPart := "index", "follow"
		if idx, ok := rMap["index"].(bool); ok && !idx {
			indexPart = "noindex"
		}
		if flw, ok := rMap["follow"].(bool); ok && !flw {
			followPart = "nofollow"
		}
		return indexPart + ", " + followPart
	}
	if rStr, ok := page.SEO["robots"].(string); ok && strings.TrimSpace(rStr) != "" {
		return strings.TrimSpace(rStr)
	}
	return "index, follow"
}

func seoString(seo map[string]any, key string) string {
	if seo == nil {
		return ""
	}
	if v, ok := seo[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func fillGrapesSentinels(
	markup string,
	menus []ResolvedMenu,
	plans []ResolvedPricingPlan,
	branding domain.LandingBranding,
	page domain.LandingPage,
	organizationType string,
) string {
	// A tenant-chrome sentinel should appear at most once per page (dropping
	// "Header tenant" / "Footer tenant" twice is a builder mistake, guarded
	// against in GrapesEditor.vue). Defensively, only the first match is
	// filled — any extra sentinel is dropped so an already-duplicated
	// document self-heals instead of rendering the header/footer twice.
	nav := headerChromeLinks(menus)
	navFilled := false
	markup = navSentinelRe.ReplaceAllStringFunc(markup, func(sentinel string) string {
		if navFilled {
			return ""
		}
		navFilled = true
		pres := parseSSRHeaderPresentation(sentinel)
		return sentinelOpenTag(sentinel) + buildHeaderMarkup(nav, branding, pres) + `</div>`
	})

	columns := footerChromeColumns(menus)
	footerMarkup := buildFooterMarkup(branding, columns, footerCopyright(branding, page))
	footerFilled := false
	markup = footerSentinelRe.ReplaceAllStringFunc(markup, func(sentinel string) string {
		if footerFilled {
			return ""
		}
		footerFilled = true
		return sentinelOpenTag(sentinel) + footerMarkup + `</div>`
	})

	pricingMarkup := buildPricingMarkup(plans)
	pricingFilled := false
	markup = pricingSentinelRe.ReplaceAllStringFunc(markup, func(sentinel string) string {
		if pricingFilled {
			return ""
		}
		pricingFilled = true
		return sentinelOpenTag(sentinel) + pricingMarkup + `</div>`
	})

	catalogFilled := false
	markup = catalogPricingSentinelRe.ReplaceAllStringFunc(markup, func(sentinel string) string {
		if catalogFilled {
			return ""
		}
		catalogFilled = true
		// Hanya sembunyikan bila tipe organisasi belum diketahui (fallback defensif).
		if strings.TrimSpace(organizationType) == "" {
			return sentinelOpenTag(sentinel) + `</div>`
		}
		return sentinelOpenTag(sentinel) + buildCatalogPricingMarkup(parseSSRCatalogPricingTitle(sentinel), organizationType) + `</div>`
	})

	return markup
}

const (
	defaultCatalogPricingTitle = "Pilih paket sesuai tahap bisnis Anda"
	maxCatalogPricingTitleLen  = 120
)

// parseSSRCatalogPricingTitle reads only the title from the sentinel's
// data-zyad-config JSON (bluemonday entity-encodes the value). Prices are
// never stored in the page, so the crawler placeholder needs nothing else.
// Broken JSON, a non-string, blank or over-long title all fall back to the
// default, mirroring the FE parseCatalogPricingConfig per-field fallback.
func parseSSRCatalogPricingTitle(sentinel string) string {
	m := dataZyadConfigRe.FindStringSubmatch(sentinelOpenTag(sentinel))
	if m == nil {
		return defaultCatalogPricingTitle
	}
	raw := m[2]
	if raw == "" {
		raw = m[3]
	}
	var cfg struct {
		Title any `json:"title"`
	}
	if err := json.Unmarshal([]byte(html.UnescapeString(raw)), &cfg); err != nil {
		return defaultCatalogPricingTitle
	}
	title, ok := cfg.Title.(string)
	title = strings.TrimSpace(title)
	if !ok || title == "" || utf8.RuneCountInString(title) > maxCatalogPricingTitleLen {
		return defaultCatalogPricingTitle
	}
	return title
}

// buildCatalogPricingMarkup is the static no-JS placeholder for the
// catalog-pricing slot. The title was unescaped from an attribute, so it must
// be re-escaped before landing in HTML.
func buildCatalogPricingMarkup(title, organizationType string) string {
	href := "/auth/register"
	if organizationType != string(coretenant.OrganizationTypePlatform) {
		href = "#konsultasi"
	}
	return `<section class="zy-slot-catalog-pricing"><h2>` + html.EscapeString(title) +
		`</h2><a href="` + href + `">Lihat paket harga</a></section>`
}

func buildPricingMarkup(plans []ResolvedPricingPlan) string {
	var b strings.Builder
	b.WriteString(`<div class="zyad-pricing-plans"><div class="zyad-pricing-plans__grid">`)
	for _, plan := range plans {
		cardClass := "zyad-pricing-plans__card"
		if plan.IsFeatured {
			cardClass += " zyad-pricing-plans__card--featured"
		}
		b.WriteString(`<div class="` + cardClass + `">`)
		if plan.IsFeatured {
			b.WriteString(`<span class="zyad-pricing-plans__badge">Populer</span>`)
		}
		b.WriteString(`<p class="zyad-pricing-plans__name">` + html.EscapeString(plan.Name) + `</p>`)
		b.WriteString(`<p class="zyad-pricing-plans__price">` + html.EscapeString(plan.PriceLabel))
		if plan.IntervalLabel != "" {
			b.WriteString(` <span class="zyad-pricing-plans__interval">` + html.EscapeString(plan.IntervalLabel) + `</span>`)
		}
		b.WriteString(`</p>`)
		if plan.Description != "" {
			b.WriteString(`<p class="zyad-pricing-plans__desc">` + html.EscapeString(plan.Description) + `</p>`)
		}
		if len(plan.Features) > 0 {
			b.WriteString(`<ul class="zyad-pricing-plans__features">`)
			for _, feature := range plan.Features {
				if feature == "" {
					continue
				}
				b.WriteString(`<li>` + html.EscapeString(feature) + `</li>`)
			}
			b.WriteString(`</ul>`)
		}
		if plan.CTALabel != "" {
			b.WriteString(`<a class="zyad-pricing-plans__cta" href="` +
				html.EscapeString(safeSSRHref(plan.CTAURL)) + `">` + html.EscapeString(plan.CTALabel) + `</a>`)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

func buildHeaderMarkup(links []ssrChromeLink, branding domain.LandingBranding, p ssrHeaderPresentation) string {
	containerActive := p.Container

	classes := []string{
		"zyad-tenant-header",
		"zyad-tenant-header--" + p.Variant,
		"zyad-tenant-header--" + p.Layout,
	}
	if p.Layout == "grouped" {
		classes = append(classes, "zyad-tenant-header--group-"+p.GroupAlign)
	}
	if p.Position == "sticky" {
		classes = append(classes, "zyad-tenant-header--sticky")
	}
	if p.Position == "fixed" {
		classes = append(classes, "zyad-tenant-header--fixed")
	}
	if containerActive {
		classes = append(classes, "zyad-tenant-header--container")
	}

	styleVars := `--zyad-header-brand-color:` + html.EscapeString(p.BrandColor) +
		`;--zyad-header-nav-color:` + html.EscapeString(p.NavColor) + `;`

	var b strings.Builder
	b.WriteString(`<div class="` + strings.Join(classes, " ") + `" style="` + styleVars + `">`)
	b.WriteString(`<div class="zyad-tenant-header__inner">`)

	b.WriteString(`<a class="zyad-tenant-header__brand" href="/">`)
	if logo := strings.TrimSpace(branding.LogoLightURL); (strings.HasPrefix(logo, "https://") ||
		strings.HasPrefix(logo, "http://")) && !strings.ContainsAny(logo, "\"'<> \t\r\n") {
		b.WriteString(`<img src="` + html.EscapeString(logo) + `" alt="` +
			html.EscapeString(branding.CompanyName) + `">`)
	}
	if branding.CompanyName != "" {
		b.WriteString(`<span>` + html.EscapeString(branding.CompanyName) + `</span>`)
	}
	b.WriteString(`</a>`)

	b.WriteString(`<nav class="zyad-tenant-header__nav">`)
	for _, link := range links {
		writeAnchor(&b, link)
	}
	b.WriteString(`</nav>`)

	if p.ShowAction && (p.ActionLabel != "" || p.ActionURL != "") {
		label := p.ActionLabel
		if label == "" {
			label = "Masuk"
		}
		b.WriteString(`<a class="zyad-tenant-header__action" href="` +
			html.EscapeString(safeSSRHref(p.ActionURL)) + `">` + html.EscapeString(label) + `</a>`)
	}

	b.WriteString(`</div></div>`)
	return b.String()
}

func buildFooterMarkup(branding domain.LandingBranding, columns []ssrChromeColumn, copyright string) string {
	var b strings.Builder
	b.WriteString(`<div class="zyad-tenant-footer"><div class="zyad-tenant-footer__top">`)

	b.WriteString(`<div class="zyad-tenant-footer__brand-wrap"><div class="zyad-tenant-footer__brand">`)
	if logo := strings.TrimSpace(branding.LogoLightURL); strings.HasPrefix(logo, "https://") ||
		strings.HasPrefix(logo, "http://") {
		if !strings.ContainsAny(logo, "\"'<> \t\r\n") {
			b.WriteString(`<img src="` + html.EscapeString(logo) + `" alt="` +
				html.EscapeString(branding.CompanyName) + `">`)
		}
	}
	if branding.CompanyName != "" {
		b.WriteString(`<span>` + html.EscapeString(branding.CompanyName) + `</span>`)
	}
	b.WriteString(`</div>`)
	if tagline := strings.TrimSpace(branding.Tagline); tagline != "" {
		b.WriteString(`<p class="zyad-tenant-footer__desc">` + html.EscapeString(tagline) + `</p>`)
	}
	b.WriteString(`</div>`)

	for _, col := range columns {
		b.WriteString(`<div class="zyad-tenant-footer__col"><p class="zyad-tenant-footer__title">` +
			html.EscapeString(col.Title) + `</p><nav>`)
		for _, link := range col.Links {
			writeAnchor(&b, link)
		}
		b.WriteString(`</nav></div>`)
	}
	b.WriteString(`</div>`)

	if copyright != "" {
		b.WriteString(`<p class="zyad-tenant-footer__copyright">` + html.EscapeString(copyright) + `</p>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func writeAnchor(b *strings.Builder, link ssrChromeLink) {
	b.WriteString(`<a href="` + html.EscapeString(safeSSRHref(link.Href)) + `"`)
	if link.Target == "new_tab" || link.Target == "_blank" {
		b.WriteString(` target="_blank" rel="noopener noreferrer"`)
	}
	b.WriteString(`>` + html.EscapeString(link.Label) + `</a>`)
}

func headerChromeLinks(menus []ResolvedMenu) []ssrChromeLink {
	for _, menu := range menus {
		if menu.Location != "header" || !menu.IsActive {
			continue
		}
		items := append([]ResolvedMenuItem(nil), menu.Items...)
		sort.SliceStable(items, func(i, j int) bool { return items[i].SortOrder < items[j].SortOrder })

		links := make([]ssrChromeLink, 0, len(items))
		for _, item := range items {
			if !item.IsEnabled || item.Label == "" {
				continue
			}
			links = append(links, ssrChromeLink{
				Label:  item.Label,
				Href:   hrefForMenuItem(item.LinkType, item.Destination),
				Target: item.Target,
			})
		}
		return links
	}
	return nil
}

func footerChromeColumns(menus []ResolvedMenu) []ssrChromeColumn {
	var columns []ssrChromeColumn
	for _, menu := range menus {
		if menu.Location != "footer" || !menu.IsActive || len(menu.Items) == 0 {
			continue
		}
		items := append([]ResolvedMenuItem(nil), menu.Items...)
		sort.SliceStable(items, func(i, j int) bool { return items[i].SortOrder < items[j].SortOrder })

		links := make([]ssrChromeLink, 0, len(items))
		for _, item := range items {
			if !item.IsEnabled || item.Label == "" {
				continue
			}
			links = append(links, ssrChromeLink{
				Label: item.Label,
				Href:  hrefForMenuItem(item.LinkType, item.Destination),
			})
		}
		if len(links) > 0 {
			columns = append(columns, ssrChromeColumn{Title: menu.Name, Links: links})
		}
	}
	return columns
}

func footerCopyright(branding domain.LandingBranding, page domain.LandingPage) string {
	if page.Settings.FooterCopyrightText != "" {
		return page.Settings.FooterCopyrightText
	}
	name := branding.CompanyName
	if name == "" {
		name = page.Title
	}
	return fmt.Sprintf("© %d %s", time.Now().Year(), name)
}

func hrefForMenuItem(linkType, destination string) string {
	dest := strings.TrimSpace(destination)
	switch linkType {
	case "anchor":
		if strings.HasPrefix(dest, "#") {
			return dest
		}
		return "#" + dest
	case "internal_page", "button":
		if dest == "" || dest == "public-marketing" {
			return "/"
		}
		if strings.HasPrefix(dest, "/") {
			return dest
		}
		return "/" + dest
	default:
		if dest == "" {
			return "#"
		}
		return dest
	}
}

func safeSSRHref(raw string) string {
	href := strings.TrimSpace(raw)
	if href == "" || strings.HasPrefix(href, "//") {
		return "#"
	}
	if strings.ContainsAny(href, "\"'<>` \t\r\n") {
		return "#"
	}
	if safeSSRHrefRe.MatchString(href) {
		return href
	}
	return "#"
}

var (
	safeSSRHexColorRe = regexp.MustCompile(`^#[0-9a-fA-F]{3,8}$`)
	safeSSRRadiusRe   = regexp.MustCompile(`^(\d{1,2})px$`)
	ssrFontStacks     = map[string]string{
		"Inter":             `'Inter', 'Segoe UI', system-ui, sans-serif`,
		"Plus Jakarta Sans": `'Plus Jakarta Sans', 'Inter', system-ui, sans-serif`,
		"DM Sans":           `'DM Sans', 'Inter', system-ui, sans-serif`,
		"Merriweather":      `'Merriweather', Georgia, serif`,
		"System":            `system-ui, -apple-system, 'Segoe UI', Roboto, sans-serif`,
	}
)

func safeSSRHex(raw, fallback string) string {
	v := strings.TrimSpace(raw)
	if v == "" || !safeSSRHexColorRe.MatchString(v) {
		return fallback
	}
	return v
}

func safeSSRRadius(raw, fallback string) string {
	v := strings.TrimSpace(raw)
	if !safeSSRRadiusRe.MatchString(v) {
		return fallback
	}
	return v
}

func safeSSRFontStack(raw string) string {
	if stack, ok := ssrFontStacks[strings.TrimSpace(raw)]; ok {
		return stack
	}
	return ssrFontStacks["Inter"]
}

// buildSSRThemeCSS mirrors frontend branding-theme.ts so SSR output carries the
// same --zy-* site theme tokens as ShadowPageRenderer and GrapesEditor canvas.
func buildSSRThemeCSS(branding domain.LandingBranding) string {
	primary := safeSSRHex(branding.Colors.Primary, "#0058be")
	accent := safeSSRHex(branding.Colors.Accent, "#0ea5e9")
	surface := safeSSRHex(branding.Colors.Background, "#ffffff")
	surfaceAlt := safeSSRHex(branding.Colors.Surface, "#f7f9fb")
	ink := safeSSRHex(branding.Colors.Text, "#0b1f3a")
	muted := safeSSRHex(branding.Colors.Muted, "#475569")
	footerBg := safeSSRHex(branding.Colors.Secondary, "#0b1f3a")
	footerInk := "#cbd5e1"
	fontHeading := safeSSRFontStack(branding.Typography.HeadingFont)
	fontBody := safeSSRFontStack(branding.Typography.BodyFont)
	rawRadius := branding.Shape.ButtonRadius
	if strings.TrimSpace(rawRadius) == "" {
		rawRadius = branding.Shape.CardRadius
	}
	radius := safeSSRRadius(rawRadius, "12px")

	return fmt.Sprintf(`:root,body{--zy-primary:%s;--zy-accent:%s;--zy-surface:%s;--zy-surface-alt:%s;--zy-ink:%s;--zy-muted:%s;--zy-footer-bg:%s;--zy-footer-ink:%s;--zy-font-heading:%s;--zy-font-body:%s;--zy-radius:%s;background:var(--zy-surface);color:var(--zy-ink);font-family:var(--zy-font-body)}`,
		primary, accent, surface, surfaceAlt, ink, muted, footerBg, footerInk, fontHeading, fontBody, radius)
}
