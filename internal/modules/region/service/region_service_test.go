package service

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"

	"zyad.cloud/internal/modules/region/domain"
)

// fakeRepo holds a tiny region tree; Search mimics the SQL ordering (prefix first, then name).
type fakeRepo struct {
	regions     []domain.Region
	activeLoads int
	// districtBatches counts ActiveDistrictCodes calls.
	districtBatches int
}

func (f *fakeRepo) byCode(code string) (domain.Region, bool) {
	for _, r := range f.regions {
		if r.Code == code {
			return r, true
		}
	}
	return domain.Region{}, false
}

func (f *fakeRepo) withAncestors(r domain.Region) domain.RegionWithAncestors {
	out := domain.RegionWithAncestors{Region: r}
	parent, ok := f.byCode(r.ParentCode)
	if !ok {
		return out
	}
	switch r.Level {
	case domain.LevelDistrict:
		out.RegencyName = parent.Name
		if grand, ok := f.byCode(parent.ParentCode); ok {
			out.ProvinceName = grand.Name
		}
	case domain.LevelRegency:
		out.ProvinceName = parent.Name
	}
	return out
}

func (f *fakeRepo) Children(_ context.Context, parentCode string) ([]domain.Region, error) {
	var out []domain.Region
	for _, r := range f.regions {
		if r.Active && r.ParentCode == parentCode {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeRepo) Search(_ context.Context, query string, level domain.Level, limit int) ([]domain.RegionWithAncestors, error) {
	var out []domain.RegionWithAncestors
	for _, r := range f.regions {
		if r.Active && r.Level == level && strings.Contains(r.NameNormalized, query) {
			out = append(out, f.withAncestors(r))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := strings.HasPrefix(out[i].NameNormalized, query), strings.HasPrefix(out[j].NameNormalized, query)
		if pi != pj {
			return pi
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeRepo) FindByCode(_ context.Context, code string) (domain.RegionWithAncestors, bool, error) {
	r, ok := f.byCode(code)
	if !ok {
		return domain.RegionWithAncestors{}, false, nil
	}
	return f.withAncestors(r), true, nil
}

func (f *fakeRepo) ActiveDistrictCodes(_ context.Context, codes []string) ([]string, error) {
	f.districtBatches++
	var out []string
	for _, c := range codes {
		if r, ok := f.byCode(c); ok && r.Active && r.Level == domain.LevelDistrict {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakeRepo) ActiveRegions(_ context.Context) ([]domain.Region, error) {
	f.activeLoads++
	var out []domain.Region
	for _, r := range f.regions {
		if r.Active {
			out = append(out, r)
		}
	}
	return out, nil
}

func region(code, parent string, level domain.Level, name, kind string) domain.Region {
	return domain.Region{
		Code: code, ParentCode: parent, Level: level, Name: name,
		NameNormalized: domain.Normalize(level, name), RegencyKind: kind, Active: true,
	}
}

// Real codes from the Kepmendagri 2025 seed.
func seedRegions() []domain.Region {
	return []domain.Region{
		region("32", "", domain.LevelProvince, "Jawa Barat", ""),
		region("15", "", domain.LevelProvince, "Jambi", ""),
		region("53", "", domain.LevelProvince, "Nusa Tenggara Timur", ""),
		region("36", "", domain.LevelProvince, "Banten", ""),
		region("32.16", "32", domain.LevelRegency, "Kabupaten Bekasi", domain.RegencyKindKabupaten),
		region("32.75", "32", domain.LevelRegency, "Kota Bekasi", domain.RegencyKindKota),
		region("32.15", "32", domain.LevelRegency, "Kabupaten Karawang", domain.RegencyKindKabupaten),
		region("15.71", "15", domain.LevelRegency, "Kota Jambi", domain.RegencyKindKota),
		region("53.08", "53", domain.LevelRegency, "Kabupaten Ende", domain.RegencyKindKabupaten),
		region("36.74", "36", domain.LevelRegency, "Kota Tangerang Selatan", domain.RegencyKindKota),
		region("32.16.09", "32.16", domain.LevelDistrict, "Cikarang Utara", ""),
		region("32.16.10", "32.16", domain.LevelDistrict, "Cikarang Barat", ""),
		region("32.16.18", "32.16", domain.LevelDistrict, "Setu", ""),
		region("36.74.07", "36.74", domain.LevelDistrict, "Setu", ""),
		region("32.75.01", "32.75", domain.LevelDistrict, "Bekasi Timur", ""),
		region("15.71.07", "15.71", domain.LevelDistrict, "Kota Baru", ""),
		region("32.15.25", "32.15", domain.LevelDistrict, "Kota Baru", ""),
		region("53.08.13", "53.08", domain.LevelDistrict, "Kota Baru", ""),
		region("32.15.01", "32.15", domain.LevelDistrict, "Karawang Barat", ""),
	}
}

func newTestService(extra ...domain.Region) (*RegionService, *fakeRepo) {
	repo := &fakeRepo{regions: append(seedRegions(), extra...)}
	return NewRegionService(repo), repo
}

func codes(cands []ResolveCandidate) []string {
	out := make([]string, len(cands))
	for i, c := range cands {
		out[i] = c.Code
	}
	return out
}

func TestResolveEnglishProvinceAndRegency(t *testing.T) {
	svc, _ := newTestService()
	res, err := svc.Resolve(context.Background(), ResolveInput{Province: "West Java", Regency: "Bekasi Regency", District: "Cikarang Utara"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != ResolveStatusMatched || len(res.Candidates) != 1 || res.Candidates[0].Code != "32.16.09" {
		t.Fatalf("got %+v", res)
	}
	c := res.Candidates[0]
	if c.Score != 1 || c.RegencyName != "Kabupaten Bekasi" || c.ProvinceName != "Jawa Barat" {
		t.Fatalf("candidate %+v", c)
	}
}

func TestResolveRegencyHintNarrowsDuplicateDistrictNames(t *testing.T) {
	svc, _ := newTestService()
	res, err := svc.Resolve(context.Background(), ResolveInput{Regency: "Kabupaten Bekasi", District: "Kec. Setu"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != ResolveStatusMatched || res.Candidates[0].Code != "32.16.18" {
		t.Fatalf("got %+v", res)
	}
}

func TestResolveIgnoresUnknownProvinceHint(t *testing.T) {
	svc, _ := newTestService()
	res, err := svc.Resolve(context.Background(), ResolveInput{Province: "Planet X", District: "Cikarang Utara"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != ResolveStatusMatched || res.Candidates[0].Code != "32.16.09" {
		t.Fatalf("unique name: got %+v", res)
	}

	res, err = svc.Resolve(context.Background(), ResolveInput{Province: "Planet X", District: "Setu"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != ResolveStatusAmbiguous || strings.Join(codes(res.Candidates), ",") != "32.16.18,36.74.07" {
		t.Fatalf("non-unique name: got %+v", res)
	}
}

func TestResolveKeepsKotaPrefixedDistrict(t *testing.T) {
	svc, _ := newTestService()
	res, err := svc.Resolve(context.Background(), ResolveInput{Province: "Jawa Barat", Regency: "Karawang", District: "Kota Baru"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != ResolveStatusMatched || res.Candidates[0].Code != "32.15.25" {
		t.Fatalf("got %+v", res)
	}
}

func TestResolveFuzzyWithinRegency(t *testing.T) {
	svc, _ := newTestService()
	res, err := svc.Resolve(context.Background(), ResolveInput{Regency: "Kabupaten Bekasi", District: "Cikarang Utra"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != ResolveStatusMatched || res.Candidates[0].Code != "32.16.09" {
		t.Fatalf("got %+v", res)
	}
	if s := res.Candidates[0].Score; s <= 0 || s >= 1 {
		t.Fatalf("fuzzy score = %v, want in (0,1)", s)
	}

	// Distance 2 is allowed inside a recognized regency.
	res, err = svc.Resolve(context.Background(), ResolveInput{Regency: "Bekasi Regency", District: "Cikarng Utra"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != ResolveStatusMatched || res.Candidates[0].Code != "32.16.09" {
		t.Fatalf("distance 2: got %+v", res)
	}
}

func TestResolveNoScopeFuzzyOnlyDistanceOne(t *testing.T) {
	svc, _ := newTestService()
	res, err := svc.Resolve(context.Background(), ResolveInput{District: "Cikarang Utra"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != ResolveStatusMatched || res.Candidates[0].Code != "32.16.09" {
		t.Fatalf("distance 1 without scope: got %+v", res)
	}

	res, err = svc.Resolve(context.Background(), ResolveInput{District: "Cikarng Utra"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != ResolveStatusNotFound || len(res.Candidates) != 0 {
		t.Fatalf("distance 2 without scope: got %+v", res)
	}
}

func TestResolveNotFound(t *testing.T) {
	svc, _ := newTestService()
	for _, in := range []ResolveInput{
		{District: "Tidak Ada Sama Sekali"},
		{District: "🙂"},
		{District: "\xff\x00"},
		{Province: "Jawa Barat", Regency: "Bekasi", District: "Kota Baru"},
	} {
		res, err := svc.Resolve(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != ResolveStatusNotFound || res.Candidates == nil || len(res.Candidates) != 0 {
			t.Fatalf("%+v: got %+v", in, res)
		}
	}
}

func TestResolveCapsCandidatesAtFive(t *testing.T) {
	var extra []domain.Region
	for i, code := range []string{"33.01", "33.02", "33.03", "33.04", "33.05", "33.06", "33.07"} {
		extra = append(extra,
			region(code, "33", domain.LevelRegency, "Kabupaten X"+string(rune('a'+i)), domain.RegencyKindKabupaten),
			region(code+".01", code, domain.LevelDistrict, "Karanganyar", ""))
	}
	extra = append(extra, region("33", "", domain.LevelProvince, "Jawa Tengah", ""))
	svc, _ := newTestService(extra...)
	res, err := svc.Resolve(context.Background(), ResolveInput{District: "Karanganyar"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != ResolveStatusAmbiguous || len(res.Candidates) != MaxResolveCandidates || MaxResolveCandidates != 5 {
		t.Fatalf("got %d candidates, status %s", len(res.Candidates), res.Status)
	}
}

func TestResolveCachesRegionIndex(t *testing.T) {
	svc, repo := newTestService()
	for range 3 {
		if _, err := svc.Resolve(context.Background(), ResolveInput{District: "Setu"}); err != nil {
			t.Fatal(err)
		}
	}
	if repo.activeLoads != 1 {
		t.Fatalf("index loaded %d times, want 1", repo.activeLoads)
	}
}

func TestSearchPrefixBeforeContains(t *testing.T) {
	svc, _ := newTestService(region("32.16.30", "32.16", domain.LevelDistrict, "Barat Cikarang", ""))
	got, err := svc.Search(context.Background(), "Cikarang", domain.LevelDistrict, 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range got {
		names = append(names, r.Name)
	}
	if strings.Join(names, "|") != "Cikarang Barat|Cikarang Utara|Barat Cikarang" {
		t.Fatalf("order = %v", names)
	}
	if got[0].RegencyName != "Kabupaten Bekasi" || got[0].ProvinceName != "Jawa Barat" {
		t.Fatalf("ancestors = %+v", got[0])
	}
}

func TestSearchKeepsKotaPrefixedDistrict(t *testing.T) {
	svc, _ := newTestService()
	got, err := svc.Search(context.Background(), "Kota Baru", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d results, want 3 Kota Baru districts", len(got))
	}
}

func TestSearchEmptyAfterNormalizationAndLimitClamp(t *testing.T) {
	svc, _ := newTestService()
	got, err := svc.Search(context.Background(), "🙂🙂🙂", domain.LevelDistrict, 20)
	if err != nil || len(got) != 0 || got == nil {
		t.Fatalf("emoji query: %v %v", got, err)
	}
	if n := clampLimit(0); n != 20 {
		t.Fatalf("default limit %d", n)
	}
	if n := clampLimit(500); n != 50 {
		t.Fatalf("max limit %d", n)
	}
}

func TestChildrenProvincesWhenParentEmpty(t *testing.T) {
	svc, _ := newTestService()
	got, err := svc.Children(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range got {
		if r.Level != domain.LevelProvince {
			t.Fatalf("non-province %+v", r)
		}
	}
	if len(got) != 4 {
		t.Fatalf("got %d provinces", len(got))
	}
}

func TestValidateDistrictRejectsRegencyAndInactive(t *testing.T) {
	inactive := region("32.16.99", "32.16", domain.LevelDistrict, "Lama", "")
	inactive.Active = false
	svc, _ := newTestService(inactive)

	got, err := svc.ValidateDistrict(context.Background(), "32.16.09")
	if err != nil || got.Name != "Cikarang Utara" || got.RegencyName != "Kabupaten Bekasi" {
		t.Fatalf("valid district: %+v %v", got, err)
	}
	for _, code := range []string{"32", "32.16", "32.16.99", "99.99.99", "", "32.16.09.2001", "\xff", strings.Repeat("1", 200)} {
		if _, err := svc.ValidateDistrict(context.Background(), code); !errors.Is(err, domain.ErrRegionNotDistrict) {
			t.Errorf("ValidateDistrict(%q) err = %v, want ErrRegionNotDistrict", code, err)
		}
	}
}

func TestValidateDistrictsUsesOneQueryAndReportsFirstInvalid(t *testing.T) {
	inactive := region("32.16.99", "32.16", domain.LevelDistrict, "Lama", "")
	inactive.Active = false
	svc, repo := newTestService(inactive)

	if err := svc.ValidateDistricts(context.Background(), []string{"32.16.09", "32.16.18"}); err != nil {
		t.Fatalf("valid districts: %v", err)
	}
	if repo.districtBatches != 1 {
		t.Fatalf("repository queried %d times, want 1", repo.districtBatches)
	}
	for _, tc := range []struct {
		codes []string
		bad   string
	}{
		{[]string{"32.16.09", "32.16", "32.16.99"}, "32.16"},
		{[]string{"32.16.09", "32.16.99"}, "32.16.99"},
		{[]string{"99.99.99", "32.16.09"}, "99.99.99"},
		{[]string{"32.16.09", "\xff"}, "\xff"},
	} {
		err := svc.ValidateDistricts(context.Background(), tc.codes)
		var invalid *domain.InvalidRegionCodeError
		if !errors.Is(err, domain.ErrRegionNotDistrict) || !errors.As(err, &invalid) || invalid.Code != tc.bad {
			t.Errorf("%v: err = %v, want InvalidRegionCodeError{%q}", tc.codes, err, tc.bad)
		}
	}
	// Malformed codes are rejected before touching the database.
	before := repo.districtBatches
	_ = svc.ValidateDistricts(context.Background(), []string{"not-a-code"})
	if repo.districtBatches != before {
		t.Fatal("malformed code reached the repository")
	}
	if err := svc.ValidateDistricts(context.Background(), nil); err != nil {
		t.Fatalf("empty list: %v", err)
	}
}
