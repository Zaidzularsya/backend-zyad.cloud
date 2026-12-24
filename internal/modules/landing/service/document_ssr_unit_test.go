package service

import (
	"strings"
	"testing"

	"zyad.cloud/internal/modules/landing/domain"
)

func grapesResolvedFixture() ResolvedPage {
	return ResolvedPage{
		Builder: string(domain.PageBuilderGrapesJS),
		Page: domain.LandingPage{
			Title:      "Halaman Demo",
			Visibility: domain.PageVisibilityPublic,
			SEO: map[string]any{
				"meta_title":       "Judul SEO",
				"meta_description": "Deskripsi SEO halaman.",
				"open_graph":       map[string]any{"image_url": "https://cdn.test/og.png"},
			},
		},
		Branding: domain.LandingBranding{CompanyName: "Acme", LogoLightURL: "https://cdn.test/logo.png"},
		HTML: `<div data-zyad-slot="tenant-nav"><span style="border:1px dashed red">placeholder</span></div>` +
			`<main><h1>Konten</h1></main>` +
			`<div data-zyad-slot="tenant-footer"><span>placeholder</span></div>`,
		CSS: "h1{color:#111}",
		Menus: []ResolvedMenu{
			{
				Location: "header",
				IsActive: true,
				Items: []ResolvedMenuItem{
					{Label: "Harga", LinkType: "internal_page", Destination: "pricing", SortOrder: 2, IsEnabled: true},
					{Label: "Beranda", LinkType: "internal_page", Destination: "public-marketing", SortOrder: 1, IsEnabled: true},
					{Label: "Off", LinkType: "anchor", Destination: "x", SortOrder: 3, IsEnabled: false},
				},
			},
			{
				Name:     "Produk",
				Location: "footer",
				IsActive: true,
				Items: []ResolvedMenuItem{
					{Label: "Fitur", LinkType: "internal_page", Destination: "fitur", SortOrder: 1, IsEnabled: true},
				},
			},
		},
	}
}

func TestRenderGrapesDocumentBuildsFullPage(t *testing.T) {
	doc := RenderGrapesDocument(grapesResolvedFixture())

	for _, want := range []string{
		"<!doctype html>",
		"<title>Judul SEO</title>",
		`<meta name="description" content="Deskripsi SEO halaman.">`,
		`<meta name="robots" content="index, follow">`,
		`<meta property="og:image" content="https://cdn.test/og.png">`,
		"h1{color:#111}",
		"<h1>Konten</h1>",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("rendered document missing %q\n---\n%s", want, doc)
		}
	}

	if strings.Contains(doc, "<script") {
		t.Fatalf("rendered document must not contain <script>: %s", doc)
	}
}

func TestRenderGrapesDocumentFillsTenantSentinels(t *testing.T) {
	doc := RenderGrapesDocument(grapesResolvedFixture())

	if strings.Contains(doc, "placeholder") || strings.Contains(doc, "dashed red") {
		t.Fatalf("sentinel placeholder not replaced: %s", doc)
	}
	// Header filled: brand + nav (sorted, disabled item dropped) + default action.
	if !strings.Contains(doc, `class="zyad-tenant-header zyad-tenant-header--solid zyad-tenant-header--grouped zyad-tenant-header--group-left zyad-tenant-header--sticky zyad-tenant-header--container"`) {
		t.Fatalf("tenant-header not filled with default presentation: %s", doc)
	}
	if !strings.Contains(doc, `<nav class="zyad-tenant-header__nav"><a href="/">Beranda</a><a href="/pricing">Harga</a></nav>`) {
		t.Fatalf("nav links wrong/unsorted: %s", doc)
	}
	if !strings.Contains(doc, `<a class="zyad-tenant-header__brand" href="/"><img src="https://cdn.test/logo.png" alt="Acme"><span>Acme</span></a>`) {
		t.Fatalf("header brand not rendered: %s", doc)
	}
	if !strings.Contains(doc, `<a class="zyad-tenant-header__action" href="/login">Masuk</a>`) {
		t.Fatalf("header action not rendered: %s", doc)
	}
	if strings.Contains(doc, ">Off<") {
		t.Fatalf("disabled nav item leaked: %s", doc)
	}
	// Footer filled with brand + column + copyright.
	if !strings.Contains(doc, `<span>Acme</span>`) ||
		!strings.Contains(doc, `<p class="zyad-tenant-footer__title">Produk</p>`) ||
		!strings.Contains(doc, `<a href="/fitur">Fitur</a>`) {
		t.Fatalf("footer chrome not filled: %s", doc)
	}
	if !strings.Contains(doc, `class="zyad-tenant-footer__copyright"`) {
		t.Fatalf("footer copyright missing: %s", doc)
	}
}

