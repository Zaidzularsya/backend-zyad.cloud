package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/core/middleware"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	"zyad.cloud/internal/modules/talent/domain"
	"zyad.cloud/internal/modules/talent/dto"
	"zyad.cloud/internal/modules/talent/repository"
	"zyad.cloud/internal/modules/talent/service"
)

type stubChecker struct {
	allowed map[string]bool
}

func (c stubChecker) Can(_ context.Context, _ string, required []string) error {
	for _, perm := range required {
		if !c.allowed[perm] {
			return errors.New("FORBIDDEN", "permission denied", http.StatusForbidden)
		}
	}
	return nil
}

type stubService struct {
	myState   dto.MyPortalStateResponse
	listResp  dto.AdminApplicationListResponse
	csvBytes  []byte
	submitted dto.MyApplicationResponse
}

func (s *stubService) ActiveBatch(_ context.Context) (*dto.PublicBatchResponse, error) {
	return s.myState.ActiveBatch, nil
}
func (s *stubService) MyPortalState(_ context.Context, _ string) (dto.MyPortalStateResponse, error) {
	return s.myState, nil
}
func (s *stubService) SubmitMyApplication(_ context.Context, _, _ string, _ dto.SubmitApplicationRequest) (dto.MyApplicationResponse, error) {
	return s.submitted, nil
}
func (s *stubService) UpdateMyApplication(_ context.Context, _ string, _ dto.UpdateMyApplicationRequest) (dto.MyApplicationResponse, error) {
	return s.submitted, nil
}
func (s *stubService) RequestMyDataDeletion(_ context.Context, _ string, _ domain.AuditContext) (dto.MyApplicationResponse, error) {
	return s.submitted, nil
}
func (s *stubService) ListMyDocuments(_ context.Context, _ string) ([]dto.TalentDocumentResponse, error) {
	return nil, nil
}
func (s *stubService) UploadMyDocument(_ context.Context, _ string, _ service.UploadDocumentInput) (dto.TalentDocumentResponse, error) {
	return dto.TalentDocumentResponse{}, nil
}
func (s *stubService) DownloadMyDocument(_ context.Context, _, _ string) (io.ReadCloser, string, string, error) {
	return io.NopCloser(strings.NewReader("")), "application/pdf", "doc.pdf", nil
}
func (s *stubService) DeleteMyDocument(_ context.Context, _, _ string) error {
	return nil
}
func (s *stubService) GetMyBatchContent(_ context.Context, _, _ string) (dto.BatchContentBundleResponse, error) {
	return dto.BatchContentBundleResponse{}, nil
}
func (s *stubService) UpsertMyTaskSubmission(_ context.Context, _, _ string, _ dto.UpsertMyTaskSubmissionRequest) (dto.TaskSubmissionResponse, error) {
	return dto.TaskSubmissionResponse{}, nil
}
func (s *stubService) CreateMyForumPost(_ context.Context, _, _ string, _ dto.CreateTalentForumPostRequest) (dto.BatchAnnouncementResponse, error) {
	return dto.BatchAnnouncementResponse{}, nil
}
func (s *stubService) DeleteMyForumPost(_ context.Context, _, _ string) error {
	return nil
}
func (s *stubService) CreateForumComment(_ context.Context, _, _ string, _ bool, _ dto.CreateForumCommentRequest) (dto.BatchAnnouncementCommentResponse, error) {
	return dto.BatchAnnouncementCommentResponse{}, nil
}
func (s *stubService) DeleteForumComment(_ context.Context, _, _ string, _ bool) error {
	return nil
}
func (s *stubService) ToggleAnnouncementLike(_ context.Context, _, _ string, _ bool) (dto.ForumToggleResponse, error) {
	return dto.ForumToggleResponse{}, nil
}
func (s *stubService) ToggleAnnouncementBookmark(_ context.Context, _, _ string, _ bool) (dto.ForumToggleResponse, error) {
	return dto.ForumToggleResponse{}, nil
}
func (s *stubService) ToggleCommentLike(_ context.Context, _, _ string, _ bool) (dto.ForumToggleResponse, error) {
	return dto.ForumToggleResponse{}, nil
}
func (s *stubService) OpenMaterialPDF(_ context.Context, _ string) (io.ReadCloser, string, string, error) {
	return io.NopCloser(strings.NewReader("")), "application/pdf", "materi.pdf", nil
}
func (s *stubService) OpenMyMaterialPDF(_ context.Context, _, _ string) (io.ReadCloser, string, string, error) {
	return io.NopCloser(strings.NewReader("")), "application/pdf", "materi.pdf", nil
}
func (s *stubService) OpenMaterialThumbnail(_ context.Context, _ string) (io.ReadCloser, string, error) {
	return io.NopCloser(strings.NewReader("")), "image/png", nil
}
func (s *stubService) OpenMyMaterialThumbnail(_ context.Context, _, _ string) (io.ReadCloser, string, error) {
	return io.NopCloser(strings.NewReader("")), "image/png", nil
}
func (s *stubService) GetAdminBatchControl(_ context.Context, _, _ string) (dto.AdminBatchControlResponse, error) {
	return dto.AdminBatchControlResponse{}, nil
}
func (s *stubService) CreateBatchMaterial(_ context.Context, _, _ string, _ service.UpsertBatchMaterialInput) (dto.BatchMaterialResponse, error) {
	return dto.BatchMaterialResponse{}, nil
}
func (s *stubService) UpdateBatchMaterial(_ context.Context, _ string, _ service.UpsertBatchMaterialInput) (dto.BatchMaterialResponse, error) {
	return dto.BatchMaterialResponse{}, nil
}
func (s *stubService) DeleteBatchMaterial(_ context.Context, _ string) error {
	return nil
}
func (s *stubService) CreateBatchTask(_ context.Context, _, _ string, _ dto.UpsertBatchTaskRequest) (dto.BatchTaskResponse, error) {
	return dto.BatchTaskResponse{}, nil
}
func (s *stubService) UpdateBatchTask(_ context.Context, _ string, _ dto.UpsertBatchTaskRequest) (dto.BatchTaskResponse, error) {
	return dto.BatchTaskResponse{}, nil
}
func (s *stubService) DeleteBatchTask(_ context.Context, _ string) error {
	return nil
}
func (s *stubService) CreateBatchAnnouncement(_ context.Context, _, _ string, _ dto.UpsertBatchAnnouncementRequest) (dto.BatchAnnouncementResponse, error) {
	return dto.BatchAnnouncementResponse{}, nil
}
func (s *stubService) UpdateBatchAnnouncement(_ context.Context, _ string, _ dto.UpsertBatchAnnouncementRequest) (dto.BatchAnnouncementResponse, error) {
	return dto.BatchAnnouncementResponse{}, nil
}
func (s *stubService) DeleteBatchAnnouncement(_ context.Context, _ string) error {
	return nil
}
func (s *stubService) CreateBatchSchedule(_ context.Context, _, _ string, _ dto.UpsertBatchScheduleRequest) (dto.BatchScheduleResponse, error) {
	return dto.BatchScheduleResponse{}, nil
}
func (s *stubService) UpdateBatchSchedule(_ context.Context, _ string, _ dto.UpsertBatchScheduleRequest) (dto.BatchScheduleResponse, error) {
	return dto.BatchScheduleResponse{}, nil
}
func (s *stubService) DeleteBatchSchedule(_ context.Context, _ string) error {
	return nil
}
func (s *stubService) ListBatches(_ context.Context) ([]dto.AdminBatchResponse, error) {
	return nil, nil
}
func (s *stubService) CreateBatch(_ context.Context, _ string, _ dto.CreateBatchRequest) (dto.AdminBatchResponse, error) {
	return dto.AdminBatchResponse{}, nil
}
func (s *stubService) UpdateBatch(_ context.Context, _ string, _ dto.UpdateBatchRequest) (dto.AdminBatchResponse, error) {
	return dto.AdminBatchResponse{}, nil
}
func (s *stubService) ListApplications(_ context.Context, _ repository.ListApplicationsFilter) (dto.AdminApplicationListResponse, error) {
	return s.listResp, nil
}
func (s *stubService) GetApplication(_ context.Context, _ string) (dto.AdminApplicationResponse, error) {
	return dto.AdminApplicationResponse{}, nil
}
func (s *stubService) UpdateApplicationStatus(_ context.Context, _ string, _ dto.UpdateApplicationStatusRequest, _ domain.AuditContext) (dto.UpdateApplicationStatusResponse, error) {
	return dto.UpdateApplicationStatusResponse{}, nil
}
func (s *stubService) BulkUpdateApplicationStatus(_ context.Context, _ dto.BulkApplicationStatusRequest, _ domain.AuditContext) (dto.BulkApplicationStatusResponse, error) {
	return dto.BulkApplicationStatusResponse{}, nil
}
func (s *stubService) ExportApplicationsCSV(_ context.Context, _ repository.ListApplicationsFilter, _ domain.AuditContext) ([]byte, error) {
	return s.csvBytes, nil
}

