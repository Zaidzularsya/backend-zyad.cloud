package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/service"
)

// PageTenantAPI is what the tenant page endpoints need from PageService.
type PageTenantAPI interface {
	Status(ctx context.Context, scope coretenant.Context) (service.PageStatusDTO, error)
	Activate(ctx context.Context, scope coretenant.Context, actorID string) (domain.Page, error)
	Deactivate(ctx context.Context, scope coretenant.Context) error
}

// PageTenantHandler serves a tenant's own social page on /app/social/page. The
// organization always comes from the verified tenant context, never the request.
type PageTenantHandler struct {
	svc PageTenantAPI
}

func NewPageTenantHandler(svc PageTenantAPI) *PageTenantHandler {
	return &PageTenantHandler{svc: svc}
}

// RegisterRoutes mounts on /app/social (tenant middleware applied by the router).
// Reading is open to every tenant member; changing needs social.page.manage.
func (h *PageTenantHandler) RegisterRoutes(router *gin.RouterGroup, p permissionmiddleware.CombinedPermissionChecker) {
	manage := permissionmiddleware.RequireOrganizationOrGlobal(p, "social.page.manage")
	router.GET("/page", h.Get)
	router.PUT("/page", manage, h.Put)
	router.DELETE("/page", manage, h.Delete)
}

type pageObject struct {
	OrganizationID   string    `json:"organization_id"`
	Status           string    `json:"status"`
	DisplayName      string    `json:"display_name"`
	LogoURL          *string   `json:"logo_url"`
	ServiceAreaCodes []string  `json:"service_area_codes"`
	ActivatedAt      time.Time `json:"activated_at"`
	RefreshedAt      time.Time `json:"refreshed_at"`
}

type pageStatusResponse struct {
	Status      string      `json:"status"`
	CanActivate bool        `json:"can_activate"`
	Reason      *string     `json:"reason"`
	Page        *pageObject `json:"page"`
}

func toPageObject(p domain.Page) *pageObject {
	codes := p.ServiceAreaCodes
	if codes == nil {
		codes = []string{}
	}
	return &pageObject{
		OrganizationID: p.OrganizationID, Status: p.Status, DisplayName: p.DisplayName, LogoURL: p.LogoURL,
		ServiceAreaCodes: codes, ActivatedAt: p.ActivatedAt.UTC(), RefreshedAt: p.RefreshedAt.UTC(),
	}
}

func tenantContext(c *gin.Context) (coretenant.Context, bool) {
	tc, err := coretenant.RequireContext(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "missing tenant context", http.StatusUnauthorized))
		return coretenant.Context{}, false
	}
	return tc, true
}

func (h *PageTenantHandler) Get(c *gin.Context) {
	tc, ok := tenantContext(c)
	if !ok {
		return
	}
	st, err := h.svc.Status(c.Request.Context(), tc)
	if err != nil {
		failSocial(c, "get social page status", err)
		return
	}
	resp := pageStatusResponse{Status: st.Status, CanActivate: st.CanActivate, Reason: st.Reason}
	if st.Page != nil {
		resp.Page = toPageObject(*st.Page)
	}
	corehttp.OK(c, "success", resp)
}

func (h *PageTenantHandler) Put(c *gin.Context) {
	tc, ok := tenantContext(c)
	if !ok {
		return
	}
	page, err := h.svc.Activate(c.Request.Context(), tc, permissionmiddleware.UserID(c))
	if err != nil {
		failSocial(c, "activate social page", err)
		return
	}
	corehttp.OK(c, "success", pageStatusResponse{Status: page.Status, CanActivate: true, Page: toPageObject(page)})
}

func (h *PageTenantHandler) Delete(c *gin.Context) {
	tc, ok := tenantContext(c)
	if !ok {
		return
	}
	if err := h.svc.Deactivate(c.Request.Context(), tc); err != nil {
		failSocial(c, "deactivate social page", err)
		return
	}
	corehttp.NoContent(c)
}
