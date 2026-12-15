package region

import (
	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/modules/region/handler"
)

// Handlers are the HTTP entry points of the region module; nil ones are skipped.
type Handlers struct {
	Public *handler.PublicHandler
	// Tenant is mounted by the router on /app/service-areas with tenant middleware.
	Tenant *handler.TenantHandler
	// Platform is mounted by the router on the authenticated group
	// (/platform/organizations/:id/service-areas).
	Platform *handler.PlatformHandler
}

// RegisterRoutes mounts the public region routes on the plain api group (no auth, no tenant host).
func RegisterRoutes(api *gin.RouterGroup, h Handlers) {
	if h.Public != nil {
		h.Public.RegisterRoutes(api)
	}
}