func TestRenderGrapesDocumentAppliesHeaderPresentation(t *testing.T) {
	page := grapesResolvedFixture()
	// bluemonday-style entity-encoded attribute value.
	page.HTML = `<div data-zyad-slot="tenant-nav" data-zyad-header="{&#34;position&#34;:&#34;static&#34;,&#34;variant&#34;:&#34;transparent&#34;,&#34;layout&#34;:&#34;grouped&#34;,&#34;groupAlign&#34;:&#34;center&#34;,&#34;container&#34;:false,&#34;showAction&#34;:false,&#34;actionLabel&#34;:&#34;Masuk&#34;,&#34;actionUrl&#34;:&#34;/login&#34;}"></div><main>x</main>`

	doc := RenderGrapesDocument(page)

	// The class attribute (not the CSS block) reflects the presentation.
	if !strings.Contains(doc, `class="zyad-tenant-header zyad-tenant-header--transparent zyad-tenant-header--grouped zyad-tenant-header--group-center"`) {
		t.Fatalf("presentation not applied (variant/layout/groupAlign/no-position): %s", doc)
	}
	if strings.Contains(doc, `<a class="zyad-tenant-header__action"`) {
		t.Fatalf("showAction:false must drop the action button: %s", doc)
	}
}

func TestRenderGrapesDocumentMigratesLegacyHeaderPresentation(t *testing.T) {
	// Presentations saved before position/layout/groupAlign/container existed
	// only had sticky/align. Mirrors grapes.header-component.spec.ts's
	// migration tests — must keep already-published pages visually
	// unchanged (align -> groupAlign under layout:'grouped'), except
	// container now defaulting to true.
	page := grapesResolvedFixture()
	page.HTML = `<div data-zyad-slot="tenant-nav" data-zyad-header="{&#34;sticky&#34;:false,&#34;variant&#34;:&#34;glass&#34;,&#34;align&#34;:&#34;right&#34;,&#34;showAction&#34;:true,&#34;actionLabel&#34;:&#34;Masuk&#34;,&#34;actionUrl&#34;:&#34;/login&#34;}"></div><main>x</main>`

	doc := RenderGrapesDocument(page)

	if !strings.Contains(doc, `class="zyad-tenant-header zyad-tenant-header--glass zyad-tenant-header--grouped zyad-tenant-header--group-right zyad-tenant-header--container"`) {
		t.Fatalf("legacy sticky/align presentation not migrated correctly: %s", doc)
	}
}

func TestRenderGrapesDocumentSanitisesChromeHrefsAndLabels(t *testing.T) {
	page := grapesResolvedFixture()
	page.Menus[0].Items = []ResolvedMenuItem{
		{Label: `<script>x</script>`, LinkType: "external_link", Destination: "javascript:alert(1)", IsEnabled: true},
	}

	doc := RenderGrapesDocument(page)

	if strings.Contains(doc, "javascript:alert(1)") {
		t.Fatalf("unsafe href not neutralised: %s", doc)
	}
	if !strings.Contains(doc, `<a href="#">`) {
		t.Fatalf("expected unsafe href to become #: %s", doc)
	}
	if strings.Contains(doc, "<script>x</script>") {
		t.Fatalf("nav label not escaped: %s", doc)
	}
	if !strings.Contains(doc, "&lt;script&gt;x&lt;/script&gt;") {
		t.Fatalf("expected escaped label: %s", doc)
	}
}

