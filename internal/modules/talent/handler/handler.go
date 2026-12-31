package handler

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	"zyad.cloud/internal/modules/talent/domain"
	"zyad.cloud/internal/modules/talent/dto"
	"zyad.cloud/internal/modules/talent/repository"
	"zyad.cloud/internal/modules/talent/service"
)

const (
	PermTalentRead   = "platform.talent.read"
	PermTalentManage = "platform.talent.manage"
	PermTalentExport = "platform.talent.export"
)

type ServiceAPI interface {
	ActiveBatch(ctx context.Context) (*dto.PublicBatchResponse, error)
	MyPortalState(ctx context.Context, userID string) (dto.MyPortalStateResponse, error)
	SubmitMyApplication(ctx context.Context, userID, userEmail string, req dto.SubmitApplicationRequest) (dto.MyApplicationResponse, error)
	UpdateMyApplication(ctx context.Context, userID string, req dto.UpdateMyApplicationRequest) (dto.MyApplicationResponse, error)
	RequestMyDataDeletion(ctx context.Context, userID string, audit domain.AuditContext) (dto.MyApplicationResponse, error)
	ListMyDocuments(ctx context.Context, userID string) ([]dto.TalentDocumentResponse, error)
	UploadMyDocument(ctx context.Context, userID string, in service.UploadDocumentInput) (dto.TalentDocumentResponse, error)
	DownloadMyDocument(ctx context.Context, userID, docID string) (io.ReadCloser, string, string, error)
	DeleteMyDocument(ctx context.Context, userID, docID string) error
	GetMyBatchContent(ctx context.Context, userID, batchID string) (dto.BatchContentBundleResponse, error)
	UpsertMyTaskSubmission(ctx context.Context, userID, taskID string, req dto.UpsertMyTaskSubmissionRequest) (dto.TaskSubmissionResponse, error)
	CreateMyForumPost(ctx context.Context, userID, batchID string, req dto.CreateTalentForumPostRequest) (dto.BatchAnnouncementResponse, error)
	DeleteMyForumPost(ctx context.Context, userID, postID string) error
	CreateForumComment(ctx context.Context, actorUserID, announcementID string, asMentor bool, req dto.CreateForumCommentRequest) (dto.BatchAnnouncementCommentResponse, error)
	DeleteForumComment(ctx context.Context, actorUserID, commentID string, asAdmin bool) error
	ToggleAnnouncementLike(ctx context.Context, userID, announcementID string, asAdmin bool) (dto.ForumToggleResponse, error)
	ToggleAnnouncementBookmark(ctx context.Context, userID, announcementID string, asAdmin bool) (dto.ForumToggleResponse, error)
	ToggleCommentLike(ctx context.Context, userID, commentID string, asAdmin bool) (dto.ForumToggleResponse, error)
	OpenMaterialPDF(ctx context.Context, materialID string) (io.ReadCloser, string, string, error)
	OpenMyMaterialPDF(ctx context.Context, userID, materialID string) (io.ReadCloser, string, string, error)
	OpenMaterialThumbnail(ctx context.Context, materialID string) (io.ReadCloser, string, error)
	OpenMyMaterialThumbnail(ctx context.Context, userID, materialID string) (io.ReadCloser, string, error)

	ListBatches(ctx context.Context) ([]dto.AdminBatchResponse, error)
	GetAdminBatchControl(ctx context.Context, actorUserID, batchID string) (dto.AdminBatchControlResponse, error)
	CreateBatch(ctx context.Context, actorUserID string, req dto.CreateBatchRequest) (dto.AdminBatchResponse, error)
	UpdateBatch(ctx context.Context, id string, req dto.UpdateBatchRequest) (dto.AdminBatchResponse, error)
	CreateBatchMaterial(ctx context.Context, batchID, actorUserID string, in service.UpsertBatchMaterialInput) (dto.BatchMaterialResponse, error)
	UpdateBatchMaterial(ctx context.Context, materialID string, in service.UpsertBatchMaterialInput) (dto.BatchMaterialResponse, error)
	DeleteBatchMaterial(ctx context.Context, materialID string) error
	CreateBatchTask(ctx context.Context, batchID, actorUserID string, req dto.UpsertBatchTaskRequest) (dto.BatchTaskResponse, error)
	UpdateBatchTask(ctx context.Context, taskID string, req dto.UpsertBatchTaskRequest) (dto.BatchTaskResponse, error)
	DeleteBatchTask(ctx context.Context, taskID string) error
	GetTaskResponses(ctx context.Context, taskID string) (dto.TaskResponsesResponse, error)
	ExportTaskResponsesCSV(ctx context.Context, taskID string, audit domain.AuditContext) ([]byte, error)
	ReviewTaskSubmission(ctx context.Context, submissionID string, req dto.ReviewSubmissionRequest, audit domain.AuditContext) (dto.TaskSubmissionResponse, error)
	CreateBatchAnnouncement(ctx context.Context, batchID, actorUserID string, req dto.UpsertBatchAnnouncementRequest) (dto.BatchAnnouncementResponse, error)
	UpdateBatchAnnouncement(ctx context.Context, id string, req dto.UpsertBatchAnnouncementRequest) (dto.BatchAnnouncementResponse, error)
	DeleteBatchAnnouncement(ctx context.Context, id string) error
	CreateBatchSchedule(ctx context.Context, batchID, actorUserID string, req dto.UpsertBatchScheduleRequest) (dto.BatchScheduleResponse, error)
	UpdateBatchSchedule(ctx context.Context, scheduleID string, req dto.UpsertBatchScheduleRequest) (dto.BatchScheduleResponse, error)
	DeleteBatchSchedule(ctx context.Context, scheduleID string) error
	ListApplications(ctx context.Context, f repository.ListApplicationsFilter) (dto.AdminApplicationListResponse, error)
	GetApplication(ctx context.Context, id string) (dto.AdminApplicationResponse, error)
	UpdateApplicationStatus(ctx context.Context, id string, req dto.UpdateApplicationStatusRequest, audit domain.AuditContext) (dto.UpdateApplicationStatusResponse, error)
	BulkUpdateApplicationStatus(ctx context.Context, req dto.BulkApplicationStatusRequest, audit domain.AuditContext) (dto.BulkApplicationStatusResponse, error)
	ExportApplicationsCSV(ctx context.Context, f repository.ListApplicationsFilter, audit domain.AuditContext) ([]byte, error)
}

