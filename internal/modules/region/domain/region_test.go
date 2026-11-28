package domain

import "testing"

func TestNormalizeDistrictKeepsKotaPrefix(t *testing.T) {
	cases := map[string]string{
		"Kota Baru":           "kota baru",
		"Kec. Cikarang Utara": "cikarang utara",
		"Kecamatan Setu":      "setu",
	}
	for in, want := range cases {
		if got := Normalize(LevelDistrict, in); got != want {
			t.Errorf("Normalize(district,%q)=%q want %q", in, got, want)
		}
	}
}

func TestNormalizeRegencyStripsAdministrativePrefix(t *testing.T) {
	cases := map[string]string{
		"Kota Administrasi Jakarta Selatan":       "jakarta selatan",
		"Kabupaten Administrasi Kepulauan Seribu": "kepulauan seribu",
		"KABUPATEN BEKASI":                        "bekasi",
		"Kab. Bekasi":                             "bekasi",
		"Kota Bekasi":                             "bekasi",
		"Kotabaru":                                "kotabaru",
		"Kota":                                    "kota",
	}
	for in, want := range cases {
		if got := Normalize(LevelRegency, in); got != want {
			t.Errorf("Normalize(regency,%q)=%q want %q", in, got, want)
		}
	}
}

func TestNormalizeProvince(t *testing.T) {
	if got := Normalize(LevelProvince, "Provinsi Jawa Barat"); got != "jawa barat" {
		t.Fatalf("got %q", got)
	}
}

func TestNormalizeSanitizesInvalidInput(t *testing.T) {
	if got := Normalize(LevelDistrict, "\xff\x00Cikarang"); got != "cikarang" {
		t.Fatalf("got %q", got)
	}
	if got := Normalize(LevelDistrict, "  Cikarang,   Utara. "); got != "cikarang utara" {
		t.Fatalf("got %q", got)
	}
}

func TestProvinceAliasEnglish(t *testing.T) {
	if got, ok := ResolveProvinceAlias("west java"); !ok || got != "jawa barat" {
		t.Fatalf("got %q %v", got, ok)
	}
	if got, ok := ResolveProvinceAlias("special region of yogyakarta"); !ok || got != "daerah istimewa yogyakarta" {
		t.Fatalf("got %q %v", got, ok)
	}
	if _, ok := ResolveProvinceAlias("jawa barat"); ok {
		t.Fatal("unexpected alias for canonical name")
	}
}

func TestRegencyAliasSuffix(t *testing.T) {
	got, kind, ok := ResolveRegencyAlias("bekasi regency")
	if !ok || got != "bekasi" || kind != RegencyKindKabupaten {
		t.Fatalf("got %q %q %v", got, kind, ok)
	}
	got, kind, ok = ResolveRegencyAlias("bekasi city")
	if !ok || got != "bekasi" || kind != RegencyKindKota {
		t.Fatalf("got %q %q %v", got, kind, ok)
	}
	if got, _, ok = ResolveRegencyAlias("bekasi"); ok || got != "bekasi" {
		t.Fatalf("got %q %v", got, ok)
	}
}

// Alias canonical names must equal the dataset's normalized province names.
func TestProvinceAliasJakartaMatchesDatasetName(t *testing.T) {
	for _, in := range []string{"dki jakarta", "jakarta", "special capital region of jakarta"} {
		if got, ok := ResolveProvinceAlias(in); !ok || got != Normalize(LevelProvince, "Daerah Khusus Ibukota Jakarta") {
			t.Errorf("ResolveProvinceAlias(%q)=%q %v", in, got, ok)
		}
	}
}