func TestRenderGrapesDocumentPreservesCustomStyleOnSentinel(t *testing.T) {
	// A class/id/inline-style the author added via GrapesJS's Style Manager
	// (e.g. transparent background + position:fixed to overlay a hero section)
	// must survive the fill — only the consumed data-zyad-header attribute is
	// stripped, the rest of the opening tag (and its CSS rule, carried in
	// resolved.CSS) is reused as-is.
	page := grapesResolvedFixture()
	page.HTML = `<div data-zyad-slot="tenant-nav" class="hdr-x" id="ihq2" style="opacity:.9" ` +
		`data-zyad-header="{&#34;position&#34;:&#34;sticky&#34;,&#34;variant&#34;:&#34;solid&#34;,&#34;layout&#34;:&#34;grouped&#34;,&#34;groupAlign&#34;:&#34;left&#34;,` +
		`&#34;showAction&#34;:true,&#34;actionLabel&#34;:&#34;Masuk&#34;,&#34;actionUrl&#34;:&#34;/login&#34;}">` +
		`</div><main>x</main>` +
		`<div data-zyad-slot="tenant-footer" class="ftr-x"></div>`

	doc := RenderGrapesDocument(page)

	if !strings.Contains(doc, `class="hdr-x"`) || !strings.Contains(doc, `id="ihq2"`) ||
		!strings.Contains(doc, `style="opacity:.9"`) {
		t.Fatalf("custom class/id/style on the header sentinel not preserved: %s", doc)
	}
	if !strings.Contains(doc, `class="ftr-x"`) {
		t.Fatalf("custom class on the footer sentinel not preserved: %s", doc)
	}
	if strings.Contains(doc, "data-zyad-header") {
		t.Fatalf("consumed data-zyad-header attribute should be stripped: %s", doc)
	}
}

func TestRenderGrapesDocumentFillsPricingPlansSentinel(t *testing.T) {
	page := grapesResolvedFixture()
	page.HTML = `<div data-zyad-slot="pricing-plans"><span>placeholder</span></div><main>x</main>`
	page.PricingPlans = []ResolvedPricingPlan{
		{
			ID: "p1", Name: "Starter", PriceLabel: "Rp 199.000", IntervalLabel: "/bulan",
			Features: []string{"5 halaman", "Domain kustom"}, CTALabel: "Mulai", CTAURL: "/daftar",
		},
		{
			ID: "p2", Name: "Pro", PriceLabel: "Rp 499.000", IntervalLabel: "/bulan",
			Features: []string{"Halaman tanpa batas"}, CTALabel: "Mulai", CTAURL: "/daftar", IsFeatured: true,
		},
	}

	doc := RenderGrapesDocument(page)

	if strings.Contains(doc, "placeholder") {
		t.Fatalf("sentinel placeholder not replaced: %s", doc)
	}
	if !strings.Contains(doc, `<p class="zyad-pricing-plans__name">Starter</p>`) ||
		!strings.Contains(doc, `<p class="zyad-pricing-plans__name">Pro</p>`) {
		t.Fatalf("plan names not rendered: %s", doc)
	}
	if !strings.Contains(doc, `class="zyad-pricing-plans__card zyad-pricing-plans__card--featured"`) {
		t.Fatalf("featured plan card class missing: %s", doc)
	}
	if !strings.Contains(doc, `<span class="zyad-pricing-plans__badge">Populer</span>`) {
		t.Fatalf("featured badge missing: %s", doc)
	}
	if !strings.Contains(doc, `<li>5 halaman</li>`) {
		t.Fatalf("plan features not rendered: %s", doc)
	}
	if !strings.Contains(doc, `<a class="zyad-pricing-plans__cta" href="/daftar">Mulai</a>`) {
		t.Fatalf("plan CTA not rendered: %s", doc)
	}
}

func TestRenderGrapesDocumentDropsDuplicatePricingPlansSentinel(t *testing.T) {
	page := grapesResolvedFixture()
	page.HTML = `<div data-zyad-slot="pricing-plans"></div><main>x</main><div data-zyad-slot="pricing-plans"></div>`
	page.PricingPlans = []ResolvedPricingPlan{{ID: "p1", Name: "Starter", PriceLabel: "Rp 199.000"}}

	doc := RenderGrapesDocument(page)

	if n := strings.Count(doc, `class="zyad-pricing-plans"`); n != 1 {
		t.Fatalf("expected exactly 1 rendered pricing block, got %d: %s", n, doc)
	}
	if n := strings.Count(doc, `data-zyad-slot="pricing-plans"`); n != 1 {
		t.Fatalf("expected exactly 1 remaining pricing-plans sentinel, got %d: %s", n, doc)
	}
}

