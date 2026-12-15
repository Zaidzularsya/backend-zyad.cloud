package service

import (
	"context"
	"errors"
	"net/http"
	"strings"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/modules/user/dto"
)

// Region sources: how the user's district was chosen. Never a coordinate.
const (
	RegionSourceGPS    = "gps"
	RegionSourceManual = "manual"
)

// ErrRegionNotDistrict is returned by a RegionValidator for a code that is unknown, not a
// district, or inactive. The composition-root adapter translates the region module's error to it.
var ErrRegionNotDistrict = errors.New("region code is not an active district")

// RegionRef is a district with its regency and province names.
type RegionRef struct {
	Code         string
	DistrictName string
	RegencyName  string
	ProvinceName string
}

// RegionValidator is implemented by an adapter over the region module (internal/app).
type RegionValidator interface {
	ValidateDistrict(ctx context.Context, code string) (RegionRef, error)
}

// UserRegionRecord is the user's stored district joined with its names.
type UserRegionRecord struct {
	Code         string
	DistrictName string
	RegencyName  string
	ProvinceName string
	Source       string
}

func (s *UserService) SetRegionValidator(v RegionValidator) { s.regions = v }

// SetSelfRegion stores the caller's own district. The user can change it at any time.
func (s *UserService) SetSelfRegion(ctx context.Context, userID string, req dto.SetRegionRequest) (dto.UserRegion, error) {
	userID = strings.TrimSpace(userID)
	if !validUUID(userID) {
		return dto.UserRegion{}, coreerrors.New("USER_NOT_FOUND", "user not found", http.StatusNotFound)
	}
	source := strings.TrimSpace(req.Source)
	if source != RegionSourceGPS && source != RegionSourceManual {
		return dto.UserRegion{}, coreerrors.New("VALIDATION_ERROR", "source must be gps or manual", http.StatusUnprocessableEntity)
	}
	if s.regions == nil {
		return dto.UserRegion{}, coreerrors.New("INTERNAL_ERROR", "internal server error", http.StatusInternalServerError)
	}
	ref, err := s.regions.ValidateDistrict(ctx, strings.TrimSpace(req.RegionCode))
	if errors.Is(err, ErrRegionNotDistrict) {
		return dto.UserRegion{}, coreerrors.New("REGION_INVALID", "Kode wilayah harus kecamatan yang aktif.", http.StatusUnprocessableEntity)
	}
	if err != nil {
		return dto.UserRegion{}, coreerrors.Wrap("USER_REGION_FAILED", "failed to validate region", http.StatusInternalServerError, err)
	}
	if err := s.repo.SetUserRegion(ctx, userID, ref.Code, source); err != nil {
		return dto.UserRegion{}, coreerrors.Wrap("USER_REGION_FAILED", "failed to save region", http.StatusInternalServerError, err)
	}
	return dto.UserRegion{
		Code:         ref.Code,
		DistrictName: ref.DistrictName,
		RegencyName:  ref.RegencyName,
		ProvinceName: ref.ProvinceName,
		Source:       source,
	}, nil
}

// ClearSelfRegion removes the caller's district (idempotent).
func (s *UserService) ClearSelfRegion(ctx context.Context, userID string) error {
	userID = strings.TrimSpace(userID)
	if !validUUID(userID) {
		return coreerrors.New("USER_NOT_FOUND", "user not found", http.StatusNotFound)
	}
	if err := s.repo.ClearUserRegion(ctx, userID); err != nil {
		return coreerrors.Wrap("USER_REGION_FAILED", "failed to clear region", http.StatusInternalServerError, err)
	}
	return nil
}

func userRegionResponse(r *UserRegionRecord) *dto.UserRegion {
	if r == nil {
		return nil
	}
	return &dto.UserRegion{
		Code:         r.Code,
		DistrictName: r.DistrictName,
		RegencyName:  r.RegencyName,
		ProvinceName: r.ProvinceName,
		Source:       r.Source,
	}
}
