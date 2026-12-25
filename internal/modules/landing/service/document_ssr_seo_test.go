package service

import (
	"strings"
	"testing"

	"zyad.cloud/internal/modules/landing/domain"
)

func TestRenderGrapesDocumentEmitsFullSEOMetaTags(t *testing.T) {
	doc := RenderGrapesDocument(ResolvedPage{
		Page: domain.LandingPage{
			Title:      "Fallback",
			Visibility: domain.PageVisibilityPublic,
			SEO: map[string]any{
				"meta_title":       "NusaFiber — Internet Fiber RT/RW Net",
				"meta_description": "Pasang internet fiber rumahan stabil tanpa FUP.",
				"canonical_url":    "https://nusafiber.id/",
				"robots":           map[string]any{"index": true, "follow": false},
				"open_graph": map[string]any{
					"image_url": "https://nusafiber.id/og.png",
				},
			},
		},
		Branding: domain.LandingBranding{CompanyName: "NusaFiber"},
		HTML:     "<main><h1>NusaFiber</h1></main>",
	})

	for _, want := range []string{
		`<link rel="canonical" href="https://nusafiber.id/">`,
		`<meta name="robots" content="index, nofollow">`,
		`<meta property="og:locale" content="id_ID">`,
		`<meta property="og:site_name" content="NusaFiber">`,
		`<meta property="og:url" content="https://nusafiber.id/">`,
		`<meta name="twitter:card" content="summary_large_image">`,
		`<meta name="twitter:image" content="https://nusafiber.id/og.png">`,
		`<meta name="twitter:title" content="NusaFiber — Internet Fiber RT/RW Net">`,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("SSR document missing %q:\n%s", want, doc)
		}
	}
}
