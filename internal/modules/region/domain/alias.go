package domain

import "strings"

// Nilai RegencyKind.
const (
	RegencyKindKabupaten = "kabupaten"
	RegencyKindKota      = "kota"
)

// provinceAliases memetakan nama (sudah dinormalisasi) ke nama kanonik dataset.
var provinceAliases = map[string]string{
	"west java":                    "jawa barat",
	"east java":                    "jawa timur",
	"central java":                 "jawa tengah",
	"special region of yogyakarta": "daerah istimewa yogyakarta",
	"di yogyakarta":                "daerah istimewa yogyakarta",
	"yogyakarta":                   "daerah istimewa yogyakarta",
	// Dataset Kepmendagri 2025 memakai nama lengkap "Daerah Khusus Ibukota Jakarta".
	"dki jakarta":                       "daerah khusus ibukota jakarta",
	"jakarta":                           "daerah khusus ibukota jakarta",
	"daerah khusus jakarta":             "daerah khusus ibukota jakarta",
	"special capital region of jakarta": "daerah khusus ibukota jakarta",
	"banten":                            "banten",
	"bali":                              "bali",
}

// ResolveProvinceAlias menerjemahkan nama provinsi (bahasa Inggris/varian umum geocoder) ke nama kanonik.
// Input harus sudah melalui Normalize(LevelProvince, ...).
func ResolveProvinceAlias(normalized string) (string, bool) {
	c, ok := provinceAliases[normalized]
	return c, ok
}

// ResolveRegencyAlias membuang akhiran bahasa Inggris "regency"/"city" dan mengembalikan jenisnya.
// Input harus sudah melalui Normalize(LevelRegency, ...).
func ResolveRegencyAlias(normalized string) (string, string, bool) {
	for suffix, kind := range map[string]string{
		" regency": RegencyKindKabupaten,
		" city":    RegencyKindKota,
	} {
		if base, ok := strings.CutSuffix(normalized, suffix); ok && base != "" {
			return base, kind, true
		}
	}
	return normalized, "", false
}
