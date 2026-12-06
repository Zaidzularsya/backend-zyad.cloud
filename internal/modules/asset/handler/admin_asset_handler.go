package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/asset/domain"
	"zyad.cloud/internal/modules/asset/service"
	"zyad.cloud/internal/platform/storage"
	"zyad.cloud/internal/shared/response"
)

// listMeta adalah meta paginasi daftar file (struct lokal agar tidak
// bergantung pada dto modul lain).
type listMeta struct {
	Page       int   `json:"page"`
	PerPage    int   `json:"per_page"`
	Total      int64 `json:"total"`
	TotalPages int   `json:"total_pages"`
}

// defaultPerPage/maxPerPage mencerminkan normalisasi service, dipakai untuk
// meta saja; service tetap pemilik aturannya.
const (
	metaDefaultPerPage = 30
	metaMaxPerPage     = 100
)

func buildListMeta(page, perPage int, total int64) listMeta {
	if page < 1 {
		page = 1
	}
	if perPage <= 0 {
		perPage = metaDefaultPerPage
	}
	if perPage > metaMaxPerPage {
		perPage = metaMaxPerPage
	}
	totalPages := int((total + int64(perPage) - 1) / int64(perPage))
	return listMeta{Page: page, PerPage: perPage, Total: total, TotalPages: totalPages}
}

type AdminAssetHandler struct {
	assetService service.AssetService
}

func NewAdminAssetHandler(assetService service.AssetService) *AdminAssetHandler {
	return &AdminAssetHandler{assetService: assetService}
}

func (h *AdminAssetHandler) RegisterRoutes(router *gin.RouterGroup, p permissionmiddleware.CombinedPermissionChecker) {
	group := router.Group("/admin/storage/objects")

	group.GET("", permissionmiddleware.RequireOrganizationOrGlobal(p, "storage.object.read"), h.List)
	group.POST("", permissionmiddleware.RequireOrganizationOrGlobal(p, "storage.object.manage"), h.Upload)
	group.GET("/summary", permissionmiddleware.RequireOrganizationOrGlobal(p, "storage.object.read"), h.Summary)
	group.GET("/usage", permissionmiddleware.RequireOrganizationOrGlobal(p, "storage.object.read"), h.Usage)
	group.GET("/:id/download", permissionmiddleware.RequireOrganizationOrGlobal(p, "storage.object.read"), h.Download)
	group.PATCH("/:id", permissionmiddleware.RequireOrganizationOrGlobal(p, "storage.object.manage"), h.ChangeAccess)
	group.DELETE("/:id", permissionmiddleware.RequireOrganizationOrGlobal(p, "storage.object.manage"), h.Delete)
}

func (h *AdminAssetHandler) List(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "missing scope", http.StatusUnauthorized))
		return
	}

	params, paged := parseListQuery(c)
	if paged {
		result, err := h.assetService.ListObjectsPage(c.Request.Context(), scope, params)
		if err != nil {
			corehttp.Fail(c, coreerrors.New("INTERNAL_ERROR", err.Error(), http.StatusInternalServerError))
			return
		}
		items := result.Items
		if items == nil {
			items = []domain.AssetObject{}
		}
		response.JSON(c, http.StatusOK, "success", items, buildListMeta(params.Page, params.PerPage, result.Total))
		return
	}

	objects, err := h.assetService.ListObjects(c.Request.Context(), scope)
	if err != nil {
		corehttp.Fail(c, coreerrors.New("INTERNAL_ERROR", err.Error(), http.StatusInternalServerError))
		return
	}

	corehttp.OK(c, "success", objects)
}

func (h *AdminAssetHandler) Summary(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "missing scope", http.StatusUnauthorized))
		return
	}

	summary, err := h.assetService.GetSummary(c.Request.Context(), scope)
	if err != nil {
		corehttp.Fail(c, coreerrors.New("INTERNAL_ERROR", err.Error(), http.StatusInternalServerError))
		return
	}

	corehttp.OK(c, "success", summary)
}

type changeAccessRequest struct {
	Class domain.ObjectClass `json:"class"`
}

func (h *AdminAssetHandler) ChangeAccess(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "missing scope", http.StatusUnauthorized))
		return
	}

	var req changeAccessRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", "body tidak valid", http.StatusBadRequest))
		return
	}
	if req.Class != domain.ObjectClassPublic && req.Class != domain.ObjectClassPrivate {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", "class harus public atau private", http.StatusBadRequest))
		return
	}

	object, err := h.assetService.ChangeAccess(c.Request.Context(), scope, c.Param("id"), req.Class)
	if err != nil {
		failAssetStorageError(c, err)
		return
	}

	corehttp.OK(c, "success", object)
}

