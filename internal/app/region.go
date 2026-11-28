package app

import (
	"zyad.cloud/internal/modules/region"
	regionhandler "zyad.cloud/internal/modules/region/handler"
	regionrepo "zyad.cloud/internal/modules/region/repository"
	regionservice "zyad.cloud/internal/modules/region/service"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/redis"
)

// regionModule is what the composition root needs from the region module. Service is
// shared with consumers that validate district codes (service areas, user district).
type regionModule struct {
	Service  *regionservice.RegionService
	Handlers region.Handlers
}

func buildRegion(db *database.Pool, redisClient *redis.Client) regionModule {
	svc := regionservice.NewRegionService(regionrepo.NewRegionRepository(db))
	return regionModule{
		Service:  svc,
		Handlers: region.Handlers{Public: regionhandler.NewPublicHandler(svc, redisClient)},
	}
}