type Handler struct {
	svc     ServiceAPI
	checker permissionmiddleware.PermissionChecker
}

func New(svc ServiceAPI, checker permissionmiddleware.PermissionChecker) *Handler {
	return &Handler{svc: svc, checker: checker}
}

// RegisterPublicRoutes mounts read-only public batch metadata on the plain /api/v1 group.
func (h *Handler) RegisterPublicRoutes(api *gin.RouterGroup) {
	api.GET("/public/talent/batches/active", h.GetActiveBatch)
}

// RegisterMeRoutes mounts self-service talent onboarding/status routes on the authenticated
// group (no tenant middleware so users without a workspace can register seamlessly).
func (h *Handler) RegisterMeRoutes(protected *gin.RouterGroup) {
	group := protected.Group("/talent/me")
	group.GET("/application", h.GetMyApplication)
	group.POST("/application", h.SubmitMyApplication)
	group.PATCH("/application", h.UpdateMyApplication)
	group.POST("/application/deletion-request", h.RequestMyDataDeletion)
	group.GET("/documents", h.ListMyDocuments)
	group.POST("/documents", h.UploadMyDocument)
	group.GET("/documents/:id/download", h.DownloadMyDocument)
	group.DELETE("/documents/:id", h.DeleteMyDocument)
	group.GET("/batches/:batchId/content", h.GetMyBatchContent)
	group.PUT("/tasks/:taskId/submission", h.UpsertMyTaskSubmission)
	group.POST("/batches/:batchId/forum/posts", h.CreateMyForumPost)
	group.DELETE("/forum/posts/:postId", h.DeleteMyForumPost)
	group.POST("/forum/posts/:postId/comments", h.CreateMyForumComment)
	group.DELETE("/forum/comments/:commentId", h.DeleteMyForumComment)
	group.POST("/forum/posts/:postId/like", h.ToggleMyForumPostLike)
	group.POST("/forum/posts/:postId/bookmark", h.ToggleMyForumPostBookmark)
	group.POST("/forum/comments/:commentId/like", h.ToggleMyForumCommentLike)
	group.GET("/materials/:materialId/pdf", h.DownloadMyMaterialPDF)
	group.GET("/materials/:materialId/thumbnail", h.GetMyMaterialThumbnail)
}

