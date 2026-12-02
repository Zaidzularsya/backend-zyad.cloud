package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/region/domain"
)

// fakeAreaStore keeps one organization's codes in memory and records audits the way the
// repository writes them (before/after inside the replace).
type fakeAreaStore struct {
	codes  []string
	audits []fakeAudit
}

type fakeAudit struct {
	actor         string
	before, after []string
}

func (f *fakeAreaStore) List(_ context.Context, _ coretenant.Context) ([]RegionWithAncestors, error) {
	out := make([]RegionWithAncestors, 0, len(f.codes))
	for _, c := range f.codes {
		out = append(out, district(c))
	}
	return out, nil
}

func (f *fakeAreaStore) Replace(ctx context.Context, _ coretenant.Context, in domain.ServiceAreaReplace) error {
	if err := in.Allow(ctx, slices.Clone(f.codes)); err != nil {
		return err
	}
	f.audits = append(f.audits, fakeAudit{actor: in.ActorUserID, before: slices.Clone(f.codes), after: slices.Clone(in.Codes)})
	f.codes = slices.Clone(in.Codes)
	return nil
}

type fakeDistricts struct{ batches [][]string }

// ValidateDistricts accepts any NN.NN.NN code except those starting with 99 (inactive) and
// reports the first rejected code, like RegionService.ValidateDistricts.
func (f *fakeDistricts) ValidateDistricts(_ context.Context, codes []string) error {
	f.batches = append(f.batches, slices.Clone(codes))
	for _, code := range codes {
		if !districtCodePattern.MatchString(code) || code[:2] == "99" {
			return &domain.InvalidRegionCodeError{Code: code}
		}
	}
	return nil
}

type fakeLimits struct {
	limit *int64
	key   string
}

func (f *fakeLimits) Limit(_ context.Context, _ string, key string) (*int64, error) {
	f.key = key
	return f.limit, nil
}

func district(code string) RegionWithAncestors {
	return RegionWithAncestors{Region: domain.Region{Code: code, Level: domain.LevelDistrict, Name: "D " + code, Active: true}}
}

func districtCodes(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("32.16.%02d", i+1)
	}
	return out
}

func ptr(n int64) *int64 { return &n }

func areaTenant(t *testing.T) coretenant.Context {
	t.Helper()
	tc, err := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
		OrganizationID: "0b6c3f0e-7a4e-4f3a-9a51-1f2d3c4b5a69", OrganizationSlug: "isp",
		OrganizationType: coretenant.OrganizationTypeCustomer, OrganizationStatus: coretenant.OrganizationStatusActive,
		ResolutionSource: coretenant.ResolutionSourceInternal, DataPlacement: coretenant.DataPlacementShared,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tc
}

func newAreaService(current []string, limit *int64) (*ServiceAreaService, *fakeAreaStore, *fakeLimits) {
	svc, store, limits, _ := newAreaServiceWithDistricts(current, limit)
	return svc, store, limits
}

func newAreaServiceWithDistricts(current []string, limit *int64) (*ServiceAreaService, *fakeAreaStore, *fakeLimits, *fakeDistricts) {
	store := &fakeAreaStore{codes: current}
	limits := &fakeLimits{limit: limit}
	districts := &fakeDistricts{}
	return NewServiceAreaService(store, districts, limits), store, limits, districts
}

func requireLimitExceeded(t *testing.T, err error, limit int64) {
	t.Helper()
	var exceeded *domain.ServiceAreaLimitExceededError
	if !errors.As(err, &exceeded) || exceeded.Limit != limit {
		t.Fatalf("err = %v, want ServiceAreaLimitExceededError{%d}", err, limit)
	}
}

func TestReplaceRejectsMoreThanLimit(t *testing.T) {
	svc, store, limits := newAreaService(nil, ptr(10))
	_, err := svc.Replace(context.Background(), areaTenant(t), "user-1", districtCodes(11))
	requireLimitExceeded(t, err, 10)
	if len(store.codes) != 0 || len(store.audits) != 0 {
		t.Fatalf("store changed: %v %v", store.codes, store.audits)
	}
	if limits.key != domain.FeatureMaxServiceAreas {
		t.Fatalf("limit key = %q", limits.key)
	}

	view, err := svc.Replace(context.Background(), areaTenant(t), "user-1", districtCodes(10))
	if err != nil || view.Used != 10 || view.OverLimit || *view.Limit != 10 {
		t.Fatalf("10 of 10: %+v %v", view, err)
	}
}

