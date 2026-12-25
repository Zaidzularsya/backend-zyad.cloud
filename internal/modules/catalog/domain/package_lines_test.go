package domain

import (
	"encoding/json"
	"reflect"
	"testing"
)

func feat(kv ...string) []ProductFeature {
	out := []ProductFeature{}
	for i := 0; i < len(kv); i += 2 {
		out = append(out, ProductFeature{FeatureKey: kv[i], Value: json.RawMessage(kv[i+1])})
	}
	return out
}

var baseForTest = feat("crm.enabled", "true", "crm.max_contacts", "100", "landing.max_pages", "3",
	"landing.max_sections_per_page", "12", "users.max_users", "2", "storage.max_bytes", "524288000", "receivable.enabled", "true")

// Daftar ini sama dengan uji package-form.spec.ts di frontend: pratinjau dan halaman harga harus sama.
func TestPackageLinesMatchThePreview(t *testing.T) {
	got := PackageLines(feat("mikrotik.enabled", "true", "mikrotik.max_routers", "5", "landing.pro_themes", "true", "landing.custom_domain", "false", "users.max_users", "10",
		"storage.max_bytes", "5368709120", "crm.max_leads", "2500"), baseForTest, map[string]string{"crm.max_leads": "Lead sampai 2.500"})
	want := []string{
		"MikroTik dan isolir otomatis", "Tema Pro Non-Editor", "Hingga 5 router MikroTik", "Hingga 10 user", "Hingga 100 kontak", "Lead sampai 2.500", "3 halaman landing page",
		"Invoice per bulan tanpa batas", "Storage 5 GB", "Perusahaan tanpa batas", "Deal tanpa batas", "Pipeline penjualan tanpa batas",
		"Penawaran per bulan tanpa batas", "Sales order per bulan tanpa batas", "12 section per halaman", "Subdomain tanpa batas", "10 area layanan",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lines:\n%q\nwant:\n%q", got, want)
	}
}

func TestPackageLinesOmitsMikrotikRoutersWhenDisabled(t *testing.T) {
	got := PackageLines(feat("users.max_users", "2"), baseForTest, nil)
	for _, line := range got {
		if line == "Router MikroTik tanpa batas" {
			t.Fatalf("must omit mikrotik.max_routers when mikrotik.enabled is off: %q", got)
		}
	}
}

func TestPackageLinesResellerSubdomain(t *testing.T) {
	got := PackageLines(feat("landing.page_activation", "true", "storage.max_bytes", "786432000"), baseForTest, nil)
	if got[0] != "Jual landing page ke klien" || got[6] != "Storage 750 MB" || got[13] != "1 subdomain" {
		t.Fatalf("lines = %q", got)
	}
}

func TestCheckPackage(t *testing.T) {
	cases := []struct {
		name     string
		features []ProductFeature
		base     []ProductFeature
		want     error
	}{
		{"base modules are enough", feat("crm.max_leads", "10", "mikrotik.enabled", "true"), baseForTest, nil},
		{"quota with its module off", feat("crm.enabled", "false", "crm.max_leads", "10"), baseForTest, ErrQuotaWithoutModule},
		{"mikrotik without receivable", feat("mikrotik.enabled", "true"), feat("crm.enabled", "true"), ErrMikrotikWithoutReceivable},
		{"mikrotik router cap without mikrotik", feat("mikrotik.max_routers", "1"), baseForTest, ErrQuotaWithoutModule},
		{"zero quota", feat("users.max_users", "0"), baseForTest, ErrQuotaBelowOne},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := CheckPackage(tc.features, tc.base); err != tc.want {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestCompletePackageWritesTheNumbersOnTheCard(t *testing.T) {
	got := featureValues(CompletePackage(feat("landing.page_activation", "true", "landing.max_pages", "25", "landing.custom_domain", "true"), baseForTest))
	want := map[string]string{"landing.page_activation": "true", "landing.max_pages": "25", "landing.custom_domain": "true",
		"landing.max_sections_per_page": "12", "storage.max_bytes": "524288000", "domain.max_custom_domains": "1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("features = %v", got)
	}
	if n := len(CompletePackage(feat("users.max_users", "5"), baseForTest)); n != 1 {
		t.Fatalf("a plain package must stay as entered, got %d features", n)
	}
}
