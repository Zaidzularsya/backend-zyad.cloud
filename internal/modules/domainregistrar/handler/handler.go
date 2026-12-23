package handler

import (
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	"zyad.cloud/internal/modules/domainregistrar/dto"
	"zyad.cloud/internal/modules/domainregistrar/service"
)

type Handler struct {
	svc     *service.Service
	checker permissionmiddleware.CombinedPermissionChecker
}

func New(svc *service.Service, checker permissionmiddleware.CombinedPermissionChecker) *Handler {
	return &Handler{svc: svc, checker: checker}
}

func (h *Handler) RegisterWebhookRoutes(api *gin.RouterGroup) {
	api.POST("/webhooks/idcloudhost", h.HandleWebhook)
}

func (h *Handler) RegisterTenantRoutes(protected *gin.RouterGroup) {
	group := protected.Group("/app/domain-store")
	group.Use(
		middleware.RequireActiveTenant(),
		middleware.RequireCustomerOrPlatformTenant(),
	)

	readPerm := permissionmiddleware.RequireOrganizationOrGlobal(h.checker, "domain_store.read")
	managePerm := permissionmiddleware.RequireOrganizationOrGlobal(h.checker, "domain_store.manage")

	group.GET("/tlds", readPerm, h.ListTenantTLDs)
	group.POST("/check", readPerm, h.CheckDomains)
	group.GET("/registrant-profiles", readPerm, h.ListRegistrantProfiles)
	group.POST("/registrant-profiles", managePerm, h.CreateRegistrantProfile)
	group.GET("/orders", readPerm, h.ListTenantOrders)
	group.POST("/orders", managePerm, h.CreateRegisterOrder)
	group.GET("/registrations", readPerm, h.ListRegistrations)
	group.POST("/registrations/:id/renew", managePerm, h.CreateRenewOrder)
	group.PATCH("/registrations/:id/nameservers", managePerm, h.UpdateNameservers)
	group.POST("/registrations/:id/auth-code", managePerm, h.GetAuthCode)
}

func (h *Handler) RegisterPlatformRoutes(protected *gin.RouterGroup) {
	group := protected.Group("/platform/domain-registrar")
	group.Use(middleware.RequirePlatformTenant())

	readPerm := permissionmiddleware.Require(h.checker, "platform.domain_registrar.read")
	managePerm := permissionmiddleware.Require(h.checker, "platform.domain_registrar.manage")

	group.GET("/overview", readPerm, h.PlatformOverview)
	group.GET("/tlds", readPerm, h.PlatformListTLDs)
	group.PATCH("/tlds/:tld", managePerm, h.PlatformUpdateTLD)
	group.POST("/tlds/sync-costs", managePerm, h.PlatformSyncTLDCosts)
	group.GET("/orders", readPerm, h.PlatformListOrders)
	group.POST("/orders/:id/retry", managePerm, h.PlatformRetryOrder)
}

func (h *Handler) ListTenantTLDs(c *gin.Context) {
	items, err := h.svc.ListTenantTLDs(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "tlds loaded", items)
}

func (h *Handler) CheckDomains(c *gin.Context) {
	var req dto.CheckDomainsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusBadRequest))
		return
	}
	items, err := h.svc.CheckDomains(c.Request.Context(), req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "domain availability checked", items)
}

func (h *Handler) ListRegistrantProfiles(c *gin.Context) {
	tc, err := middleware.RequireTenantContext(c)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	items, err := h.svc.ListRegistrantProfiles(c.Request.Context(), tc.OrganizationID())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "registrant profiles loaded", items)
}

func (h *Handler) CreateRegistrantProfile(c *gin.Context) {
	tc, err := middleware.RequireTenantContext(c)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	var req dto.UpsertRegistrantProfileRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusBadRequest))
		return
	}
	item, err := h.svc.CreateRegistrantProfile(c.Request.Context(), tc.OrganizationID(), req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.Created(c, "registrant profile saved", item)
}

func (h *Handler) ListTenantOrders(c *gin.Context) {
	tc, err := middleware.RequireTenantContext(c)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	perPage, _ := strconv.Atoi(c.DefaultQuery("per_page", "20"))
	items, total, err := h.svc.ListTenantOrders(c.Request.Context(), tc.OrganizationID(), page, perPage)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "domain orders loaded", gin.H{
		"items": items,
		"meta": gin.H{
			"page":     page,
			"per_page": perPage,
			"total":    total,
		},
	})
}

