package domain

import (
	"strings"
	"unicode"
)

type Level string

const (
	LevelProvince Level = "province"
	LevelRegency  Level = "regency"
	LevelDistrict Level = "district"
)

// Region adalah satu baris dataset wilayah (kode berformat titik Kemendagri: 32, 32.16, 32.16.04).
type Region struct {
	Code           string
	ParentCode     string
	Level          Level
	Name           string
	NameNormalized string
	RegencyKind    string
	DatasetVersion string
	Active         bool
}

// Awalan yang dibuang per level, urut dari yang terpanjang agar "kota administrasi" menang atas "kota".
var levelPrefixes = map[Level][]string{
	LevelProvince: {"provinsi"},
	LevelRegency:  {"kabupaten administrasi", "kota administrasi", "kabupaten", "kab", "kota"},
	LevelDistrict: {"kecamatan", "kec"},
}

// Normalize mengubah nama wilayah (dari dataset maupun input user/geocoder) ke bentuk pembanding:
// UTF-8 valid tanpa NUL, huruf kecil, tanpa tanda baca, spasi rapat, tanpa awalan administratif level tsb.
// Awalan hanya dibuang sebagai kata utuh dan hanya bila masih ada sisa nama ("Kota Baru" tetap
// "kota baru" pada level district; "Kotabaru" tidak terpotong).
func Normalize(level Level, name string) string {
	name = strings.ToValidUTF8(name, "")
	name = strings.ReplaceAll(name, "\x00", "")

	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r == '\'' || r == '’' || r == '`':
			// apostrof dibuang tanpa spasi: "Ma'ruf" -> "maruf"
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		default:
			b.WriteRune(' ')
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")

	for _, p := range levelPrefixes[level] {
		if rest, ok := strings.CutPrefix(out, p+" "); ok {
			return rest
		}
	}
	return out
}

// RegionWithAncestors adalah wilayah beserta nama kab/kota dan provinsi induknya (untuk disambiguasi).
// RegencyName kosong untuk level province/regency; ProvinceName kosong untuk level province.
type RegionWithAncestors struct {
	Region
	RegencyName  string
	ProvinceName string
}
