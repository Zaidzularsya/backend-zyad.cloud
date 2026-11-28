package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/region/domain"
	"zyad.cloud/internal/modules/region/service"
)

const (
	permissionServiceAreaManage = "service_area.manage"
	serviceAreaWriteOrgLimit    = 30
	serviceAreaWriteWindow      = time.Hour
)

// ServiceAreas reads and replaces an organization's service area.
type ServiceAreas interface {
	List(ctx context.Context, scope coretenant.Context) (service.ServiceAreaView, error)
	Replace(ctx context.Context, scope coretenant.Context, actorUserID string, codes []string) (service.ServiceAreaView, error)
}

// TenantHandler serves the tenant's own service area. The organization comes from the
// verified tenant context, never from the request.
type TenantHandler struct {
	svc     ServiceAreas
	counter middleware.RateCounter
}

func NewTenantHandler(svc ServiceAreas, counter middleware.RateCounter) *TenantHandler {
	return &TenantHandler{svc: svc, counter: counter}
}

// RegisterRoutes mounts on /app/service-areas (tenant middleware applied by the router).
// Any member of the tenant may read; writing needs service_area.manage.
func (h *TenantHandler) RegisterRoutes(router *gin.RouterGroup, p permissionmiddleware.CombinedPermissionChecker) {
	router.GET("", h.List)
	router.PUT("",
		permissionmiddleware.RequireOrganizationOrGlobal(p, permissionServiceAreaManage),
		middleware.RateLimit(h.counter, "rl:region:areas:org:", serviceAreaWriteOrgLimit, serviceAreaWriteWindow, func(c *gin.Context) string {
			if tc, ok := coretenant.FromContext(c.Request.Context()); ok {
				return tc.OrganizationID()
			}
			return "unknown"
		}),
		h.Replace,
	)
}

func (h *TenantHandler) List(c *gin.Context) {
	tc, err := coretenant.RequireContext(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, coreerrors.New("TENANT_CONTEXT_REQUIRED", "organization context is required", http.StatusForbidden))
		return
	}
	view, err := h.svc.List(c.Request.Context(), tc)
	if err != nil {
		failServiceArea(c, "list service areas", err)
		return
	}
	corehttp.OK(c, "success", toServiceAreaResponse(view))
}

func (h *TenantHandler) Replace(c *gin.Context) {
	tc, err := coretenant.RequireContext(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, coreerrors.New("TENANT_CONTEXT_REQUIRED", "organization context is required", http.StatusForbidden))
		return
	}
	codes, ok := bindServiceAreaCodes(c)
	if !ok {
		return
	}
	view, err := h.svc.Replace(c.Request.Context(), tc, permissionmiddleware.UserID(c), codes)
	if err != nil {
		failServiceArea(c, "replace service areas", err)
		return
	}
	corehttp.OK(c, "success", toServiceAreaResponse(view))
}

// replaceServiceAreasRequest bounds one body: each code is checked against the database, and
// an invalid one is echoed back in the error.
type replaceServiceAreasRequest struct {
	RegionCodes []string `json:"region_codes" binding:"required,max=1000,dive,max=32"`
}

func bindServiceAreaCodes(c *gin.Context) ([]string, bool) {
	var req replaceServiceAreasRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		validationError(c, "Body harus JSON {region_codes: [...]} dengan maksimal 1000 kode.")
		return nil, false
	}
	return req.RegionCodes, true
}

type serviceAreaResponse struct {
	Items     []regionItem `json:"items"`
	Used      int          `json:"used"`
	Limit     *int64       `json:"limit"`
	OverLimit bool         `json:"over_limit"`
}

func toServiceAreaResponse(v service.ServiceAreaView) serviceAreaResponse {
	items := make([]regionItem, 0, len(v.Items))
	for _, it := range v.Items {
		items = append(items, toItem(it))
	}
	return serviceAreaResponse{Items: items, Used: v.Used, Limit: v.Limit, OverLimit: v.OverLimit}
}

// failServiceArea maps service area errors; AppErrors from the quota layer (e.g.
// FEATURE_NOT_ENABLED) pass through unchanged.
func failServiceArea(c *gin.Context, op string, err error) {
	var appErr *coreerrors.AppError
	if errors.As(err, &appErr) {
		corehttp.Fail(c, appErr)
		return
	}
	var exceeded *domain.ServiceAreaLimitExceededError
	if errors.As(err, &exceeded) {
		e := coreerrors.New("SERVICE_AREA_LIMIT_EXCEEDED", "Jumlah kecamatan melebihi batas Area Layanan.", http.StatusUnprocessableEntity)
		e.Data = gin.H{"limit": exceeded.Limit}
		corehttp.Fail(c, e)
		return
	}
	if errors.Is(err, domain.ErrRegionNotDistrict) {
		e := coreerrors.New("REGION_INVALID", "Kode wilayah harus kecamatan yang aktif.", http.StatusUnprocessableEntity)
		var invalid *domain.InvalidRegionCodeError
		if errors.As(err, &invalid) {
			e.Data = gin.H{"region_code": invalid.Code}
		}
		corehttp.Fail(c, e)
		return
	}
	slog.ErrorContext(c.Request.Context(), "service area request failed", "op", op, "error", err)
	corehttp.Fail(c, coreerrors.New("INTERNAL_ERROR", "internal server error", http.StatusInternalServerError))
}