func (h *Handler) CreateRegisterOrder(c *gin.Context) {
	tc, err := middleware.RequireTenantContext(c)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	actorID := permissionmiddleware.UserID(c)
	var req dto.CreateRegisterOrderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusBadRequest))
		return
	}
	order, err := h.svc.CreateRegisterOrder(c.Request.Context(), tc.OrganizationID(), actorID, req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.Created(c, "domain order created", order)
}

func (h *Handler) ListRegistrations(c *gin.Context) {
	tc, err := middleware.RequireTenantContext(c)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	items, err := h.svc.ListRegistrations(c.Request.Context(), tc.OrganizationID())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "domain registrations loaded", items)
}

func (h *Handler) CreateRenewOrder(c *gin.Context) {
	tc, err := middleware.RequireTenantContext(c)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	actorID := permissionmiddleware.UserID(c)
	var req dto.CreateRenewOrderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusBadRequest))
		return
	}
	order, err := h.svc.CreateRenewOrder(c.Request.Context(), tc.OrganizationID(), actorID, c.Param("id"), req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.Created(c, "domain renew order created", order)
}

func (h *Handler) UpdateNameservers(c *gin.Context) {
	tc, err := middleware.RequireTenantContext(c)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	var req dto.UpdateNameserversRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusBadRequest))
		return
	}
	reg, err := h.svc.UpdateNameservers(c.Request.Context(), tc.OrganizationID(), c.Param("id"), req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "nameservers updated", reg)
}

func (h *Handler) GetAuthCode(c *gin.Context) {
	tc, err := middleware.RequireTenantContext(c)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	resp, err := h.svc.GetAuthCode(c.Request.Context(), tc.OrganizationID(), c.Param("id"))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "auth code generated", resp)
}

func (h *Handler) HandleWebhook(c *gin.Context) {
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		corehttp.Fail(c, coreerrors.New("INVALID_BODY", "gagal membaca payload webhook", http.StatusBadRequest))
		return
	}
	err = h.svc.HandleWebhook(
		c.Request.Context(),
		raw,
		c.GetHeader("X-Event-Type"),
		c.GetHeader("X-Webhook-Id"),
		c.GetHeader("X-Signature"),
		c.GetHeader("X-Webhook-Signature"),
	)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "webhook processed", gin.H{"received": true})
}

func (h *Handler) PlatformOverview(c *gin.Context) {
	resp, err := h.svc.PlatformOverview(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "domain registrar overview loaded", resp)
}

func (h *Handler) PlatformListTLDs(c *gin.Context) {
	items, err := h.svc.PlatformListTLDs(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "tld catalog loaded", items)
}

func (h *Handler) PlatformUpdateTLD(c *gin.Context) {
	actorID := permissionmiddleware.UserID(c)
	var req dto.UpdateTLDConfigRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusBadRequest))
		return
	}
	item, err := h.svc.PlatformUpdateTLD(c.Request.Context(), actorID, c.Param("tld"), req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "tld config updated", item)
}

func (h *Handler) PlatformSyncTLDCosts(c *gin.Context) {
	synced, err := h.svc.PlatformSyncTLDCosts(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "tld costs synced", gin.H{"synced": synced})
}

func (h *Handler) PlatformListOrders(c *gin.Context) {
	var q dto.PlatformOrderListQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusBadRequest))
		return
	}
	items, total, err := h.svc.PlatformListOrders(c.Request.Context(), q)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	if q.Page < 1 {
		q.Page = 1
	}
	if q.PerPage <= 0 || q.PerPage > 100 {
		q.PerPage = 25
	}
	corehttp.OK(c, "platform domain orders loaded", gin.H{
		"items": items,
		"meta": gin.H{
			"page":     q.Page,
			"per_page": q.PerPage,
			"total":    total,
		},
	})
}

func (h *Handler) PlatformRetryOrder(c *gin.Context) {
	order, err := h.svc.PlatformRetryOrder(c.Request.Context(), c.Param("id"))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "domain order retried", order)
}
