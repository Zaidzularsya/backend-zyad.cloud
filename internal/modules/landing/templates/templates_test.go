package templates

import (
	"encoding/json"
	"regexp"
	"testing"

	"zyad.cloud/internal/modules/landing/domain"
)

func TestLoadSeeds_ValidAndComplete(t *testing.T) {
	seeds, err := LoadSeeds()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"asosiasi-foto", "isp-foto", "jasa-foto", "klinik-foto",
		"properti-foto", "restoran-foto", "sekolah-foto", "toko-foto", "zyad-marketing",
	}
	if len(seeds) != len(want) {
		t.Fatalf("got %d seeds, want %d", len(seeds), len(want))
	}
	for i, s := range seeds {
		if s.Slug != want[i] {
			t.Errorf("seed[%d] slug = %q, want %q (sorted by slug)", i, s.Slug, want[i])
		}
		if !domain.IsValidPageTemplateCategory(s.Category) {
			t.Errorf("%s: invalid category %q", s.Slug, s.Category)
		}
		if s.Version < 1 || s.HTML == "" || s.Name == "" {
			t.Errorf("%s: incomplete seed", s.Slug)
		}
		if (s.Slug == "zyad-marketing") != s.PlatformOnly {
			t.Errorf("%s: platform_only = %v", s.Slug, s.PlatformOnly)
		}
	}
}

// leadFormStyles = pemetaan gaya Form Konsultasi per template unggulan.
var leadFormStyles = map[string]string{
	"klinik-foto":    "minimal",
	"sekolah-foto":   "kartu",
	"asosiasi-foto":  "kartu",
	"isp-foto":       "glass",
	"jasa-foto":      "split",
	"toko-foto":      "kartu",
	"restoran-foto":  "glass",
	"properti-foto":  "minimal",
	"zyad-marketing": "split",
}

var leadFormSentinel = regexp.MustCompile(`<div data-zyad-slot="lead-form" data-zyad-config='([^']*)'>`)

type seedLeadFormConfig struct {
	Style   string `json:"style"`
	Columns *int   `json:"columns"`
	Split   *struct {
		Title  string   `json:"title"`
		Points []string `json:"points"`
	} `json:"split"`
}

func TestSeeds_LeadFormStyles(t *testing.T) {
	seeds, err := LoadSeeds()
	if err != nil {
		t.Fatal(err)
	}
	splits := map[string]splitWant{
		"jasa-foto": {"Konsultasi gratis 30 menit", []string{
			"Tanpa biaya dan tanpa komitmen",
			"Dijawab tim kami dalam 1 hari kerja",
			"Rekomendasi sesuai kebutuhan Anda",
		}},
		"zyad-marketing": {"Bicarakan kebutuhan bisnis Anda", []string{
			"Demo 30 menit bersama tim kami",
			"Rekomendasi paket sesuai alur bisnis Anda",
			"Didukung tim lokal Indonesia",
		}},
	}
	twoColumns := map[string]bool{"sekolah-foto": true, "asosiasi-foto": true}

	seen := 0
	for _, s := range seeds {
		matches := leadFormSentinel.FindAllStringSubmatch(s.HTML, -1)
		wantStyle, mapped := leadFormStyles[s.Slug]
		if !mapped {
			if len(matches) != 0 {
				t.Errorf("%s: unexpected lead-form sentinel", s.Slug)
			}
			continue
		}
		seen++
		if len(matches) != 1 {
			t.Errorf("%s: want exactly one lead-form sentinel, got %d", s.Slug, len(matches))
			continue
		}
		var raw map[string]any
		if err := json.Unmarshal([]byte(matches[0][1]), &raw); err != nil {
			t.Errorf("%s: invalid data-zyad-config JSON: %v", s.Slug, err)
			continue
		}
		if _, has := raw["form_id"]; has {
			t.Errorf("%s: seed must not be bound to a form (form_id present)", s.Slug)
		}
		var cfg seedLeadFormConfig
		_ = json.Unmarshal([]byte(matches[0][1]), &cfg)
		if cfg.Style != wantStyle {
			t.Errorf("%s: style = %q, want %q", s.Slug, cfg.Style, wantStyle)
		}
		if twoColumns[s.Slug] && (cfg.Columns == nil || *cfg.Columns != 2) {
			t.Errorf("%s: want columns 2", s.Slug)
		}
		if want, ok := splits[s.Slug]; ok {
			if cfg.Split == nil || cfg.Split.Title != want.title || len(cfg.Split.Points) != len(want.points) {
				t.Errorf("%s: split = %+v, want %+v", s.Slug, cfg.Split, want)
				continue
			}
			for i, p := range want.points {
				if cfg.Split.Points[i] != p {
					t.Errorf("%s: split point %d = %q, want %q", s.Slug, i, cfg.Split.Points[i], p)
				}
			}
		} else if cfg.Split != nil {
			t.Errorf("%s: non-split style must not carry split content", s.Slug)
		}
	}
	if seen != len(leadFormStyles) {
		t.Errorf("checked %d templates, want %d", seen, len(leadFormStyles))
	}
}

var shorthandVarCSSRe = regexp.MustCompile(`(?i)(?:^|[;{\s])(?:background|border-radius)\s*:\s*[^;{}]*\bvar\(`)

// TestSeeds_NoShorthandCSSWithVar mencegah bug GrapesJS CSSOM: shorthand
// `background:` / `border-radius:` yang berisi `var(...)` ikut terhapus saat
// editor menyimpan halaman. Gunakan `background-color`, `background-image`,
// atau `border-top-left-radius` dkk.
func TestSeeds_NoShorthandCSSWithVar(t *testing.T) {
	seeds, err := LoadSeeds()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range seeds {
		if m := shorthandVarCSSRe.FindString(s.CSS); m != "" {
			t.Errorf("%s: shorthand CSS dengan var() akan hilang di GrapesJS: %q", s.Slug, m)
		}
	}
}

type splitWant struct {
	title  string
	points []string
}
