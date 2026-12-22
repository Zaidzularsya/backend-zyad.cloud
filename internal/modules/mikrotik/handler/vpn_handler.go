package handler

import (
	"context"
	"strings"

	"github.com/gin-gonic/gin"

	corehttp "zyad.cloud/internal/core/http"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/mikrotik"
	"zyad.cloud/internal/modules/mikrotik/domain"
	"zyad.cloud/internal/modules/mikrotik/dto"
	"zyad.cloud/internal/modules/mikrotik/service"
)

// VPNService is the subset of service.VPNService used by the handler.
type VPNService interface {
	Enabled() bool
	Create(ctx context.Context, scope coretenant.Scope, in service.VPNCreateInput) (service.VPNScriptResult, error)
	Enable(ctx context.Context, scope coretenant.Scope, routerID string, in service.VPNRotateInput) (service.VPNScriptResult, error)
	Rotate(ctx context.Context, scope coretenant.Scope, routerID string, in service.VPNRotateInput) (service.VPNScriptResult, error)
}

// VPNRouters reads a router (with its VPN peer) and forgets its cached stats;
// satisfied by *service.RouterService.
type VPNRouters interface {
	Get(ctx context.Context, scope coretenant.Scope, id string) (domain.Router, error)
	DropStats(scope coretenant.Scope, routerID string)
}

// VPNHandler serves the tenant side of VPN onboarding: scripts for routers
// without a public IP.
type VPNHandler struct {
	svc     VPNService
	routers VPNRouters
}

func NewVPNHandler(svc VPNService, routers VPNRouters) *VPNHandler {
	return &VPNHandler{svc: svc, routers: routers}
}

// RegisterRoutes mounts under the same guarded group as the router routes.
// The two script routes share probeLimit (may be nil) with the routes that dial
// a router, as the plan requires, although they do not dial.
func (h *VPNHandler) RegisterRoutes(router *gin.RouterGroup, p permissionmiddleware.CombinedPermissionChecker, probeLimit gin.HandlerFunc) {
	limit := orPass(probeLimit)
	router.GET("/vpn", permissionmiddleware.RequireOrganizationOrGlobal(p, "mikrotik_router.read"), h.Status)
	router.POST("/routers/vpn", limit, permissionmiddleware.RequireOrganizationOrGlobal(p, "mikrotik_router.create"), h.Create)
	router.POST("/routers/:id/vpn", limit, permissionmiddleware.RequireOrganizationOrGlobal(p, "mikrotik_router.update"), h.Enable)
	router.POST("/routers/:id/vpn/script", limit, permissionmiddleware.RequireOrganizationOrGlobal(p, "mikrotik_router.update"), h.Rotate)
	router.GET("/routers/:id/vpn/cleanup-script", permissionmiddleware.RequireOrganizationOrGlobal(p, "mikrotik_router.read"), h.CleanupScript)
}

func (h *VPNHandler) Status(c *gin.Context) {
	corehttp.OK(c, "success", dto.VPNStatusResponse{Enabled: h.svc.Enabled()})
}

// noStore keeps scripts out of browser and proxy caches.
func noStore(c *gin.Context) { c.Header("Cache-Control", "no-store") }

func (h *VPNHandler) Create(c *gin.Context) {
	noStore(c)
	scope, ok := scopeOrFail(c)
	if !ok {
		return
	}
	if !h.svc.Enabled() {
		failRouter(c, mikrotik.ErrVPNDisabled)
		return
	}
	var req dto.CreateVPNRouterRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		validationFail(c, err)
		return
	}
	res, err := h.svc.Create(c.Request.Context(), scope, service.VPNCreateInput{
		Name: req.Name, Version: req.Version, Protocol: req.Protocol, Port: req.Port,
		ActorUserID: permissionmiddleware.UserID(c),
	})
	if err != nil {
		failRouter(c, err)
		return
	}
	corehttp.Created(c, "success", dto.VPNScriptResponse{Router: dto.RouterFromDomain(res.Router), Script: res.Script})
}

func (h *VPNHandler) Enable(c *gin.Context) {
	noStore(c)
	scope, ok := scopeOrFail(c)
	if !ok {
		return
	}
	if !h.svc.Enabled() {
		failRouter(c, mikrotik.ErrVPNDisabled)
		return
	}
	var req dto.RotateVPNScriptRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		validationFail(c, err)
		return
	}
	id := c.Param("id")
	res, err := h.svc.Enable(c.Request.Context(), scope, id, service.VPNRotateInput{
		Version: req.Version, Protocol: req.Protocol, Port: req.Port, ActorUserID: permissionmiddleware.UserID(c),
	})
	if err != nil {
		failRouter(c, err)
		return
	}
	// Clear cached stats from the previous direct/forwarded connection path.
	h.routers.DropStats(scope, id)
	corehttp.OK(c, "success", dto.VPNScriptResponse{Router: dto.RouterFromDomain(res.Router), Script: res.Script})
}

func (h *VPNHandler) Rotate(c *gin.Context) {
	noStore(c)
	scope, ok := scopeOrFail(c)
	if !ok {
		return
	}
	if !h.svc.Enabled() {
		failRouter(c, mikrotik.ErrVPNDisabled)
		return
	}
	var req dto.RotateVPNScriptRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		validationFail(c, err)
		return
	}
	id := c.Param("id")
	res, err := h.svc.Rotate(c.Request.Context(), scope, id, service.VPNRotateInput{
		Version: req.Version, Protocol: req.Protocol, Port: req.Port, ActorUserID: permissionmiddleware.UserID(c),
	})
	if err != nil {
		failRouter(c, err)
		return
	}
	// The old tunnel is dead; a cached read would still show the old state.
	h.routers.DropStats(scope, id)
	corehttp.OK(c, "success", dto.VPNScriptResponse{Router: dto.RouterFromDomain(res.Router), Script: res.Script})
}

// CleanupScript works with the feature flag off: routers created earlier can
// still be deleted, and their owner needs the script to tidy the device.
func (h *VPNHandler) CleanupScript(c *gin.Context) {
	scope, ok := scopeOrFail(c)
	if !ok {
		return
	}
	router, err := h.routers.Get(c.Request.Context(), scope, c.Param("id"))
	if err != nil {
		failRouter(c, err)
		return
	}
	if router.VPN == nil {
		failRouter(c, mikrotik.ErrNotVPNRouter)
		return
	}
	major := 6
	switch strings.TrimSpace(c.Query("version")) {
	case "":
		if router.VPN.Protocol == domain.VPNWireGuard || strings.HasPrefix(router.RouterOSVersion, "7") {
			major = 7
		}
	case "v6":
		major = 6
	case "v7":
		major = 7
	default:
		failRouter(c, &mikrotik.InvalidInputError{Message: "version must be v6 or v7"})
		return
	}
	noStore(c)
	corehttp.OK(c, "success", dto.VPNCleanupScriptResponse{Script: service.RenderVPNCleanupScript(major)})
}
