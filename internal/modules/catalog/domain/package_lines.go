package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

var (
	ErrQuotaWithoutModule        = errors.New("Ada batas yang modulnya dimatikan di paket ini")
	ErrMikrotikWithoutReceivable = errors.New("MikroTik dan isolir otomatis membutuhkan modul tagihan")
	ErrQuotaBelowOne             = errors.New("Batas pemakaian minimal 1")
)

const (
	featureCustomDomain   = "landing.custom_domain"
	featurePageActivation = "landing.page_activation"
	featureProThemes      = "landing.pro_themes"
	featureMikrotik       = "mikrotik.enabled"
	featureMikrotikRouter = "mikrotik.max_routers"
	featureReceivable     = "receivable.enabled"
	featureStorage        = "storage.max_bytes"
	featureMaxDomains     = "domain.max_domains"
	bytesPerMB            = 1024 * 1024
)

// packageExtras: fitur di luar akses dasar, urut seperti di kartu harga.
var packageExtras = []struct{ Key, Text string }{
	{featureMikrotik, "MikroTik dan isolir otomatis"},
	{featureProThemes, "Tema Pro Non-Editor"},
	{featureCustomDomain, "Pakai domain sendiri"},
	{featurePageActivation, "Jual landing page ke klien"},
}

// packageLimits: batas yang tampil di kartu harga. Default 0 = tanpa baris berarti tanpa batas.
// RequiresModule: bila diisi, baris hanya tampil saat modul boolean tersebut aktif di paket.
// Urutan dan teksnya sama dengan LIMITS di frontend (package-form.ts).
var packageLimits = []struct {
	Key, Name, Before, After string
	Default                  int64
	RequiresModule           string
}{
	{Key: featureMikrotikRouter, Name: "Router MikroTik", Before: "Hingga ", After: " router MikroTik", RequiresModule: featureMikrotik},
	{Key: "users.max_users", Name: "User", Before: "Hingga ", After: " user"},
	{Key: "crm.max_contacts", Name: "Kontak", Before: "Hingga ", After: " kontak"},
	{Key: "crm.max_leads", Name: "Lead", Before: "Hingga ", After: " lead"},
	{Key: "landing.max_pages", Name: "Halaman landing page", After: " halaman landing page"},
	{Key: "receivable.max_invoices_per_month", Name: "Invoice per bulan", After: " invoice per bulan"},
	{Key: featureStorage, Name: "Storage", Before: "Storage "},
	{Key: "crm.max_companies", Name: "Perusahaan", Before: "Hingga ", After: " perusahaan"},
	{Key: "crm.max_deals", Name: "Deal", Before: "Hingga ", After: " deal"},
	{Key: "crm.max_pipelines", Name: "Pipeline penjualan", After: " pipeline penjualan"},
	{Key: "crm.max_quotations_per_month", Name: "Penawaran per bulan", After: " penawaran per bulan"},
	{Key: "crm.max_sales_orders_per_month", Name: "Sales order per bulan", After: " sales order per bulan"},
	{Key: "landing.max_sections_per_page", Name: "Section per halaman", After: " section per halaman"},
	{Key: featureMaxDomains, Name: "Subdomain", After: " subdomain"},
	{Key: "social.max_service_areas", Name: "Area layanan", After: " area layanan", Default: 10},
}

func featureValues(features []ProductFeature) map[string]string {
	out := make(map[string]string, len(features))
	for _, f := range features {
		out[f.FeatureKey] = string(bytes.TrimSpace(f.Value))
	}
	return out
}

func numberOf(raw string) (int64, bool) {
	var n int64
	if raw == "" || json.Unmarshal([]byte(raw), &n) != nil {
		return 0, false
	}
	return n, true
}

// PackageLines menyusun isi kartu harga: fitur tambahan dulu, lalu setiap batas. Batas yang tidak ditulis
// paket memakai angka akses dasar, karena itulah yang benar-benar diterima pembeli.
func PackageLines(features, base []ProductFeature, texts map[string]string) []string {
	own, fallback := featureValues(features), featureValues(base)
	lines := make([]string, 0, len(packageExtras)+len(packageLimits))
	add := func(key, text string) {
		if custom := strings.TrimSpace(texts[key]); custom != "" {
			text = custom
		}
		lines = append(lines, text)
	}
	for _, e := range packageExtras {
		if own[e.Key] == "true" {
			add(e.Key, e.Text)
		}
	}
	for _, l := range packageLimits {
		if l.RequiresModule != "" && own[l.RequiresModule] != "true" && fallback[l.RequiresModule] != "true" {
			continue
		}
		value, ok := numberOf(own[l.Key])
		if !ok {
			value, ok = numberOf(fallback[l.Key])
		}
		if !ok && l.Default > 0 {
			value, ok = l.Default, true
		}
		// Paket yang menjual halaman ke klien mendapat tepat satu subdomain bila tidak diatur.
		if !ok && l.Key == featureMaxDomains && own[featurePageActivation] == "true" {
			value, ok = 1, true
		}
		if !ok {
			add(l.Key, l.Name+" tanpa batas")
			continue
		}
		shown := groupThousands(value)
		if l.Key == featureStorage {
			shown = storageText(value)
		}
		add(l.Key, l.Before+shown+l.After)
	}
	return lines
}

func storageText(value int64) string {
	mb := value / bytesPerMB
	if mb >= 1024 && mb%1024 == 0 {
		return groupThousands(mb/1024) + " GB"
	}
	return groupThousands(mb) + " MB"
}

func groupThousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "." + s[i:]
	}
	return s
}

// CheckPackage menolak isi paket yang tidak akan bekerja, dinilai bersama akses dasar yang selalu didapat.
func CheckPackage(features, base []ProductFeature) error {
	effective := featureValues(base)
	own := featureValues(features)
	for k, v := range own {
		effective[k] = v
	}
	for key, raw := range own {
		n, isNumber := numberOf(raw)
		if !isNumber {
			continue
		}
		if n < 1 {
			return ErrQuotaBelowOne
		}
		module, _, _ := strings.Cut(key, ".")
		if v, known := effective[module+".enabled"]; known && v != "true" {
			return ErrQuotaWithoutModule
		}
		if key == featureMikrotikRouter && effective[featureMikrotik] != "true" {
			return ErrQuotaWithoutModule
		}
	}
	if effective[featureMikrotik] == "true" && effective[featureReceivable] != "true" {
		return ErrMikrotikWithoutReceivable
	}
	return nil
}

// CompletePackage menulis batas yang harus eksplisit. Pemberian akses melengkapi paket "jual halaman"
// dengan angka lama bila kosong (reseller bundle), dan angka itu bisa lebih kecil daripada akses dasar yang
// tertulis di kartu. Domain sendiri tanpa kuota berarti nol domain.
func CompletePackage(features, base []ProductFeature) []ProductFeature {
	own, fallback := featureValues(features), featureValues(base)
	out := append([]ProductFeature(nil), features...)
	add := func(key, raw string) {
		if _, ok := own[key]; !ok && raw != "" {
			out = append(out, ProductFeature{FeatureKey: key, Value: json.RawMessage(raw)})
		}
	}
	if own[featurePageActivation] == "true" {
		add("landing.max_pages", fallback["landing.max_pages"])
		add("landing.max_sections_per_page", fallback["landing.max_sections_per_page"])
		add(featureStorage, fallback[featureStorage])
	}
	if own[featureCustomDomain] == "true" {
		add("domain.max_custom_domains", "1")
	}
	return out
}
