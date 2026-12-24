package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/landing/domain"
	"zyad.cloud/internal/modules/landing/repository"
	"zyad.cloud/internal/modules/landing/service"
)

type adminSubmissionStub struct {
	submissionServiceStub
	listFilter   repository.SubmissionFilter
	listRes      []domain.LandingSubmission
	countRes     int64
	updateID     string
	updateStatus domain.SubmissionStatus
	updateRes    domain.LandingSubmission
	updateErr    error
	notesRes     []domain.LandingSubmissionNote
}

func (s *adminSubmissionStub) ListSubmissions(_ context.Context, _ coretenant.Scope, filter repository.SubmissionFilter) ([]domain.LandingSubmission, error) {
	s.listFilter = filter
	return s.listRes, nil
}

func (s *adminSubmissionStub) CountSubmissions(_ context.Context, _ coretenant.Scope, filter repository.SubmissionFilter) (int64, error) {
	s.listFilter = filter
	return s.countRes, nil
}

func (s *adminSubmissionStub) UpdateSubmissionStatus(_ context.Context, _ coretenant.Scope, id string, status domain.SubmissionStatus) (domain.LandingSubmission, error) {
	s.updateID = id
	s.updateStatus = status
	return s.updateRes, s.updateErr
}

func (s *adminSubmissionStub) ListSubmissionNotes(_ context.Context, _ coretenant.Scope, _ string) ([]domain.LandingSubmissionNote, error) {
	return s.notesRes, nil
}

// retryRouter mounts admin submission routes; permission middleware is covered
// by RegisterRoutes wiring and is not under test here.
func retryRouter(t *testing.T, svc service.SubmissionService, orgID string, orgType coretenant.OrganizationType) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(tenantMiddleware(t, orgID, orgType))
	h := NewAdminSubmissionHandler(svc)
	router.GET("/admin/landing-submissions", h.ListSubmissions)
	router.PATCH("/admin/landing-submissions/:id/status", h.UpdateStatus)
	router.GET("/admin/landing-submissions/:id/notes", h.ListNotes)
	router.POST("/admin/landing-submissions/:id/crm-sync", h.RetryCRMSync)
	return router
}

func TestAdminRetry_OtherTenant404(t *testing.T) {
	// The service (scoped repo) reports "no rows" for another tenant's id.
	svc := &submissionServiceStub{retryErr: pgx.ErrNoRows}
	router := retryRouter(t, svc, "22222222-2222-2222-2222-222222222222", coretenant.OrganizationTypeCustomer)

	req := httptest.NewRequest(http.MethodPost, "/admin/landing-submissions/sub-of-tenant-a/crm-sync", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "SUBMISSION_NOT_FOUND") {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if svc.retryScope.OrganizationID() != "22222222-2222-2222-2222-222222222222" {
		t.Fatalf("retry scope org = %q", svc.retryScope.OrganizationID())
	}
}

func TestAdminRetry_ReturnsSubmissionAndPlatformFlag(t *testing.T) {
	svc := &submissionServiceStub{retryRes: domain.LandingSubmission{ID: "sub-1", CRMLeadID: "lead-1", CRMSyncStatus: domain.CRMSyncCreated}}
	router := retryRouter(t, svc, "11111111-1111-1111-1111-111111111111", coretenant.OrganizationTypePlatform)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/admin/landing-submissions/sub-1/crm-sync", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Data domain.LandingSubmission `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Data.CRMLeadID != "lead-1" || body.Data.CRMSyncStatus != domain.CRMSyncCreated {
		t.Fatalf("data = %+v", body.Data)
	}
	if svc.retryID != "sub-1" || !svc.retryPlat {
		t.Fatalf("retryID=%q platform=%v", svc.retryID, svc.retryPlat)
	}
}

func TestAdminListSubmissions_ReturnsMetaAndForwardsFilters(t *testing.T) {
	svc := &adminSubmissionStub{
		listRes:  []domain.LandingSubmission{{ID: "sub-1", Status: domain.SubmissionStatusNew}},
		countRes: 42,
	}
	router := retryRouter(t, svc, "22222222-2222-2222-2222-222222222222", coretenant.OrganizationTypeCustomer)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/landing-submissions?page=2&per_page=20&status=new&crm_sync_status=failed&search=budi", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Data []domain.LandingSubmission `json:"data"`
		Meta struct {
			Page       int   `json:"page"`
			PerPage    int   `json:"per_page"`
			Total      int64 `json:"total"`
			TotalPages int   `json:"total_pages"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Meta.Page != 2 || body.Meta.PerPage != 20 || body.Meta.Total != 42 || body.Meta.TotalPages != 3 {
		t.Fatalf("meta = %+v", body.Meta)
	}
	if svc.listFilter.Status != domain.SubmissionStatusNew || svc.listFilter.CRMSyncStatus != domain.CRMSyncFailed || svc.listFilter.Search != "budi" || svc.listFilter.Offset != 20 {
		t.Fatalf("filter = %+v", svc.listFilter)
	}
}

func TestAdminUpdateStatus_AllowsOptionalReason(t *testing.T) {
	svc := &adminSubmissionStub{
		updateRes: domain.LandingSubmission{ID: "sub-1", Status: domain.SubmissionStatusContacted},
	}
	router := retryRouter(t, svc, "22222222-2222-2222-2222-222222222222", coretenant.OrganizationTypeCustomer)

	req := httptest.NewRequest(http.MethodPatch, "/admin/landing-submissions/sub-1/status", strings.NewReader(`{"status":"contacted"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if svc.updateID != "sub-1" || svc.updateStatus != domain.SubmissionStatusContacted {
		t.Fatalf("updated id=%q status=%q", svc.updateID, svc.updateStatus)
	}
}

func TestAdminListNotes_ReturnsNotes(t *testing.T) {
	svc := &adminSubmissionStub{
		notesRes: []domain.LandingSubmissionNote{{ID: "n1", SubmissionID: "sub-1", Note: "Sudah dihubungi"}},
	}
	router := retryRouter(t, svc, "22222222-2222-2222-2222-222222222222", coretenant.OrganizationTypeCustomer)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/landing-submissions/sub-1/notes", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Sudah dihubungi") {
		t.Fatalf("body = %s", rec.Body.String())
	}
}