// RegisterPlatformRoutes mounts Super Admin talent management routes gated strictly by
// platform.talent.* permissions. A nil checker mounts nothing.
func (h *Handler) RegisterPlatformRoutes(protected *gin.RouterGroup) {
	if h.checker == nil {
		return
	}
	group := protected.Group("/platform/talent")
	group.GET("/batches", permissionmiddleware.Require(h.checker, PermTalentRead), h.ListBatches)
	group.POST("/batches", permissionmiddleware.Require(h.checker, PermTalentManage), h.CreateBatch)
	group.GET("/batches/:id/control", permissionmiddleware.Require(h.checker, PermTalentRead), h.GetAdminBatchControl)
	group.PATCH("/batches/:id", permissionmiddleware.Require(h.checker, PermTalentManage), h.UpdateBatch)

	group.POST("/batches/:id/materials", permissionmiddleware.Require(h.checker, PermTalentManage), h.CreateAdminBatchMaterial)
	group.PATCH("/materials/:materialId", permissionmiddleware.Require(h.checker, PermTalentManage), h.UpdateAdminBatchMaterial)
	group.DELETE("/materials/:materialId", permissionmiddleware.Require(h.checker, PermTalentManage), h.DeleteAdminBatchMaterial)
	group.GET("/materials/:materialId/pdf", permissionmiddleware.Require(h.checker, PermTalentRead), h.DownloadAdminMaterialPDF)
	group.GET("/materials/:materialId/thumbnail", permissionmiddleware.Require(h.checker, PermTalentRead), h.GetAdminMaterialThumbnail)

	group.POST("/batches/:id/tasks", permissionmiddleware.Require(h.checker, PermTalentManage), h.CreateAdminBatchTask)
	group.PATCH("/tasks/:taskId", permissionmiddleware.Require(h.checker, PermTalentManage), h.UpdateAdminBatchTask)
	group.DELETE("/tasks/:taskId", permissionmiddleware.Require(h.checker, PermTalentManage), h.DeleteAdminBatchTask)
	group.GET("/tasks/:taskId/responses", permissionmiddleware.Require(h.checker, PermTalentRead), h.GetTaskResponses)
	group.GET("/tasks/:taskId/responses/export.csv", permissionmiddleware.Require(h.checker, PermTalentExport), h.ExportTaskResponsesCSV)
	group.PATCH("/submissions/:submissionId/review", permissionmiddleware.Require(h.checker, PermTalentManage), h.ReviewTaskSubmission)

	group.POST("/batches/:id/announcements", permissionmiddleware.Require(h.checker, PermTalentManage), h.CreateAdminBatchAnnouncement)
	group.PATCH("/announcements/:announcementId", permissionmiddleware.Require(h.checker, PermTalentManage), h.UpdateAdminBatchAnnouncement)
	group.DELETE("/announcements/:announcementId", permissionmiddleware.Require(h.checker, PermTalentManage), h.DeleteAdminBatchAnnouncement)
	group.POST("/announcements/:announcementId/comments", permissionmiddleware.Require(h.checker, PermTalentManage), h.CreateAdminForumComment)
	group.DELETE("/comments/:commentId", permissionmiddleware.Require(h.checker, PermTalentManage), h.DeleteAdminForumComment)
	group.POST("/announcements/:announcementId/like", permissionmiddleware.Require(h.checker, PermTalentRead), h.ToggleAdminAnnouncementLike)
	group.POST("/announcements/:announcementId/bookmark", permissionmiddleware.Require(h.checker, PermTalentRead), h.ToggleAdminAnnouncementBookmark)
	group.POST("/comments/:commentId/like", permissionmiddleware.Require(h.checker, PermTalentRead), h.ToggleAdminCommentLike)

	group.POST("/batches/:id/schedules", permissionmiddleware.Require(h.checker, PermTalentManage), h.CreateAdminBatchSchedule)
	group.PATCH("/schedules/:scheduleId", permissionmiddleware.Require(h.checker, PermTalentManage), h.UpdateAdminBatchSchedule)
	group.DELETE("/schedules/:scheduleId", permissionmiddleware.Require(h.checker, PermTalentManage), h.DeleteAdminBatchSchedule)

	group.GET("/applications", permissionmiddleware.Require(h.checker, PermTalentRead), h.ListApplications)
	group.GET("/applications/export.csv", permissionmiddleware.Require(h.checker, PermTalentExport), h.ExportApplicationsCSV)
	group.POST("/applications/bulk-status", permissionmiddleware.Require(h.checker, PermTalentManage), h.BulkUpdateApplicationStatus)
	group.GET("/applications/:id", permissionmiddleware.Require(h.checker, PermTalentRead), h.GetApplication)
	group.PATCH("/applications/:id/status", permissionmiddleware.Require(h.checker, PermTalentManage), h.UpdateApplicationStatus)
}

