package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	corehttp "zyad.cloud/internal/core/http"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/catalog/domain"
	"zyad.cloud/internal/modules/catalog/dto"
	"zyad.cloud/internal/modules/catalog/repository"
	"zyad.cloud/internal/modules/catalog/service"
	"zyad.cloud/internal/shared/pricing"
	"zyad.cloud/internal/shared/response"
)

type ProductHandler struct {
	svc     service.ProductService
	checker permissionmiddleware.CombinedPermissionChecker
}

func NewProductHandler(svc service.ProductService) *ProductHandler {
	return &ProductHandler{svc: svc}
}

// RegisterRoutes registers product routes under the given parent group; the
// parent applies the tenant & CRM entitlement guards.
func (h *ProductHandler) RegisterRoutes(router *gin.RouterGroup, p permissionmiddleware.CombinedPermissionChecker) {
	h.checker = p
	group := router.Group("/products")

	group.GET("", permissionmiddleware.RequireOrganizationOrGlobal(p, "catalog_product.read"), h.List)
	group.POST("", permissionmiddleware.RequireOrganizationOrGlobal(p, "catalog_product.create"), h.Create)
	group.GET("/:id", permissionmiddleware.RequireOrganizationOrGlobal(p, "catalog_product.read"), h.Get)
	group.PATCH("/:id", permissionmiddleware.RequireOrganizationOrGlobal(p, "catalog_product.update"), h.Update)
	group.DELETE("/:id", permissionmiddleware.RequireOrganizationOrGlobal(p, "catalog_product.delete"), h.Delete)
}

func (h *ProductHandler) List(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		missingScope(c)
		return
	}
	var query dto.ProductListQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		validationError(c, err)
		return
	}
	page := query.Page
	if page <= 0 {
		page = 1
	}
	perPage := query.PerPage
	if perPage <= 0 {
		perPage = 20
	}
	if perPage > 100 {
		perPage = 100
	}
	var isActive *bool
	if query.IsActive != "" {
		v := query.IsActive == "true"
		isActive = &v
	}

	products, total, err := h.svc.List(c.Request.Context(), scope, repository.ProductListFilter{
		Search:     query.Q,
		CategoryID: query.CategoryID,
		IsActive:   isActive,

		ExcludePackages: query.ExcludePackages,

		Limit:  perPage,
		Offset: (page - 1) * perPage,
	})
	if err != nil {
		failCatalog(c, err)
		return
	}
	items := make([]dto.ProductResponse, 0, len(products))
	for _, p := range products {
		items = append(items, dto.ProductFromDomain(p))
	}
	response.JSON(c, http.StatusOK, "success", items, dto.BuildMeta(page, perPage, total))
}

// isPlatformOrg: org platform bebas memakai semua fitur registry; org lain dibatasi
// tenant_offerable/tenant_max dan kategori listing miliknya sendiri.
func isPlatformOrg(c *gin.Context) bool {
	tc, err := coretenant.RequireContext(c.Request.Context())
	return err == nil && tc.OrganizationType() == coretenant.OrganizationTypePlatform
}

const manageEntitlementsPermission = "catalog_product.manage_entitlements"

// hasManageEntitlements: izin di org aktif atau global, pola RequireOrganizationOrGlobal.
func hasManageEntitlements(c *gin.Context, p permissionmiddleware.CombinedPermissionChecker) bool {
	if p == nil {
		return true
	}
	userID := permissionmiddleware.UserID(c)
	tc, ok := coretenant.FromContext(c.Request.Context())
	if userID == "" || !ok {
		return false
	}
	perms := []string{manageEntitlementsPermission}
	if p.CanOrganization(c.Request.Context(), userID, tc.OrganizationID(), perms) == nil {
		return true
	}
	return p.Can(c.Request.Context(), userID, perms) == nil
}

func (h *ProductHandler) Create(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		missingScope(c)
		return
	}
	var req dto.CreateProductRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		validationError(c, err)
		return
	}
	product, err := h.svc.Create(c.Request.Context(), scope, service.ProductInput{
		CategoryID:  req.CategoryID,
		SKU:         req.SKU,
		Name:        req.Name,
		Description: req.Description,
		Unit:        req.Unit,
		BasePrice:   req.BasePrice,
		TaxPercent:  req.TaxPercent,
		Pricing: pricing.Attributes{
			ChargeType:    pricing.ChargeType(req.ChargeType),
			Frequency:     pricing.Frequency(req.BillingFrequency),
			PaymentTiming: pricing.PaymentTiming(req.PaymentTiming),
		},
		IsActive:              req.IsActive == nil || *req.IsActive,
		Platform:              isPlatformOrg(c),
		CanManageEntitlements: hasManageEntitlements(c, h.checker),
		Listing:               repository.ListingParams{IsPublic: req.IsPublic, ListingCode: req.ListingCode, ListingOrder: req.ListingOrder},
		Features:              dto.FeatureValues(req.Features),
	}, permissionmiddleware.UserID(c))
	if err != nil {
		failCatalog(c, err)
		return
	}
	corehttp.OK(c, "success", dto.ProductFromDomain(product))
}

func (h *ProductHandler) Get(c *gin.Context) {
	h.respond(c, func(scope coretenant.Scope) (domain.Product, error) {
		return h.svc.Get(c.Request.Context(), scope, c.Param("id"))
	})
}

func (h *ProductHandler) Update(c *gin.Context) {
	var req dto.UpdateProductRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		validationError(c, err)
		return
	}
	attrs, err := req.Pricing()
	if err != nil {
		validationError(c, err)
		return
	}
	listing, err := req.Listing()
	if err != nil {
		validationError(c, err)
		return
	}
	var features *[]repository.FeatureValue
	if req.Features != nil {
		v := dto.FeatureValues(*req.Features)
		features = &v
	}
	platform := isPlatformOrg(c)
	canManage := hasManageEntitlements(c, h.checker)
	h.respond(c, func(scope coretenant.Scope) (domain.Product, error) {
		return h.svc.Update(c.Request.Context(), scope, c.Param("id"), repository.UpdateProductParams{
			CategoryID:  req.CategoryID,
			SKU:         req.SKU,
			Name:        req.Name,
			Description: req.Description,
			Unit:        req.Unit,
			BasePrice:   req.BasePrice,
			TaxPercent:  req.TaxPercent,
			Pricing:     attrs,
			IsActive:    req.IsActive,
			UpdatedBy:   permissionmiddleware.UserID(c),
			Listing:     listing,
			Features:    features,
		}, platform, canManage)
	})
}

func (h *ProductHandler) Delete(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		missingScope(c)
		return
	}
	if err := h.svc.Delete(c.Request.Context(), scope, c.Param("id"), permissionmiddleware.UserID(c)); err != nil {
		failCatalog(c, err)
		return
	}
	corehttp.OK(c, "deleted", nil)
}

func (h *ProductHandler) respond(c *gin.Context, fn func(coretenant.Scope) (domain.Product, error)) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		missingScope(c)
		return
	}
	product, err := fn(scope)
	if err != nil {
		failCatalog(c, err)
		return
	}
	corehttp.OK(c, "success", dto.ProductFromDomain(product))
}