func TestRenderGrapesDocumentDropsDuplicateSentinels(t *testing.T) {
	// A page mistakenly ending up with two "Header tenant" / "Footer tenant"
	// blocks (a builder bug the GrapesEditor.vue guard now prevents going
	// forward) must self-heal at render time: only the first of each is
	// filled, the rest are dropped rather than rendering twice.
	page := grapesResolvedFixture()
	page.HTML = `<div data-zyad-slot="tenant-nav"><span>placeholder</span></div>` +
		`<main><h1>Konten</h1></main>` +
		`<div data-zyad-slot="tenant-nav"><span>placeholder</span></div>` +
		`<div data-zyad-slot="tenant-footer"><span>placeholder</span></div>` +
		`<div data-zyad-slot="tenant-footer"><span>placeholder</span></div>`

	doc := RenderGrapesDocument(page)

	if n := strings.Count(doc, `class="zyad-tenant-header `); n != 1 {
		t.Fatalf("expected exactly 1 rendered header, got %d: %s", n, doc)
	}
	if n := strings.Count(doc, `class="zyad-tenant-footer"`); n != 1 {
		t.Fatalf("expected exactly 1 rendered footer, got %d: %s", n, doc)
	}
	if n := strings.Count(doc, `data-zyad-slot="tenant-nav"`); n != 1 {
		t.Fatalf("expected exactly 1 remaining tenant-nav sentinel, got %d: %s", n, doc)
	}
	if n := strings.Count(doc, `data-zyad-slot="tenant-footer"`); n != 1 {
		t.Fatalf("expected exactly 1 remaining tenant-footer sentinel, got %d: %s", n, doc)
	}
}

func TestRenderGrapesDocumentEmptyForNonGrapesPage(t *testing.T) {
	if got := RenderGrapesDocument(ResolvedPage{Page: domain.LandingPage{Title: "x"}}); got != "" {
		t.Fatalf("expected empty string for a page with no HTML, got %q", got)
	}
}

func TestRenderGrapesDocumentRobotsNoindexForPrivate(t *testing.T) {
	page := grapesResolvedFixture()
	page.Page.Visibility = domain.PageVisibilityPrivate

	doc := RenderGrapesDocument(page)
	if !strings.Contains(doc, `<meta name="robots" content="noindex, nofollow">`) {
		t.Fatalf("private page must be noindex: %s", doc)
	}
}

func catalogPricingDoc(config string) string {
	return RenderGrapesDocument(ResolvedPage{
		Builder:          string(domain.PageBuilderGrapesJS),
		OrganizationType: "platform",
		HTML:             `<div data-zyad-slot="catalog-pricing" data-zyad-config='` + config + `'></div>`,
	})
}

func TestRenderGrapesDocumentCatalogPricingPlaceholder(t *testing.T) {
	doc := catalogPricingDoc(`{"title":"Paket &lt;b&gt;"}`)
	for _, want := range []string{`class="zy-slot-catalog-pricing"`, `href="/auth/register"`, `Lihat paket harga`, `Paket &lt;b&gt;`} {
		if !strings.Contains(doc, want) {
			t.Fatalf("missing %q:\n%s", want, doc)
		}
	}
	if strings.Contains(doc, `<b>`) {
		t.Fatalf("title not escaped:\n%s", doc)
	}
}

func TestRenderGrapesDocumentCatalogPricingDefaultTitle(t *testing.T) {
	const def = "Pilih paket sesuai tahap bisnis Anda"
	for name, cfg := range map[string]string{
		"empty object": `{}`,
		"broken json":  `{not json`,
		"wrong type":   `{"title":123}`,
		"blank title":  `{"title":"   "}`,
	} {
		if doc := catalogPricingDoc(cfg); !strings.Contains(doc, "<h2>"+def+"</h2>") {
			t.Fatalf("%s: default title missing:\n%s", name, doc)
		}
	}
	doc := RenderGrapesDocument(ResolvedPage{
		Builder:          string(domain.PageBuilderGrapesJS),
		OrganizationType: "platform",
		HTML:             `<div data-zyad-slot="catalog-pricing"></div>`,
	})
	if !strings.Contains(doc, "<h2>"+def+"</h2>") {
		t.Fatalf("no config attr: default title missing:\n%s", doc)
	}
}