func authMiddleware(userID, email string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(middleware.AuthenticatedUserContextKey, middleware.AuthenticatedUser{ID: userID, Email: email})
		permissionmiddleware.SetUserID(c, userID)
		c.Next()
	}
}

func TestPlatformRoutesRejectNonSuperAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	protected := r.Group("/api/v1", authMiddleware("tenant-user-1", "owner@tenant.test"))
	h := New(&stubService{}, stubChecker{allowed: map[string]bool{}})
	h.RegisterPlatformRoutes(protected)

	for _, path := range []string{
		"/api/v1/platform/talent/applications",
		"/api/v1/platform/talent/batches",
		"/api/v1/platform/talent/applications/export.csv",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("GET %s expected 403 for non-admin, got %d", path, rec.Code)
		}
	}
}

func TestMyApplicationResponseNeverExposesAdminNotes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	protected := r.Group("/api/v1", authMiddleware("talent-user-1", "talent@example.com"))
	h := New(&stubService{
		myState: dto.MyPortalStateResponse{
			Application: &dto.MyApplicationResponse{
				ID:                 "app-1",
				FullName:           "Rina",
				ExpectedRateAmount: 2000000,
				ExpectedRateUnit:   "per_project",
				Status:             "registered",
			},
		},
	}, nil)
	h.RegisterMeRoutes(protected)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/talent/me/application", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "admin_notes") || strings.Contains(rec.Body.String(), "reviewed_by") {
		t.Fatalf("me endpoint leaked internal admin fields: %s", rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
}

func (s *stubService) GetTaskResponses(_ context.Context, _ string) (dto.TaskResponsesResponse, error) {
	return dto.TaskResponsesResponse{}, nil
}
func (s *stubService) ExportTaskResponsesCSV(_ context.Context, _ string, _ domain.AuditContext) ([]byte, error) {
	return []byte("a"), nil
}
func (s *stubService) ReviewTaskSubmission(_ context.Context, _ string, _ dto.ReviewSubmissionRequest, _ domain.AuditContext) (dto.TaskSubmissionResponse, error) {
	return dto.TaskSubmissionResponse{}, nil
}