// Review Focus #3: a grant expired (limit back to 10) while the tenant holds 12.
func TestReplaceAllowsShrinkWhenOverLimit(t *testing.T) {
	svc, store, _ := newAreaService(districtCodes(12), ptr(10))
	view, err := svc.Replace(context.Background(), areaTenant(t), "user-1", districtCodes(11))
	if err != nil {
		t.Fatalf("shrink 12→11: %v", err)
	}
	if view.Used != 11 || !view.OverLimit || *view.Limit != 10 || len(store.codes) != 11 {
		t.Fatalf("view = %+v", view)
	}

	// Swapping one district keeps the count and is allowed.
	swap := append(districtCodes(10), "32.17.01")
	if _, err := svc.Replace(context.Background(), areaTenant(t), "user-1", swap); err != nil {
		t.Fatalf("swap at 11: %v", err)
	}
}

func TestReplaceRejectsGrowWhenOverLimit(t *testing.T) {
	svc, store, _ := newAreaService(districtCodes(12), ptr(10))
	_, err := svc.Replace(context.Background(), areaTenant(t), "user-1", districtCodes(13))
	requireLimitExceeded(t, err, 10)
	if len(store.codes) != 12 {
		t.Fatalf("store changed: %d codes", len(store.codes))
	}
}

func TestReplaceRejectsNonDistrictCode(t *testing.T) {
	for _, bad := range []string{"32", "32.16", "99.01.01", "not-a-code"} {
		svc, store, _ := newAreaService(nil, ptr(10))
		_, err := svc.Replace(context.Background(), areaTenant(t), "user-1", []string{"32.16.09", bad})
		var invalid *domain.InvalidRegionCodeError
		if !errors.Is(err, domain.ErrRegionNotDistrict) || !errors.As(err, &invalid) || invalid.Code != bad {
			t.Fatalf("%q: err = %v, want InvalidRegionCodeError", bad, err)
		}
		if len(store.audits) != 0 {
			t.Fatalf("%q: replace reached the store", bad)
		}
	}
}

func TestReplaceDeduplicates(t *testing.T) {
	svc, store, _ := newAreaService(nil, ptr(2))
	// 3 entries but 2 distinct codes: within the limit of 2.
	view, err := svc.Replace(context.Background(), areaTenant(t), "user-1", []string{"32.16.09", " 32.16.09 ", "32.16.04"})
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	if !slices.Equal(store.codes, []string{"32.16.09", "32.16.04"}) || view.Used != 2 {
		t.Fatalf("codes = %v, view = %+v", store.codes, view)
	}
}

func TestReplaceWritesAudit(t *testing.T) {
	svc, store, _ := newAreaService([]string{"32.16.01"}, nil)
	view, err := svc.Replace(context.Background(), areaTenant(t), "user-7", []string{"32.16.09"})
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	if len(store.audits) != 1 {
		t.Fatalf("audits = %+v", store.audits)
	}
	a := store.audits[0]
	if a.actor != "user-7" || !slices.Equal(a.before, []string{"32.16.01"}) || !slices.Equal(a.after, []string{"32.16.09"}) {
		t.Fatalf("audit = %+v", a)
	}
	if view.Limit != nil || view.OverLimit {
		t.Fatalf("unlimited view = %+v", view)
	}
}

func TestListReportsOverLimit(t *testing.T) {
	svc, _, _ := newAreaService(districtCodes(12), ptr(10))
	view, err := svc.List(context.Background(), areaTenant(t))
	if err != nil || view.Used != 12 || !view.OverLimit || len(view.Items) != 12 {
		t.Fatalf("view = %+v, %v", view, err)
	}
	empty, _, _ := newAreaService(nil, ptr(10))
	view, err = empty.List(context.Background(), areaTenant(t))
	if err != nil || view.Items == nil || view.Used != 0 || view.OverLimit {
		t.Fatalf("empty view = %+v, %v", view, err)
	}
}

// A body of up to 1000 codes over the limit is rejected before any code is validated.
func TestReplaceChecksLimitBeforeValidatingCodes(t *testing.T) {
	svc, store, _, districts := newAreaServiceWithDistricts(nil, ptr(10))
	codes := append(districtCodes(10), "99.01.01")
	_, err := svc.Replace(context.Background(), areaTenant(t), "user-1", codes)
	requireLimitExceeded(t, err, 10)
	if len(districts.batches) != 0 {
		t.Fatalf("codes validated before the limit check: %v", districts.batches)
	}
	if len(store.audits) != 0 {
		t.Fatalf("replace reached the store")
	}
}

func TestReplaceValidatesCodesInOneBatch(t *testing.T) {
	svc, _, _, districts := newAreaServiceWithDistricts(districtCodes(12), ptr(10))
	// Over the limit but not growing (12 -> 12 swap): validated once, all codes together.
	swap := append(districtCodes(11), "32.17.01")
	if _, err := svc.Replace(context.Background(), areaTenant(t), "user-1", swap); err != nil {
		t.Fatalf("swap: %v", err)
	}
	if len(districts.batches) != 1 || !slices.Equal(districts.batches[0], swap) {
		t.Fatalf("batches = %v, want one batch of %d codes", districts.batches, len(swap))
	}
}
