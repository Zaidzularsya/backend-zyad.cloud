//go:build integration

package repository

import (
	"context"
	"slices"
	"testing"
	"time"

	"zyad.cloud/internal/modules/region/domain"
	"zyad.cloud/internal/platform/database/testutil"
)

func TestRegionRepositorySearchAndChildren(t *testing.T) {
	repo := NewRegionRepository(testutil.OpenTestDatabase(t))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	provinces, err := repo.Children(ctx, "")
	if err != nil {
		t.Fatalf("children of root: %v", err)
	}
	if len(provinces) != 38 || provinces[0].Name != "Aceh" || provinces[0].ParentCode != "" {
		t.Fatalf("provinces = %d, first %+v", len(provinces), provinces[0])
	}
	regencies, err := repo.Children(ctx, "32")
	if err != nil {
		t.Fatalf("children of 32: %v", err)
	}
	var sawBekasi bool
	for i, r := range regencies {
		if r.Level != domain.LevelRegency || r.ParentCode != "32" {
			t.Fatalf("unexpected child %+v", r)
		}
		if i > 0 && regencies[i-1].Name > r.Name {
			t.Fatalf("children not ordered by name: %q before %q", regencies[i-1].Name, r.Name)
		}
		if r.Code == "32.16" && r.RegencyKind == domain.RegencyKindKabupaten {
			sawBekasi = true
		}
	}
	if !sawBekasi {
		t.Fatal("Kabupaten Bekasi 32.16 missing from children of 32")
	}
	if none, err := repo.Children(ctx, "32.16.09"); err != nil || len(none) != 0 {
		t.Fatalf("children of a district: %v %v", none, err)
	}

	got, err := repo.Search(ctx, "cikarang", domain.LevelDistrict, 50)
	if err != nil {
		t.Fatalf("search cikarang: %v", err)
	}
	var found bool
	for _, r := range got {
		if r.Code == "32.16.09" {
			found = r.Name == "Cikarang Utara" && r.RegencyName == "Kabupaten Bekasi" && r.ProvinceName == "Jawa Barat"
		}
	}
	if !found {
		t.Fatalf("Cikarang Utara with ancestors not in %+v", got)
	}

	// Prefix matches come before contains-only matches.
	got, err = repo.Search(ctx, "baru", domain.LevelDistrict, 50)
	if err != nil {
		t.Fatalf("search baru: %v", err)
	}
	seenContains := false
	for _, r := range got {
		prefix := len(r.NameNormalized) >= 4 && r.NameNormalized[:4] == "baru"
		if !prefix {
			seenContains = true
		} else if seenContains {
			t.Fatalf("prefix match %q after a contains match", r.Name)
		}
	}

	got, err = repo.Search(ctx, "kota baru", domain.LevelDistrict, 20)
	if err != nil {
		t.Fatalf("search kota baru: %v", err)
	}
	codes := map[string]bool{}
	for _, r := range got {
		codes[r.Code] = true
	}
	for _, want := range []string{"15.71.07", "32.15.25", "53.08.13"} {
		if !codes[want] {
			t.Fatalf("Kota Baru %s missing from %v", want, codes)
		}
	}

	regency, found2, err := repo.FindByCode(ctx, "32.16")
	if err != nil || !found2 || regency.Level != domain.LevelRegency || regency.ProvinceName != "Jawa Barat" || regency.RegencyName != "" {
		t.Fatalf("find 32.16: %+v %v %v", regency, found2, err)
	}
	if _, found2, err := repo.FindByCode(ctx, "99.99.99"); err != nil || found2 {
		t.Fatalf("find unknown: %v %v", found2, err)
	}

	districts, err := repo.ActiveDistrictCodes(ctx, []string{"32.16.09", "32.16", "32", "99.99.99", "15.71.07"})
	if err != nil {
		t.Fatalf("active district codes: %v", err)
	}
	slices.Sort(districts)
	if !slices.Equal(districts, []string{"15.71.07", "32.16.09"}) {
		t.Fatalf("active district codes = %v, want only the two districts", districts)
	}

	all, err := repo.ActiveRegions(ctx)
	if err != nil {
		t.Fatalf("active regions: %v", err)
	}
	if len(all) < 7700 {
		t.Fatalf("active regions = %d", len(all))
	}
}
