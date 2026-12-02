package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	coretenant "zyad.cloud/internal/core/tenant"
	organizationrepo "zyad.cloud/internal/modules/organization/repository"
	"zyad.cloud/internal/modules/region"
	regiondomain "zyad.cloud/internal/modules/region/domain"
	regionhandler "zyad.cloud/internal/modules/region/handler"
	regionrepo "zyad.cloud/internal/modules/region/repository"
	regionservice "zyad.cloud/internal/modules/region/service"
	socialservice "zyad.cloud/internal/modules/social/service"
	userservice "zyad.cloud/internal/modules/user/service"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/redis"
)

// regionModule is what the composition root needs from the region module. Service is
// shared with consumers that validate district codes (service areas, user district).
type regionModule struct {
	Service  *regionservice.RegionService
	Areas    *regionservice.ServiceAreaService
	Handlers region.Handlers
}

// buildRegion wires the region module. limits is the organization QuotaEnforcer (its Limit
// method applies the social.max_service_areas default of 10).
func buildRegion(db *database.Pool, redisClient *redis.Client, limits regionservice.LimitReader) regionModule {
	svc := regionservice.NewRegionService(regionrepo.NewRegionRepository(db))
	areas := regionservice.NewServiceAreaService(
		regionrepo.NewServiceAreaRepository(database.NewSharedTenantTransactor(db)),
		svc,
		limits,
	)
	return regionModule{
		Service: svc,
		Areas:   areas,
		Handlers: region.Handlers{
			Public:   regionhandler.NewPublicHandler(svc, redisClient),
			Tenant:   regionhandler.NewTenantHandler(areas, redisClient),
			Platform: regionhandler.NewPlatformHandler(areas, regionOrganizationTenants{orgs: organizationrepo.NewOrganizationRepository(db)}),
		},
	}
}

// regionOrganizationTenants builds the internal tenant context of an organization picked by a
// platform operator (from the organization row, never from request input).
type regionOrganizationTenants struct {
	orgs *organizationrepo.OrganizationRepository
}

func (t regionOrganizationTenants) TenantContext(ctx context.Context, organizationID string) (coretenant.Context, bool, error) {
	org, err := t.orgs.FindByID(ctx, organizationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return coretenant.Context{}, false, nil
	}
	if err != nil {
		return coretenant.Context{}, false, fmt.Errorf("load organization: %w", err)
	}
	tc, err := internalTenantContext(org)
	if err != nil {
		return coretenant.Context{}, false, err
	}
	return tc, true, nil
}

// userRegionValidator adapts the region module to user/service.RegionValidator so the user module
// never imports region. Non-district / inactive codes become the user module's own error.
type userRegionValidator struct {
	svc *regionservice.RegionService
}

func (v userRegionValidator) ValidateDistrict(ctx context.Context, code string) (userservice.RegionRef, error) {
	r, err := v.svc.ValidateDistrict(ctx, code)
	if errors.Is(err, regiondomain.ErrRegionNotDistrict) {
		return userservice.RegionRef{}, userservice.ErrRegionNotDistrict
	}
	if err != nil {
		return userservice.RegionRef{}, err
	}
	return userservice.RegionRef{
		Code:         r.Code,
		DistrictName: r.Name,
		RegencyName:  r.RegencyName,
		ProvinceName: r.ProvinceName,
	}, nil
}

// socialRegionNamer adapts the region module to social/service.RegionNamer so
// the social module never imports region. A code that is no longer an active
// district yields (nil, nil): the profile then shows region null.
type socialRegionNamer struct {
	svc interface {
		ValidateDistrict(ctx context.Context, code string) (regionservice.RegionWithAncestors, error)
	}
}

func (n socialRegionNamer) Describe(ctx context.Context, code string) (*socialservice.RegionNameDTO, error) {
	r, err := n.svc.ValidateDistrict(ctx, code)
	if errors.Is(err, regiondomain.ErrRegionNotDistrict) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &socialservice.RegionNameDTO{Code: r.Code, DistrictName: r.Name, RegencyName: r.RegencyName}, nil
}