func TestRenderGrapesDocumentCatalogPricingEscapesInjectedHTML(t *testing.T) {
	doc := catalogPricingDoc(`{"title":"</h2><script>alert(1)</script>"}`)
	if strings.Contains(doc, "<script>alert(1)") || strings.Contains(doc, "</h2><script") {
		t.Fatalf("HTML injection through config:\n%s", doc)
	}
}

func TestRenderGrapesDocumentCatalogPricingOnlyFirstSentinel(t *testing.T) {
	doc := RenderGrapesDocument(ResolvedPage{
		Builder:          string(domain.PageBuilderGrapesJS),
		OrganizationType: "platform",
		HTML: `<div data-zyad-slot="catalog-pricing"></div><p>x</p>` +
			`<div data-zyad-slot="catalog-pricing"></div>`,
	})
	if n := strings.Count(doc, `class="zy-slot-catalog-pricing"`); n != 1 {
		t.Fatalf("expected 1 placeholder, got %d", n)
	}
}

func TestRenderGrapesDocumentCatalogPricingTenantAndEmptyOrg(t *testing.T) {
	tenantDoc := RenderGrapesDocument(ResolvedPage{
		Builder:          string(domain.PageBuilderGrapesJS),
		OrganizationType: "customer",
		HTML:             `<div data-zyad-slot="catalog-pricing" data-zyad-config='{"title":"Paket Internet"}'></div><p>x</p>`,
	})
	for _, want := range []string{"zy-slot-catalog-pricing", "Paket Internet", `href="#konsultasi"`} {
		if !strings.Contains(tenantDoc, want) {
			t.Fatalf("customer: missing %q in:\n%s", want, tenantDoc)
		}
	}
	if strings.Contains(tenantDoc, `href="/auth/register"`) {
		t.Fatalf("customer SSR must not link to platform /auth/register:\n%s", tenantDoc)
	}

	emptyDoc := RenderGrapesDocument(ResolvedPage{
		Builder:          string(domain.PageBuilderGrapesJS),
		OrganizationType: "",
		HTML:             `<div data-zyad-slot="catalog-pricing"></div><p>x</p>`,
	})
	for _, bad := range []string{"zy-slot-catalog-pricing", "Lihat paket harga", "<h2>"} {
		if strings.Contains(emptyDoc, bad) {
			t.Fatalf("empty org: unexpected %q:\n%s", bad, emptyDoc)
		}
	}
	if !strings.Contains(emptyDoc, "<p>x</p>") {
		t.Fatalf("empty org: surrounding content lost:\n%s", emptyDoc)
	}
}

func TestRenderGrapesDocumentInjectsSiteThemeAndFooterTagline(t *testing.T) {
	doc := RenderGrapesDocument(ResolvedPage{
		Builder: string(domain.PageBuilderGrapesJS),
		HTML:    `<div data-zyad-slot="tenant-footer"></div>`,
		Branding: domain.LandingBranding{
			CompanyName: "Klinik Sehat",
			Tagline:     "Layanan kesehatan keluarga terpercaya.",
			Colors: domain.BrandingColors{
				Primary:   "#0f766e",
				Accent:    "#14b8a6",
				Secondary: "#132a27",
				Text:      "red;}</style><script>alert(1)</script>",
			},
			Typography: domain.BrandingTypography{
				HeadingFont: "Plus Jakarta Sans",
			},
			Shape: domain.BrandingShape{
				ButtonRadius: "16px",
			},
		},
	})
	for _, want := range []string{
		"--zy-primary:#0f766e",
		"--zy-accent:#14b8a6",
		"--zy-footer-bg:#132a27",
		"--zy-ink:#0b1f3a",
		"--zy-radius:16px",
		"Plus Jakarta Sans",
		`<p class="zyad-tenant-footer__desc">Layanan kesehatan keluarga terpercaya.</p>`,
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("missing %q in SSR output:\n%s", want, doc)
		}
	}
	if strings.Contains(doc, "<script>alert(1)</script>") {
		t.Fatalf("injected script leaked through theme color")
	}
}
