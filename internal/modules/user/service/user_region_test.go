package service

import (
	"context"
	"errors"
	"net/http"
	"testing"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/modules/user/dto"
)

type fakeRegionValidator struct {
	refs map[string]RegionRef
	err  error
}

func (f *fakeRegionValidator) ValidateDistrict(_ context.Context, code string) (RegionRef, error) {
	if f.err != nil {
		return RegionRef{}, f.err
	}
	ref, ok := f.refs[code]
	if !ok {
		return RegionRef{}, ErrRegionNotDistrict
	}
	return ref, nil
}

func newRegionService(repo *fakeUserListRepository) *UserService {
	svc := NewUserService(repo)
	svc.SetRegionValidator(&fakeRegionValidator{refs: map[string]RegionRef{
		"32.16.04": {Code: "32.16.04", DistrictName: "Tambun Selatan", RegencyName: "Bekasi", ProvinceName: "Jawa Barat"},
	}})
	return svc
}

func TestSetRegionValidatesDistrict(t *testing.T) {
	repo := &fakeUserListRepository{}
	svc := newRegionService(repo)

	for _, code := range []string{"32.16", "32", "99.99.99", "", "../x"} {
		_, err := svc.SetSelfRegion(context.Background(), "5b0f3b6e-8f8a-4a43-9d6a-0a8f0e2c1b11", dto.SetRegionRequest{RegionCode: code, Source: "manual"})
		var appErr *coreerrors.AppError
		if !errors.As(err, &appErr) || appErr.Code != "REGION_INVALID" || appErr.Status != http.StatusUnprocessableEntity {
			t.Fatalf("code %q: err = %#v, want 422 REGION_INVALID", code, err)
		}
	}
	if repo.regionSetCalls != 0 {
		t.Fatalf("repository must not be written for invalid codes, calls = %d", repo.regionSetCalls)
	}
}

func TestSetRegionValidatorFailureIsNotInvalid(t *testing.T) {
	repo := &fakeUserListRepository{}
	svc := NewUserService(repo)
	svc.SetRegionValidator(&fakeRegionValidator{err: errors.New("db down")})

	_, err := svc.SetSelfRegion(context.Background(), "5b0f3b6e-8f8a-4a43-9d6a-0a8f0e2c1b11", dto.SetRegionRequest{RegionCode: "32.16.04", Source: "gps"})
	var appErr *coreerrors.AppError
	if !errors.As(err, &appErr) || appErr.Status != http.StatusInternalServerError {
		t.Fatalf("err = %#v, want 500", err)
	}
}

func TestSetRegionAcceptsGpsAndManual(t *testing.T) {
	for _, source := range []string{"gps", "manual"} {
		repo := &fakeUserListRepository{}
		svc := newRegionService(repo)
		got, err := svc.SetSelfRegion(context.Background(), "5b0f3b6e-8f8a-4a43-9d6a-0a8f0e2c1b11", dto.SetRegionRequest{RegionCode: " 32.16.04 ", Source: source})
		if err != nil {
			t.Fatalf("%s: SetSelfRegion() error = %v", source, err)
		}
		if got.Code != "32.16.04" || got.DistrictName != "Tambun Selatan" || got.RegencyName != "Bekasi" || got.ProvinceName != "Jawa Barat" || got.Source != source {
			t.Fatalf("%s: response = %#v", source, got)
		}
		if repo.regionSetCode != "32.16.04" || repo.regionSetSource != source {
			t.Fatalf("%s: stored = %q/%q", source, repo.regionSetCode, repo.regionSetSource)
		}
	}
}

func TestSetRegionRejectsUnknownSource(t *testing.T) {
	repo := &fakeUserListRepository{}
	svc := newRegionService(repo)
	for _, source := range []string{"", "GPS", "auto", "wifi"} {
		_, err := svc.SetSelfRegion(context.Background(), "5b0f3b6e-8f8a-4a43-9d6a-0a8f0e2c1b11", dto.SetRegionRequest{RegionCode: "32.16.04", Source: source})
		var appErr *coreerrors.AppError
		if !errors.As(err, &appErr) || appErr.Code != "VALIDATION_ERROR" || appErr.Status != http.StatusUnprocessableEntity {
			t.Fatalf("source %q: err = %#v, want 422 VALIDATION_ERROR", source, err)
		}
	}
	if repo.regionSetCalls != 0 {
		t.Fatalf("repository must not be written, calls = %d", repo.regionSetCalls)
	}
}

func TestClearRegion(t *testing.T) {
	repo := &fakeUserListRepository{}
	svc := newRegionService(repo)
	if err := svc.ClearSelfRegion(context.Background(), "5b0f3b6e-8f8a-4a43-9d6a-0a8f0e2c1b11"); err != nil {
		t.Fatalf("ClearSelfRegion() error = %v", err)
	}
	if repo.regionClearCalls != 1 {
		t.Fatalf("clear calls = %d", repo.regionClearCalls)
	}
}

func TestGetMeIncludesRegion(t *testing.T) {
	repo := &fakeUserListRepository{detail: UserDetailRecord{
		UserListRecord: UserListRecord{ID: "5b0f3b6e-8f8a-4a43-9d6a-0a8f0e2c1b11"},
		Region:         &UserRegionRecord{Code: "32.16.04", DistrictName: "Tambun Selatan", RegencyName: "Bekasi", ProvinceName: "Jawa Barat", Source: "gps"},
	}}
	svc := newRegionService(repo)
	me, err := svc.GetMe(context.Background(), "5b0f3b6e-8f8a-4a43-9d6a-0a8f0e2c1b11", "")
	if err != nil {
		t.Fatalf("GetMe() error = %v", err)
	}
	if me.Region == nil || me.Region.Code != "32.16.04" || me.Region.DistrictName != "Tambun Selatan" || me.Region.Source != "gps" {
		t.Fatalf("region = %#v", me.Region)
	}

	repo.detail.Region = nil
	me, err = svc.GetMe(context.Background(), "5b0f3b6e-8f8a-4a43-9d6a-0a8f0e2c1b11", "")
	if err != nil || me.Region != nil {
		t.Fatalf("unset region: me.Region = %#v err = %v", me.Region, err)
	}
}