func (h *AdminAssetHandler) Upload(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "missing scope", http.StatusUnauthorized))
		return
	}

	userID := permissionmiddleware.UserID(c)

	fileHeader, err := c.FormFile("file")
	if err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", "file is required", http.StatusBadRequest))
		return
	}

	class := domain.ObjectClass(c.PostForm("class"))
	if class == "" {
		class = domain.ObjectClassPrivate
	}

	params := service.UploadObjectParams{
		Filename:  fileHeader.Filename,
		MimeType:  fileHeader.Header.Get("Content-Type"),
		SizeBytes: fileHeader.Size,
		Class:     class,
		Label:     c.PostForm("label"),
		CreatedBy: userID,
	}

	file, err := fileHeader.Open()
	if err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", "failed to read uploaded file", http.StatusBadRequest))
		return
	}
	defer file.Close()

	object, err := h.assetService.UploadObject(c.Request.Context(), scope, params, file)
	if err != nil {
		failAssetStorageError(c, err)
		return
	}

	corehttp.OK(c, "success", object)
}

func (h *AdminAssetHandler) Usage(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "missing scope", http.StatusUnauthorized))
		return
	}

	usage, err := h.assetService.GetUsage(c.Request.Context(), scope)
	if err != nil {
		corehttp.Fail(c, coreerrors.New("INTERNAL_ERROR", err.Error(), http.StatusInternalServerError))
		return
	}

	corehttp.OK(c, "success", usage)
}

func (h *AdminAssetHandler) Download(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "missing scope", http.StatusUnauthorized))
		return
	}

	// Selain "inline", semuanya diperlakukan sebagai unduhan (attachment).
	disposition := service.DispositionAttachment
	if c.Query("disposition") == string(service.DispositionInline) {
		disposition = service.DispositionInline
	}

	result, err := h.assetService.DownloadURLAs(c.Request.Context(), scope, c.Param("id"), disposition)
	if err != nil {
		failAssetStorageError(c, err)
		return
	}

	corehttp.OK(c, "success", result)
}

func (h *AdminAssetHandler) Delete(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "missing scope", http.StatusUnauthorized))
		return
	}

	if err := h.assetService.DeleteObject(c.Request.Context(), scope, c.Param("id")); err != nil {
		failAssetStorageError(c, err)
		return
	}

	corehttp.OK(c, "deleted", nil)
}

func failAssetStorageError(c *gin.Context, err error) {
	switch {
	// Wajib paling atas: error revert yang gagal bisa membungkus ErrStorageDeleteFailed sekaligus pgx.ErrNoRows.
	case errors.Is(err, service.ErrStorageDeleteFailed):
		corehttp.Fail(c, coreerrors.New("STORAGE_CLEANUP_FAILED", "akses file tidak diubah karena penyimpanan gagal diperbarui, coba lagi", http.StatusBadGateway))
	case errors.Is(err, service.ErrAccessChangeConflict):
		corehttp.Fail(c, coreerrors.New("ASSET_CONCURRENT_CHANGE", "file sedang diubah oleh permintaan lain, muat ulang lalu coba lagi", http.StatusConflict))
	case errors.Is(err, service.ErrAccessChangeNotAllowed):
		corehttp.Fail(c, coreerrors.New("ASSET_ACCESS_CHANGE_NOT_ALLOWED", "akses file ini tidak dapat diubah", http.StatusConflict))
	case errors.Is(err, pgx.ErrNoRows):
		corehttp.Fail(c, coreerrors.New("NOT_FOUND", "file tidak ditemukan", http.StatusNotFound))
	case errors.Is(err, service.ErrQuotaExceeded):
		corehttp.Fail(c, coreerrors.New("STORAGE_QUOTA_EXCEEDED", "kuota storage tenant sudah penuh", http.StatusConflict))
	case errors.Is(err, service.ErrInvalidMimeType), errors.Is(err, service.ErrFileTooLarge),
		errors.Is(err, service.ErrEmptyFile), errors.Is(err, service.ErrInvalidObjectClass):
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusBadRequest))
	case errors.Is(err, service.ErrStorageRequired):
		corehttp.Fail(c, coreerrors.New("STORAGE_NOT_CONFIGURED", err.Error(), http.StatusServiceUnavailable))
	case errors.Is(err, storage.ErrPresignUnsupported):
		corehttp.Fail(c, coreerrors.New("STORAGE_PRESIGN_UNSUPPORTED", "storage provider tidak mendukung presigned url", http.StatusConflict))
	case errors.Is(err, storage.ErrInvalidTenantObject):
		corehttp.Fail(c, coreerrors.New("STORAGE_OBJECT_OWNERSHIP_INVALID", "object bukan milik organization", http.StatusForbidden))
	default:
		var appErr *coreerrors.AppError
		if errors.As(err, &appErr) {
			corehttp.Fail(c, appErr)
			return
		}
		corehttp.Fail(c, coreerrors.New("INTERNAL_ERROR", err.Error(), http.StatusInternalServerError))
	}
}
