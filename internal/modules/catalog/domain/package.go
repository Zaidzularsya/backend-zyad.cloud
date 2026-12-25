package domain

import (
	"strings"
	"unicode"

	"zyad.cloud/internal/shared/pricing"
)

// Package adalah satu paket seperti dilihat pembeli: satu nama, satu isi, harga bulanan dan (opsional)
// tahunan. Di katalog tiap frekuensi tetap satu produk; keduanya dihubungkan oleh kode listing yang sama.
type Package struct {
	ID           string // produk bulanan
	Name         string
	Description  string
	TaxPercent   string
	MonthlyPrice string
	AnnualPrice  *string // nil = tidak dijual tahunan
	IsPublic     bool
	System       string // "", "free", "base_tenant", "base_customer"
	Features     []ProductFeature
	CardTexts    map[string]string // feature_key -> teks pengganti di kartu harga
}

const (
	PackageFree         = "free"
	PackageBaseTenant   = "base_tenant"
	PackageBaseCustomer = "base_customer"
)

// SystemPackage mengenali produk sistem dari SKU-nya; kosong untuk produk biasa.
func SystemPackage(sku, freeSKU string) string {
	switch {
	case sku == "":
		return ""
	case strings.EqualFold(sku, SKUBaseTenant):
		return PackageBaseTenant
	case strings.EqualFold(sku, SKUBaseCustomer):
		return PackageBaseCustomer
	case freeSKU != "" && strings.EqualFold(sku, freeSKU):
		return PackageFree
	}
	return ""
}

func IsBaseSet(system string) bool {
	return system == PackageBaseTenant || system == PackageBaseCustomer
}

// IsPackageProduct: produk yang dijual sebagai paket (langganan prabayar bulanan/tahunan di halaman harga).
func IsPackageProduct(p Product) bool {
	return p.ListingCode != "" && p.Pricing.ChargeType == pricing.Recurring && p.Pricing.PaymentTiming == pricing.Prepaid &&
		(p.Pricing.Frequency == pricing.Monthly || p.Pricing.Frequency == pricing.Annual)
}

// GroupPackages menyatukan produk bulanan dan tahunan ber-kode listing sama. Produk tahunan tanpa pasangan
// bulanan bukan paket dan tetap diurus sebagai produk biasa.
func GroupPackages(products []Product, freeSKU string) (packages, baseSets []Package) {
	packages, baseSets = []Package{}, []Package{}
	annual := map[string]string{}
	for _, p := range products {
		if IsPackageProduct(p) && p.Pricing.Frequency == pricing.Annual {
			annual[p.ListingCode] = p.BasePrice
		}
	}
	for _, p := range products {
		system := SystemPackage(p.SKU, freeSKU)
		if system == "" && (!IsPackageProduct(p) || p.Pricing.Frequency != pricing.Monthly) {
			continue
		}
		pkg := Package{
			ID: p.ID, Name: p.Name, Description: p.Description, TaxPercent: p.TaxPercent, MonthlyPrice: p.BasePrice,
			IsPublic: p.IsPublic && p.IsActive, System: system, Features: p.Features, CardTexts: p.CardTexts,
		}
		if price, ok := annual[p.ListingCode]; ok && system == "" {
			pkg.AnnualPrice = &price
		}
		if IsBaseSet(system) {
			baseSets = append(baseSets, pkg)
		} else {
			packages = append(packages, pkg)
		}
	}
	return packages, baseSets
}

// PackageCode menurunkan kode listing dari nama paket ("Tim Kecil" -> "tim-kecil").
func PackageCode(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
		if b.Len() >= 40 {
			break
		}
	}
	if code := strings.Trim(b.String(), "-"); code != "" {
		return code
	}
	return "paket"
}
