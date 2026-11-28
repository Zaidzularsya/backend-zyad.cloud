package handler

import (
	"context"
	"net/http"
	"regexp"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
)

const permissionPlatformOrganizationManage = "platform.organization.manage"

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// OrganizationTenants builds an internal tenant context for an organization chosen by a
// platform operator; found=false when the organization does not exist.
type OrganizationTenants interface {
	TenantContext(ctx context.Context, organizationID string) (coretenant.Context, bool, error)
}

// PlatformHandler lets super admins read and replace any organization's service area with the
// same rules as the tenant (the limit still applies; raising it is an entitlement change).
type PlatformHandler struct {
	svc     ServiceAreas
	tenants OrganizationTenants
}

func NewPlatformHandler(svc ServiceAreas, tenants OrganizationTenants) *PlatformHandler {
	return &PlatformHandler{svc: svc, tenants: tenants}
}

// RegisterRoutes mounts on the authenticated group.
func (h *PlatformHandler) RegisterRoutes(router *gin.RouterGroup, checker permissionmiddleware.PermissionChecker) {
	group := router.Group("/platform/organizations/:id/service-areas",
		middleware.RequirePlatformTenant(),
		permissionmiddleware.Require(checker, permissionPlatformOrganizationManage),
	)
	group.GET("", h.List)
	group.PUT("", h.Replace)
}

func (h *PlatformHandler) List(c *gin.Context) {
	tc, ok := h.targetTenant(c)
	if !ok {
		return
	}
	view, err := h.svc.List(c.Request.Context(), tc)
	if err != nil {
		failServiceArea(c, "platform list service areas", err)
		return
	}
	corehttp.OK(c, "success", toServiceAreaResponse(view))
}

func (h *PlatformHandler) Replace(c *gin.Context) {
	tc, ok := h.targetTenant(c)
	if !ok {
		return
	}
	codes, ok := bindServiceAreaCodes(c)
	if !ok {
		return
	}
	view, err := h.svc.Replace(c.Request.Context(), tc, permissionmiddleware.UserID(c), codes)
	if err != nil {
		failServiceArea(c, "platform replace service areas", err)
		return
	}
	corehttp.OK(c, "success", toServiceAreaResponse(view))
}

func (h *PlatformHandler) targetTenant(c *gin.Context) (coretenant.Context, bool) {
	id := c.Param("id")
	if !uuidPattern.MatchString(id) {
		validationError(c, "id harus berupa UUID.")
		return coretenant.Context{}, false
	}
	tc, found, err := h.tenants.TenantContext(c.Request.Context(), id)
	if err != nil {
		failServiceArea(c, "resolve organization", err)
		return coretenant.Context{}, false
	}
	if !found {
		corehttp.Fail(c, coreerrors.New("ORGANIZATION_NOT_FOUND", "organization not found", http.StatusNotFound))
		return coretenant.Context{}, false
	}
	return tc, true
}
