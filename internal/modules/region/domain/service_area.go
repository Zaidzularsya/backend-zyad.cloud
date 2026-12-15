package domain

import (
	"context"
	"fmt"
)

// FeatureMaxServiceAreas is the entitlement key capping an organization's service area.
// With no entitlement row the organization module applies a default cap of 10.
const FeatureMaxServiceAreas = "social.max_service_areas"

// ServiceAreaReplace is one replace of an organization's service area. Allow runs inside the
// write transaction, after the organization's lock, with the codes currently stored; a non-nil
// error aborts the replace.
type ServiceAreaReplace struct {
	Codes       []string
	ActorUserID string
	Allow       func(ctx context.Context, current []string) error
}

// InvalidRegionCodeError names the submitted code that is not an active district.
// It unwraps to ErrRegionNotDistrict (422 REGION_INVALID).
type InvalidRegionCodeError struct {
	Code string
}

func (e *InvalidRegionCodeError) Error() string {
	return fmt.Sprintf("region %q is not an active district", e.Code)
}

func (e *InvalidRegionCodeError) Unwrap() error { return ErrRegionNotDistrict }

// ServiceAreaLimitExceededError: the replace would grow the service area past Limit
// (422 SERVICE_AREA_LIMIT_EXCEEDED).
type ServiceAreaLimitExceededError struct {
	Limit int64
}

func (e *ServiceAreaLimitExceededError) Error() string {
	return fmt.Sprintf("service area limit of %d districts exceeded", e.Limit)
}
