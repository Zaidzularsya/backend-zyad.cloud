package app

import (
	"context"
	"errors"
	"testing"

	regiondomain "zyad.cloud/internal/modules/region/domain"
	regionservice "zyad.cloud/internal/modules/region/service"
)

type fakeDistricts struct {
	r   regionservice.RegionWithAncestors
	err error
}

func (f fakeDistricts) ValidateDistrict(context.Context, string) (regionservice.RegionWithAncestors, error) {
	return f.r, f.err
}

func TestSocialRegionNamer(t *testing.T) {
	ok := regionservice.RegionWithAncestors{Region: regiondomain.Region{Code: "11.01.01", Name: "Bakongan"}, RegencyName: "Aceh Selatan"}
	got, err := socialRegionNamer{svc: fakeDistricts{r: ok}}.Describe(context.Background(), "11.01.01")
	if err != nil || got == nil || got.Code != "11.01.01" || got.DistrictName != "Bakongan" || got.RegencyName != "Aceh Selatan" {
		t.Fatalf("describe = %+v %v", got, err)
	}
	got, err = socialRegionNamer{svc: fakeDistricts{err: regiondomain.ErrRegionNotDistrict}}.Describe(context.Background(), "x")
	if err != nil || got != nil {
		t.Fatalf("non-district = %+v %v, want nil,nil", got, err)
	}
	boom := errors.New("db")
	if _, err = (socialRegionNamer{svc: fakeDistricts{err: boom}}).Describe(context.Background(), "x"); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}
