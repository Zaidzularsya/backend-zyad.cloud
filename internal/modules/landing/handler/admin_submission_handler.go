package handler

import (
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/landing/domain"
	"zyad.cloud/internal/modules/landing/dto"
	"zyad.cloud/internal/modules/landing/repository"
	"zyad.cloud/internal/modules/landing/service"
	"zyad.cloud/internal/shared/response"
)

type AdminSubmissionHandler struct {
	submissionSvc service.SubmissionService
}

func NewAdminSubmissionHandler(submissionSvc service.SubmissionService) *AdminSubmissionHandler {
	return &AdminSubmissionHandler{
		submissionSvc: submissionSvc,
	}
}

func (h *AdminSubmissionHandler) RegisterRoutes(router *gin.RouterGroup, checker permissionmiddleware.CombinedPermissionChecker) {
	group := router.Group("/admin/landing-submissions")
	
	group.GET("", permissionmiddleware.RequireOrganizationOrGlobal(checker, "landing.submission.read"), h.ListSubmissions)
	group.GET("/export", permissionmiddleware.RequireOrganizationOrGlobal(checker, "landing.submission.export"), h.ExportSubmissions)
	group.GET("/:id", permissionmiddleware.RequireOrganizationOrGlobal(checker, "landing.submission.read"), h.GetSubmission)
	group.PATCH("/:id/status", permissionmiddleware.RequireOrganizationOrGlobal(checker, "landing.submission.update"), h.UpdateStatus)
	group.GET("/:id/notes", permissionmiddleware.RequireOrganizationOrGlobal(checker, "landing.submission.read"), h.ListNotes)
	group.POST("/:id/notes", permissionmiddleware.RequireOrganizationOrGlobal(checker, "landing.submission.update"), h.AddNote)
	group.POST("/:id/crm-sync", permissionmiddleware.RequireOrganizationOrGlobal(checker, "landing.submission.update"), h.RetryCRMSync)
	group.DELETE("/:id", permissionmiddleware.RequireOrganizationOrGlobal(checker, "landing.submission.delete"), h.DeleteSubmission)
}

func (h *AdminSubmissionHandler) ListSubmissions(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}

	var query dto.SubmissionListQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}

	page := query.Page
	if page <= 0 {
		page = 1
	}
	limit := query.PerPage
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	offset := (page - 1) * limit

	status := domain.SubmissionStatus(strings.TrimSpace(query.Status))
	if status != "" && !status.IsValid() {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", "invalid status", http.StatusUnprocessableEntity))
		return
	}
	crmSyncStatus := domain.CRMSyncStatus(strings.TrimSpace(query.CRMSyncStatus))
	if crmSyncStatus != "" && !crmSyncStatus.IsValid() {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", "invalid crm_sync_status", http.StatusUnprocessableEntity))
		return
	}

	filter := repository.SubmissionFilter{
		LandingPageID: strings.TrimSpace(query.LandingPageID),
		FormID:        strings.TrimSpace(query.FormID),
		Status:        status,
		CRMSyncStatus: crmSyncStatus,
		Search:        strings.TrimSpace(query.Search),
		Limit:         limit,
		Offset:        offset,
	}

	total, err := h.submissionSvc.CountSubmissions(c.Request.Context(), scope, filter)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}

	submissions, err := h.submissionSvc.ListSubmissions(c.Request.Context(), scope, filter)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	if submissions == nil {
		submissions = []domain.LandingSubmission{}
	}

	totalPages := 0
	if total > 0 {
		totalPages = int(math.Ceil(float64(total) / float64(limit)))
	}

	response.JSON(c, http.StatusOK, "Submissions retrieved successfully", submissions, map[string]any{
		"page":        page,
		"per_page":    limit,
		"total":       total,
		"total_pages": totalPages,
	})
}

func (h *AdminSubmissionHandler) GetSubmission(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}

	id := c.Param("id")

	submission, err := h.submissionSvc.GetSubmission(c.Request.Context(), scope, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			corehttp.Fail(c, coreerrors.New("SUBMISSION_NOT_FOUND", "submission was not found", http.StatusNotFound))
			return
		}
		corehttp.Fail(c, err)
		return
	}

	corehttp.OK(c, "Submission retrieved successfully", submission)
}

func (h *AdminSubmissionHandler) UpdateStatus(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}

	id := c.Param("id")

	var req dto.UpdateSubmissionStatusRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}

	status := domain.SubmissionStatus(req.Status)
	if !status.IsValid() {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", "invalid status", http.StatusUnprocessableEntity))
		return
	}

	submission, err := h.submissionSvc.UpdateSubmissionStatus(c.Request.Context(), scope, id, status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			corehttp.Fail(c, coreerrors.New("SUBMISSION_NOT_FOUND", "submission was not found", http.StatusNotFound))
			return
		}
		corehttp.Fail(c, err)
		return
	}

	// If reason is provided, we can add a note as well
	if reason := strings.TrimSpace(req.Reason); reason != "" {
		_ = h.submissionSvc.AddSubmissionNote(c.Request.Context(), scope, id, reason, permissionmiddleware.UserID(c))
	}

	corehttp.OK(c, "Submission status updated successfully", submission)
}

func (h *AdminSubmissionHandler) ListNotes(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}

	notes, err := h.submissionSvc.ListSubmissionNotes(c.Request.Context(), scope, c.Param("id"))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	if notes == nil {
		notes = []domain.LandingSubmissionNote{}
	}

	corehttp.OK(c, "Notes retrieved successfully", notes)
}

func (h *AdminSubmissionHandler) AddNote(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}

	id := c.Param("id")

	var req dto.CreateSubmissionNoteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}

	err = h.submissionSvc.AddSubmissionNote(c.Request.Context(), scope, id, req.Note, permissionmiddleware.UserID(c))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}

	corehttp.OK(c, "Note added successfully", nil)
}

// RetryCRMSync re-runs the CRM sync of a stored submission (e.g. after the form
// PIC was fixed). The response is the submission, shaped like GetSubmission.
func (h *AdminSubmissionHandler) RetryCRMSync(c *gin.Context) {
	tenantContext, err := coretenant.RequireContext(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	scope, err := coretenant.NewScope(tenantContext)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	isPlatformOrg := tenantContext.OrganizationType() == coretenant.OrganizationTypePlatform

	submission, err := h.submissionSvc.RetryCRMSync(c.Request.Context(), scope, c.Param("id"), isPlatformOrg)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			corehttp.Fail(c, coreerrors.New("SUBMISSION_NOT_FOUND", "submission was not found", http.StatusNotFound))
			return
		}
		corehttp.Fail(c, err)
		return
	}

	corehttp.OK(c, "Submission CRM sync retried successfully", submission)
}

func (h *AdminSubmissionHandler) DeleteSubmission(c *gin.Context) {
	scope, err := coretenant.RequireScope(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}

	id := c.Param("id")

	if err := h.submissionSvc.DeleteSubmission(c.Request.Context(), scope, id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			corehttp.Fail(c, coreerrors.New("SUBMISSION_NOT_FOUND", "submission was not found", http.StatusNotFound))
			return
		}
		corehttp.Fail(c, err)
		return
	}

	corehttp.OK(c, "Submission deleted successfully", nil)
}

func (h *AdminSubmissionHandler) ExportSubmissions(c *gin.Context) {
	// MVP: Not implemented yet, returning 501 Not Implemented
	corehttp.Fail(c, coreerrors.New("NOT_IMPLEMENTED", "Export functionality is not yet implemented", http.StatusNotImplemented))
}
