package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/asset/domain"
	"zyad.cloud/internal/modules/asset/service"
)

type errorBody struct {
	Code string `json:"code"`
}

func TestFailAssetStorageError_Mapping(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{"empty file", service.ErrEmptyFile, 400, "VALIDATION_ERROR"},
		{"invalid class", service.ErrInvalidObjectClass, 400, "VALIDATION_ERROR"},
		{"mime", service.ErrInvalidMimeType, 400, "VALIDATION_ERROR"},
		{"too large", service.ErrFileTooLarge, 400, "VALIDATION_ERROR"},
		{"not allowed", service.ErrAccessChangeNotAllowed, 409, "ASSET_ACCESS_CHANGE_NOT_ALLOWED"},
		{"conflict", errors.Join(service.ErrAccessChangeConflict, pgx.ErrNoRows), 409, "ASSET_CONCURRENT_CHANGE"},
		{"no rows", pgx.ErrNoRows, 404, "NOT_FOUND"},
		{"cleanup failed", errors.Join(service.ErrStorageDeleteFailed, errors.New("s3 down")), 502, "STORAGE_CLEANUP_FAILED"},
		// Urutan: ErrStorageDeleteFailed harus menang atas ErrNoRows.
		{"cleanup failed wrapping no rows", errors.Join(service.ErrStorageDeleteFailed, pgx.ErrNoRows), 502, "STORAGE_CLEANUP_FAILED"},
		{"cleanup failed uncertain", errors.Join(service.ErrStorageDeleteFailed, service.ErrAccessStateUncertain, errors.New("db down")), 502, "STORAGE_CLEANUP_FAILED"},
		{"quota", service.ErrQuotaExceeded, 409, "STORAGE_QUOTA_EXCEEDED"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
			failAssetStorageError(c, tt.err)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			var body errorBody
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Code != tt.wantCode {
				t.Fatalf("code = %q, want %q", body.Code, tt.wantCode)
			}
		})
	}
}

// fakeAssetService menanam interface supaya hanya method yang dipakai tes yang perlu diimplementasi.
type fakeAssetService struct {
	service.AssetService
	changeCalls int
	changeClass domain.ObjectClass
}

func (f *fakeAssetService) ChangeAccess(_ context.Context, _ coretenant.Scope, id string, class domain.ObjectClass) (domain.AssetObject, error) {
	f.changeCalls++
	f.changeClass = class
	return domain.AssetObject{ID: id, Class: class}, nil
}

func patchRequest(t *testing.T, svc service.AssetService, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodPatch, "/admin/storage/objects/a1", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	c.Request = req.WithContext(coretenant.WithContext(req.Context(), scopeContext(t)))
	c.Params = gin.Params{{Key: "id", Value: "a1"}}
	NewAdminAssetHandler(svc).ChangeAccess(c)
	return rec
}

func scopeContext(t *testing.T) coretenant.Context {
	t.Helper()
	tc, err := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
		OrganizationID:     "00000000-0000-0000-0000-000000000001",
		OrganizationSlug:   "acme",
		OrganizationType:   coretenant.OrganizationTypeCustomer,
		OrganizationStatus: coretenant.OrganizationStatusActive,
		ResolutionSource:   coretenant.ResolutionSourceInternal,
		DataPlacement:      coretenant.DataPlacementShared,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tc
}

func TestChangeAccess_BodyValidation(t *testing.T) {
	for _, body := range []string{`{}`, `{"class":"temp"}`, `{"class":""}`, `not json`} {
		svc := &fakeAssetService{}
		rec := patchRequest(t, svc, body)
		if rec.Code != http.StatusBadRequest || svc.changeCalls != 0 {
			t.Fatalf("body %q: status = %d calls = %d, want 400 and no service call", body, rec.Code, svc.changeCalls)
		}
	}
	svc := &fakeAssetService{}
	rec := patchRequest(t, svc, `{"class":"public"}`)
	if rec.Code != http.StatusOK || svc.changeCalls != 1 || svc.changeClass != domain.ObjectClassPublic {
		t.Fatalf("status = %d calls = %d class = %q", rec.Code, svc.changeCalls, svc.changeClass)
	}
}

func messageFor(t *testing.T, err error) string {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	failAssetStorageError(c, err)
	var body struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Message
}

func TestFailAssetStorageError_CleanVsUncertainMessage(t *testing.T) {
	clean := messageFor(t, errors.Join(service.ErrStorageDeleteFailed, errors.New("s3 down")))
	if !strings.Contains(clean, "akses file tidak diubah") {
		t.Fatalf("clean revert message = %q", clean)
	}
	uncertain := messageFor(t, errors.Join(service.ErrStorageDeleteFailed, service.ErrAccessStateUncertain))
	if strings.Contains(uncertain, "tidak diubah") || !strings.Contains(uncertain, "mungkin berubah sebagian") {
		t.Fatalf("uncertain message = %q", uncertain)
	}
}

func TestBuildListMeta_UsesServiceNormalizedPaging(t *testing.T) {
	m := buildListMeta(service.ListPageResult{Total: 61, Page: 2, PerPage: 30})
	if m.Page != 2 || m.PerPage != 30 || m.Total != 61 || m.TotalPages != 3 {
		t.Fatalf("meta = %+v", m)
	}
}