func (h *Handler) GetActiveBatch(c *gin.Context) {
	batch, err := h.svc.ActiveBatch(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "active talent batch", batch)
}

func (h *Handler) GetMyApplication(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	state, err := h.svc.MyPortalState(c.Request.Context(), user.ID)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "talent portal state", state)
}

func (h *Handler) SubmitMyApplication(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	var req dto.SubmitApplicationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	app, err := h.svc.SubmitMyApplication(c.Request.Context(), user.ID, user.Email, req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.Created(c, "pendaftaran talent tersimpan", app)
}

func (h *Handler) UpdateMyApplication(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	var req dto.UpdateMyApplicationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	app, err := h.svc.UpdateMyApplication(c.Request.Context(), user.ID, req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "profil pendaftaran diperbarui", app)
}

func (h *Handler) RequestMyDataDeletion(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	app, err := h.svc.RequestMyDataDeletion(c.Request.Context(), user.ID, auditFromGin(c, user.ID))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "permintaan penghapusan data telah dicatat", app)
}

func (h *Handler) ListBatches(c *gin.Context) {
	items, err := h.svc.ListBatches(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "talent batches", items)
}

func (h *Handler) CreateBatch(c *gin.Context) {
	user, _ := middleware.AuthenticatedUserFromContext(c)
	var req dto.CreateBatchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	batch, err := h.svc.CreateBatch(c.Request.Context(), user.ID, req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.Created(c, "batch bootcamp dibuat", batch)
}

func (h *Handler) UpdateBatch(c *gin.Context) {
	var req dto.UpdateBatchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	batch, err := h.svc.UpdateBatch(c.Request.Context(), c.Param("id"), req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "batch bootcamp diperbarui", batch)
}

func (h *Handler) ListApplications(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	perPage, _ := strconv.Atoi(c.DefaultQuery("per_page", "20"))
	res, err := h.svc.ListApplications(c.Request.Context(), repository.ListApplicationsFilter{
		BatchID:    c.Query("batch_id"),
		Status:     c.Query("status"),
		Background: c.Query("background"),
		RateUnit:   c.Query("rate_unit"),
		Search:     c.Query("search"),
		Page:       page,
		PerPage:    perPage,
	})
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "talent applications", res)
}

func (h *Handler) GetApplication(c *gin.Context) {
	app, err := h.svc.GetApplication(c.Request.Context(), c.Param("id"))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "talent application detail", app)
}

func (h *Handler) UpdateApplicationStatus(c *gin.Context) {
	user, _ := middleware.AuthenticatedUserFromContext(c)
	var req dto.UpdateApplicationStatusRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	res, err := h.svc.UpdateApplicationStatus(c.Request.Context(), c.Param("id"), req, auditFromGin(c, user.ID))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "status pendaftar diperbarui", res)
}

func (h *Handler) BulkUpdateApplicationStatus(c *gin.Context) {
	user, _ := middleware.AuthenticatedUserFromContext(c)
	var req dto.BulkApplicationStatusRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	res, err := h.svc.BulkUpdateApplicationStatus(c.Request.Context(), req, auditFromGin(c, user.ID))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "status pendaftar diproses", res)
}

func (h *Handler) ExportApplicationsCSV(c *gin.Context) {
	user, _ := middleware.AuthenticatedUserFromContext(c)
	data, err := h.svc.ExportApplicationsCSV(c.Request.Context(), repository.ListApplicationsFilter{
		BatchID:    c.Query("batch_id"),
		Status:     c.Query("status"),
		Background: c.Query("background"),
		RateUnit:   c.Query("rate_unit"),
		Search:     c.Query("search"),
	}, auditFromGin(c, user.ID))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	filename := fmt.Sprintf("talent-applications-%s.csv", time.Now().UTC().Format("20060102-150405"))
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "text/csv; charset=utf-8", data)
}

func auditFromGin(c *gin.Context, actorID string) domain.AuditContext {
	return domain.AuditContext{
		ActorUserID: actorID,
		IPAddress:   c.ClientIP(),
		UserAgent:   c.Request.UserAgent(),
	}
}
