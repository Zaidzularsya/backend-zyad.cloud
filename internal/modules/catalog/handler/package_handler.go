package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/catalog/domain"
	"zyad.cloud/internal/modules/catalog/dto"
	"zyad.cloud/internal/modules/catalog/repository"
	"zyad.cloud/internal/modules/catalog/service"
)

// PackageHandler mengurus paket yang dijual platform (satu paket = produk bulanan + tahunan).
type PackageHandler struct{ svc service.PackageService }

func NewPackageHandler(svc service.PackageService) *PackageHandler { return &PackageHandler{svc: svc} }

func (h *PackageHandler) RegisterRoutes(router *gin.RouterGroup, p permissionmiddleware.CombinedPermissionChecker) {
	group := router.Group("/packages", requirePlatformOrg)
	group.GET("", permissionmiddleware.RequireOrganizationOrGlobal(p, "catalog_product.read"), h.List)
	group.POST("", permissionmiddleware.RequireOrganizationOrGlobal(p, "catalog_product.create"), h.Create)
	group.PUT("/:id", permissionmiddleware.RequireOrganizationOrGlobal(p, "catalog_product.update"), h.Update)
	group.DELETE("/:id", permissionmiddleware.RequireOrganizationOrGlobal(p, "catalog_product.delete"), h.Delete)
	group.POST("/restore", permissionmiddleware.RequireOrganizationOrGlobal(p, "catalog_product.delete"), h.Restore)
}

func requirePlatformOrg(c *gin.Context) {
	if !isPlatformOrg(c) {
		corehttp.Fail(c, coreerrors.New("FORBIDDEN", "Halaman paket hanya untuk organisasi platform", http.StatusForbidden))
		c.Abort()
	}
}

func (h *PackageHandler) List(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		missingScope(c)
		return
	}
	packages, baseSets, err := h.svc.List(c.Request.Context(), scope)
	if err != nil {
		failCatalog(c, err)
		return
	}
	corehttp.OK(c, "success", dto.PackageListResponse{Packages: dto.PackagesFromDomain(packages), BaseSets: dto.PackagesFromDomain(baseSets)})
}

func (h *PackageHandler) Create(c *gin.Context) { h.save(c, "") }
func (h *PackageHandler) Update(c *gin.Context) { h.save(c, c.Param("id")) }

func (h *PackageHandler) save(c *gin.Context, id string) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		missingScope(c)
		return
	}
	var req dto.PackageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		validationError(c, err)
		return
	}
	features := make([]repository.FeatureValue, 0, len(req.Features))
	for _, f := range req.Features {
		features = append(features, repository.FeatureValue{FeatureKey: f.FeatureKey, Value: f.Value})
	}
	pkg, synced, err := h.svc.Save(c.Request.Context(), scope, id, service.PackageInput{
		Name: req.Name, Description: req.Description, TaxPercent: req.TaxPercent, MonthlyPrice: req.MonthlyPrice,
		AnnualPrice: req.AnnualPrice, IsPublic: req.IsPublic, Features: features, CardTexts: req.CardTexts,
	}, permissionmiddleware.UserID(c))
	if err != nil {
		failCatalog(c, err)
		return
	}
	out := dto.PackageFromDomain(pkg)
	if domain.IsBaseSet(pkg.System) {
		out.Synced = &synced
	}
	corehttp.OK(c, "success", out)
}

func (h *PackageHandler) Delete(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		missingScope(c)
		return
	}
	ids, err := h.svc.Delete(c.Request.Context(), scope, c.Param("id"), permissionmiddleware.UserID(c))
	if err != nil {
		failCatalog(c, err)
		return
	}
	corehttp.OK(c, "deleted", gin.H{"product_ids": ids})
}

func (h *PackageHandler) Restore(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		missingScope(c)
		return
	}
	var req dto.PackageRestoreRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		validationError(c, err)
		return
	}
	if err := h.svc.Restore(c.Request.Context(), scope, req.ProductIDs, permissionmiddleware.UserID(c)); err != nil {
		failCatalog(c, err)
		return
	}
	corehttp.OK(c, "success", nil)
}
