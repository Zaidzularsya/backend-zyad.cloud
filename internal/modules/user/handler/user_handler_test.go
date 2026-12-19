package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/core/middleware"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	"zyad.cloud/internal/modules/user/dto"
	"zyad.cloud/internal/modules/user/service"

	"github.com/gin-gonic/gin"
)

func TestUserHandlerListUsers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service := &fakeUserListService{
		users: []dto.UserListItem{{ID: "user-1", Email: "jane@example.test"}},
		meta:  dto.PaginationMeta{Page: 2, PerPage: 10, Total: 11, TotalPages: 2},
	}
	checker := &fakePermissionChecker{}
	handler := NewUserHandler(service, nil, checker)
	router := gin.New()
	group := router.Group("")
	group.Use(seedUserContext("admin-1"))
	handler.RegisterRoutes(group)

	req := httptest.NewRequest(http.MethodGet, "/admin/users?page=2&per_page=10&search=jane", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if service.query.Page != 2 || service.query.PerPage != 10 || service.query.Search != "jane" {
		t.Fatalf("query = %#v", service.query)
	}
	if len(checker.permissions) == 0 || checker.permissions[0] != "user.read" {
		t.Fatalf("permissions = %#v", checker.permissions)
	}
}

func TestUserHandlerListUsersRequiresRestorePermissionForDeleted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service := &fakeUserListService{}
	checker := &fakePermissionChecker{deniedPermission: "user.restore"}
	handler := NewUserHandler(service, nil, checker)
	router := gin.New()
	group := router.Group("")
	group.Use(seedUserContext("admin-1"))
	handler.RegisterRoutes(group)

	req := httptest.NewRequest(http.MethodGet, "/admin/users?include_deleted=true", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if service.called {
		t.Fatal("service should not be called")
	}
}

func TestUserHandlerGetUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service := &fakeUserListService{
		detail: dto.UserDetailResponse{
			ID:    "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b",
			Email: "jane@example.test",
		},
	}
	checker := &fakePermissionChecker{}
	handler := NewUserHandler(service, nil, checker)
	router := gin.New()
	group := router.Group("")
	group.Use(seedUserContext("admin-1"))
	handler.RegisterRoutes(group)

	req := httptest.NewRequest(http.MethodGet, "/admin/users/7ea7b1cb-04eb-456a-a19f-e41d590d2a3b", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if service.userID != "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b" {
		t.Fatalf("userID = %q", service.userID)
	}
}

func TestUserHandlerGetDeletedUserRequiresRestorePermission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service := &fakeUserListService{}
	checker := &fakePermissionChecker{deniedPermission: "user.restore"}
	handler := NewUserHandler(service, nil, checker)
	router := gin.New()
	group := router.Group("")
	group.Use(seedUserContext("admin-1"))
	handler.RegisterRoutes(group)

	req := httptest.NewRequest(http.MethodGet, "/admin/users/7ea7b1cb-04eb-456a-a19f-e41d590d2a3b?include_deleted=true", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if service.getCalled {
		t.Fatal("service should not be called")
	}
}

func TestUserHandlerCreateUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service := &fakeUserListService{
		created: dto.UserDetailResponse{
			ID:    "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b",
			Email: "jane@example.test",
		},
	}
	checker := &fakePermissionChecker{}
	handler := NewUserHandler(service, nil, checker)
	router := gin.New()
	group := router.Group("")
	group.Use(seedUserContext("a73d7c06-96e9-4ab2-bb32-e025dde5660c"))
	handler.RegisterRoutes(group)

	req := httptest.NewRequest(http.MethodPost, "/admin/users", bytes.NewBufferString(`{
		"name":"Jane Doe",
		"email":"jane@example.test",
		"password":"temporary-secret"
	}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !service.createCalled || service.createRequest.Email != "jane@example.test" {
		t.Fatalf("request = %#v", service.createRequest)
	}
	if service.createMetadata.ActorUserID == "" {
		t.Fatalf("metadata = %#v", service.createMetadata)
	}
	if len(checker.permissions) == 0 || checker.permissions[0] != "user.create" {
		t.Fatalf("permissions = %#v", checker.permissions)
	}
}

func TestUserHandlerUpdateUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service := &fakeUserListService{
		updated: dto.UserDetailResponse{
			ID:    "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b",
			Email: "jane@example.test",
		},
	}
	checker := &fakePermissionChecker{}
	handler := NewUserHandler(service, nil, checker)
	router := gin.New()
	group := router.Group("")
	group.Use(seedUserContext("a73d7c06-96e9-4ab2-bb32-e025dde5660c"))
	handler.RegisterRoutes(group)

	req := httptest.NewRequest(http.MethodPatch, "/admin/users/7ea7b1cb-04eb-456a-a19f-e41d590d2a3b", bytes.NewBufferString(`{
		"name":"Jane Updated",
		"job_title":"Senior Editor"
	}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !service.updateCalled || service.updateUserID == "" {
		t.Fatalf("userID = %q request = %#v", service.updateUserID, service.updateRequest)
	}
	if service.updateMetadata.ActorUserID == "" {
		t.Fatalf("metadata = %#v", service.updateMetadata)
	}
	if len(checker.permissions) == 0 || checker.permissions[0] != "user.update" {
		t.Fatalf("permissions = %#v", checker.permissions)
	}
}

func TestUserHandlerDeleteUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service := &fakeUserListService{}
	checker := &fakePermissionChecker{}
	handler := NewUserHandler(service, nil, checker)
	router := gin.New()
	group := router.Group("")
	group.Use(seedUserContext("a73d7c06-96e9-4ab2-bb32-e025dde5660c"))
	handler.RegisterRoutes(group)

	req := httptest.NewRequest(http.MethodDelete, "/admin/users/7ea7b1cb-04eb-456a-a19f-e41d590d2a3b", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !service.deleteCalled || service.deleteMetadata.ActorUserID == "" {
		t.Fatalf("deleteCalled=%v metadata=%#v", service.deleteCalled, service.deleteMetadata)
	}
	if checker.permissions[0] != "user.delete" {
		t.Fatalf("permissions = %#v", checker.permissions)
	}
}

func TestUserHandlerRestoreUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service := &fakeUserListService{
		restored: dto.UserDetailResponse{ID: "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"},
	}
	checker := &fakePermissionChecker{}
	handler := NewUserHandler(service, nil, checker)
	router := gin.New()
	group := router.Group("")
	group.Use(seedUserContext("a73d7c06-96e9-4ab2-bb32-e025dde5660c"))
	handler.RegisterRoutes(group)

	req := httptest.NewRequest(http.MethodPost, "/admin/users/7ea7b1cb-04eb-456a-a19f-e41d590d2a3b/restore", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !service.restoreCalled || service.restoreMetadata.ActorUserID == "" {
		t.Fatalf("restoreCalled=%v metadata=%#v", service.restoreCalled, service.restoreMetadata)
	}
	if checker.permissions[0] != "user.restore" {
		t.Fatalf("permissions = %#v", checker.permissions)
	}
}

func TestUserHandlerBulkActionUsesActionPermission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service := &fakeUserListService{
		bulkResult: dto.BulkUserActionResponse{Action: "update_status", Total: 1, Succeeded: 1},
	}
	checker := &fakePermissionChecker{}
	handler := NewUserHandler(service, nil, checker)
	router := gin.New()
	group := router.Group("")
	group.Use(seedUserContext("a73d7c06-96e9-4ab2-bb32-e025dde5660c"))
	handler.RegisterRoutes(group)

	req := httptest.NewRequest(http.MethodPost, "/admin/users/bulk-action", bytes.NewBufferString(`{
		"action":"update_status",
		"user_ids":["7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"],
		"payload":{"status":"inactive"}
	}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !service.bulkCalled || checker.permissions[0] != "user.update_status" {
		t.Fatalf("bulkCalled=%v permissions=%#v", service.bulkCalled, checker.permissions)
	}
}

func TestUserHandlerSuspendUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service := &fakeUserListService{
		statusUpdated: dto.UserDetailResponse{
			ID:     "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b",
			Status: "suspended",
		},
	}
	checker := &fakePermissionChecker{}
	handler := NewUserHandler(service, nil, checker)
	router := gin.New()
	group := router.Group("")
	group.Use(seedUserContext("a73d7c06-96e9-4ab2-bb32-e025dde5660c"))
	handler.RegisterRoutes(group)

	req := httptest.NewRequest(http.MethodPost, "/admin/users/7ea7b1cb-04eb-456a-a19f-e41d590d2a3b/suspend", bytes.NewBufferString(`{
		"reason":"Security review"
	}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !service.statusCalled || service.statusRequest.Status != "suspended" || service.statusRequest.Reason != "Security review" {
		t.Fatalf("request = %#v", service.statusRequest)
	}
	if checker.permissions[0] != "user.update_status" {
		t.Fatalf("permissions = %#v", checker.permissions)
	}
}

func TestUserHandlerActivateUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service := &fakeUserListService{statusUpdated: dto.UserDetailResponse{Status: "active"}}
	checker := &fakePermissionChecker{}
	handler := NewUserHandler(service, nil, checker)
	router := gin.New()
	group := router.Group("")
	group.Use(seedUserContext("a73d7c06-96e9-4ab2-bb32-e025dde5660c"))
	handler.RegisterRoutes(group)

	req := httptest.NewRequest(http.MethodPost, "/admin/users/7ea7b1cb-04eb-456a-a19f-e41d590d2a3b/activate", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || service.statusRequest.Status != "active" {
		t.Fatalf("status=%d request=%#v body=%s", rec.Code, service.statusRequest, rec.Body.String())
	}
}

type fakeUserListService struct {
	region          dto.UserRegion
	regionRequest   dto.SetRegionRequest
	regionErr       error
	regionCleared   bool
	usernameRequest dto.UpdateUsernameRequest
	called          bool
	query           dto.UserListQuery
	users           []dto.UserListItem
	meta            dto.PaginationMeta
	err             error
	getCalled       bool
	sessionID       string
	me              dto.MeResponse
	identities      []dto.IdentityResponse
	userID          string
	includeDeleted  bool
	detail          dto.UserDetailResponse
	detailErr       error
	createCalled    bool
	createRequest   dto.CreateUserRequest
	createMetadata  service.CreateUserMetadata
	created         dto.UserDetailResponse
	createErr       error
	updateCalled    bool
	updateUserID    string
	updateRequest   dto.UpdateUserRequest
	updateMetadata  service.UpdateUserMetadata
	updated         dto.UserDetailResponse
	updateErr       error
	deleteCalled    bool
	deleteUserID    string
	deleteMetadata  service.UserLifecycleMetadata
	deleteErr       error
	restoreCalled   bool
	restoreUserID   string
	restoreMetadata service.UserLifecycleMetadata
	restored        dto.UserDetailResponse
	restoreErr      error
	bulkCalled      bool
	bulkRequest     dto.BulkUserActionRequest
	bulkMetadata    service.UserLifecycleMetadata
	bulkResult      dto.BulkUserActionResponse
	bulkErr         error
	statusCalled    bool
	statusUserID    string
	statusRequest   dto.UpdateUserStatusRequest
	statusMetadata  service.UserLifecycleMetadata
	statusUpdated   dto.UserDetailResponse
	statusErr       error
}

func (s *fakeUserListService) ChangeUserStatus(_ context.Context, userID string, req dto.UpdateUserStatusRequest, metadata service.UserLifecycleMetadata) (dto.UserDetailResponse, error) {
	s.statusCalled = true
	s.statusUserID = userID
	s.statusRequest = req
	s.statusMetadata = metadata
	return s.statusUpdated, s.statusErr
}

func (s *fakeUserListService) BulkAction(_ context.Context, req dto.BulkUserActionRequest, metadata service.UserLifecycleMetadata) (dto.BulkUserActionResponse, error) {
	s.bulkCalled = true
	s.bulkRequest = req
	s.bulkMetadata = metadata
	return s.bulkResult, s.bulkErr
}

func (s *fakeUserListService) DeleteUser(_ context.Context, userID string, metadata service.UserLifecycleMetadata) error {
	s.deleteCalled = true
	s.deleteUserID = userID
	s.deleteMetadata = metadata
	return s.deleteErr
}

func (s *fakeUserListService) RestoreUser(_ context.Context, userID string, metadata service.UserLifecycleMetadata) (dto.UserDetailResponse, error) {
	s.restoreCalled = true
	s.restoreUserID = userID
	s.restoreMetadata = metadata
	return s.restored, s.restoreErr
}

func (s *fakeUserListService) UpdateUser(_ context.Context, userID string, req dto.UpdateUserRequest, metadata service.UpdateUserMetadata) (dto.UserDetailResponse, error) {
	s.updateCalled = true
	s.updateUserID = userID
	s.updateRequest = req
	s.updateMetadata = metadata
	return s.updated, s.updateErr
}

func (s *fakeUserListService) CreateUser(_ context.Context, req dto.CreateUserRequest, metadata service.CreateUserMetadata) (dto.UserDetailResponse, error) {
	s.createCalled = true
	s.createRequest = req
	s.createMetadata = metadata
	return s.created, s.createErr
}

func (s *fakeUserListService) ListUsers(_ context.Context, query dto.UserListQuery) ([]dto.UserListItem, dto.PaginationMeta, error) {
	s.called = true
	s.query = query
	return s.users, s.meta, s.err
}

func (s *fakeUserListService) GetUser(_ context.Context, userID string, includeDeleted bool) (dto.UserDetailResponse, error) {
	s.getCalled = true
	s.userID = userID
	s.includeDeleted = includeDeleted
	return s.detail, s.detailErr
}

type fakePermissionChecker struct {
	permissions      []string
	deniedPermission string
}

func (c *fakePermissionChecker) Can(_ context.Context, _ string, permissions []string) error {
	c.permissions = append(c.permissions, permissions...)
	for _, permission := range permissions {
		if permission == c.deniedPermission {
			return coreerrors.New("FORBIDDEN", "insufficient permissions", http.StatusForbidden)
		}
	}
	return nil
}

func seedUserContext(userID string) gin.HandlerFunc {
	return func(c *gin.Context) {
		permissionmiddleware.SetUserID(c, userID)
		c.Next()
	}
}

func (s *fakeUserListService) GetMe(_ context.Context, userID, sessionID string) (dto.MeResponse, error) {
	s.getCalled = true
	s.userID = userID
	s.sessionID = sessionID
	return s.me, s.detailErr
}

func (s *fakeUserListService) ListIdentities(_ context.Context, userID string) ([]dto.IdentityResponse, error) {
	s.userID = userID
	return s.identities, s.detailErr
}

func (s *fakeUserListService) GetSelfProfile(_ context.Context, userID string) (dto.UserDetailResponse, error) {
	s.getCalled = true
	s.userID = userID
	return s.detail, s.detailErr
}

func (s *fakeUserListService) UpdateSelfProfile(_ context.Context, userID string, req dto.UpdateProfileRequest, metadata service.UpdateUserMetadata) (dto.UserDetailResponse, error) {
	s.updateCalled = true
	s.updateUserID = userID
	s.updateMetadata = metadata
	return s.updated, s.updateErr
}

func (s *fakeUserListService) UpdateSelfAvatar(_ context.Context, userID string, req dto.UpdateAvatarRequest, metadata service.UpdateUserMetadata) (dto.UserDetailResponse, error) {
	s.updateCalled = true
	s.updateUserID = userID
	s.updateMetadata = metadata
	return s.updated, s.updateErr
}

func (s *fakeUserListService) ListLoginHistories(_ context.Context, _ dto.LoginHistoryQuery) ([]dto.LoginHistoryResponse, dto.PaginationMeta, error) {
	return nil, dto.PaginationMeta{}, nil
}

func (s *fakeUserListService) ListAuditLogs(_ context.Context, _ dto.AuditLogQuery) ([]dto.AuditLogResponse, dto.PaginationMeta, error) {
	return nil, dto.PaginationMeta{}, nil
}

func TestUpdateSelfUsernameRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	run := func(svc *fakeUserListService) *httptest.ResponseRecorder {
		handler := NewUserHandler(svc, nil, &fakePermissionChecker{})
		router := gin.New()
		group := router.Group("")
		group.Use(seedUserContext("a73d7c06-96e9-4ab2-bb32-e025dde5660c"))
		handler.RegisterRoutes(group)
		req := httptest.NewRequest(http.MethodPatch, "/users/me/username", bytes.NewBufferString(`{"username":"new.name"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	ok := &fakeUserListService{updated: dto.UserDetailResponse{Username: "new.name"}}
	if rec := run(ok); rec.Code != http.StatusOK || ok.usernameRequest.Username != "new.name" || ok.updateUserID != "a73d7c06-96e9-4ab2-bb32-e025dde5660c" {
		t.Fatalf("status = %d, body = %s, req = %#v", rec.Code, rec.Body.String(), ok.usernameRequest)
	}

	appErr := coreerrors.New("USERNAME_CHANGE_COOLDOWN", "cooldown", http.StatusTooManyRequests)
	appErr.Data = map[string]any{"available_at": "2026-12-05T10:00:00Z"}
	cooldown := &fakeUserListService{updateErr: appErr}
	rec := run(cooldown)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Code string `json:"code"`
		Data struct {
			AvailableAt string `json:"available_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != "USERNAME_CHANGE_COOLDOWN" || body.Data.AvailableAt != "2026-12-05T10:00:00Z" {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func (s *fakeUserListService) ChangeSelfUsername(_ context.Context, userID string, req dto.UpdateUsernameRequest, metadata service.UpdateUserMetadata) (dto.UserDetailResponse, error) {
	s.updateUserID = userID
	s.usernameRequest = req
	s.updateMetadata = metadata
	return s.updated, s.updateErr
}

func (s *fakeUserListService) UploadSelfAvatar(_ context.Context, userID string, _ io.Reader, _ int64, metadata service.UpdateUserMetadata) (dto.UserDetailResponse, error) {
	s.updateUserID = userID
	s.updateMetadata = metadata
	return s.updated, s.updateErr
}

func TestUserHandlerGetMeUsesSessionID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &fakeUserListService{me: dto.MeResponse{HasPassword: true}}
	handler := NewUserHandler(svc, nil, &fakePermissionChecker{})
	router := gin.New()
	group := router.Group("")
	group.Use(func(c *gin.Context) {
		permissionmiddleware.SetUserID(c, "user-1")
		c.Set(middleware.AuthenticatedUserContextKey, middleware.AuthenticatedUser{ID: "user-1", SessionID: "sess-9"})
		c.Next()
	})
	handler.RegisterRoutes(group)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/users/me", nil))
	if rec.Code != http.StatusOK || svc.userID != "user-1" || svc.sessionID != "sess-9" {
		t.Fatalf("status=%d user=%q session=%q body=%s", rec.Code, svc.userID, svc.sessionID, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"has_password":true`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestUserHandlerListIdentities(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &fakeUserListService{identities: []dto.IdentityResponse{{Provider: "google", ProviderEmail: "a@b.c", LinkedAt: "2026-11-01T08:00:00Z"}}}
	handler := NewUserHandler(svc, nil, &fakePermissionChecker{})
	router := gin.New()
	group := router.Group("")
	group.Use(seedUserContext("user-1"))
	handler.RegisterRoutes(group)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/users/me/identities", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"provider":"google"`) || !strings.Contains(rec.Body.String(), `"linked_at"`) {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestUpdateSelfAvatarRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	run := func(body string) (*httptest.ResponseRecorder, *fakeUserListService) {
		svc := &fakeUserListService{}
		handler := NewUserHandler(svc, nil, &fakePermissionChecker{})
		router := gin.New()
		group := router.Group("")
		group.Use(seedUserContext("a73d7c06-96e9-4ab2-bb32-e025dde5660c"))
		handler.RegisterRoutes(group)
		req := httptest.NewRequest(http.MethodPatch, "/users/me/avatar", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec, svc
	}

	if rec, svc := run(`{"avatar_url":""}`); rec.Code != http.StatusOK || !svc.updateCalled {
		t.Fatalf("empty avatar_url: status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec, svc := run(`{}`); rec.Code != http.StatusUnprocessableEntity || svc.updateCalled {
		t.Fatalf("missing avatar_url: status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func (s *fakeUserListService) SetSelfRegion(_ context.Context, userID string, req dto.SetRegionRequest) (dto.UserRegion, error) {
	s.userID = userID
	s.regionRequest = req
	return s.region, s.regionErr
}

func (s *fakeUserListService) ClearSelfRegion(_ context.Context, userID string) error {
	s.userID = userID
	s.regionCleared = true
	return s.regionErr
}

func TestUserRegionRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const uid = "a73d7c06-96e9-4ab2-bb32-e025dde5660c"
	do := func(svc *fakeUserListService, method, body string) *httptest.ResponseRecorder {
		handler := NewUserHandler(svc, nil, &fakePermissionChecker{})
		router := gin.New()
		group := router.Group("")
		group.Use(seedUserContext(uid))
		handler.RegisterRoutes(group)
		req := httptest.NewRequest(method, "/users/me/region", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	svc := &fakeUserListService{region: dto.UserRegion{Code: "32.16.04", DistrictName: "Tambun Selatan", RegencyName: "Bekasi", ProvinceName: "Jawa Barat", Source: "gps"}}
	rec := do(svc, http.MethodPut, `{"region_code":"32.16.04","source":"gps"}`)
	if rec.Code != http.StatusOK || svc.userID != uid || svc.regionRequest.RegionCode != "32.16.04" || svc.regionRequest.Source != "gps" {
		t.Fatalf("PUT status = %d body = %s req = %#v", rec.Code, rec.Body.String(), svc.regionRequest)
	}
	var body struct {
		Data dto.UserRegion `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Data.DistrictName != "Tambun Selatan" || body.Data.Source != "gps" {
		t.Fatalf("PUT body = %s (err %v)", rec.Body.String(), err)
	}

	// REGION_INVALID from the service surfaces as 422, never 500.
	invalid := &fakeUserListService{regionErr: coreerrors.New("REGION_INVALID", "x", http.StatusUnprocessableEntity)}
	if rec := do(invalid, http.MethodPut, `{"region_code":"32.16","source":"manual"}`); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "REGION_INVALID") {
		t.Fatalf("invalid status = %d body = %s", rec.Code, rec.Body.String())
	}

	// Malformed body (also: extra GPS-like fields are simply ignored, never bound).
	if rec := do(&fakeUserListService{}, http.MethodPut, `{"source":"gps"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing code status = %d", rec.Code)
	}

	del := &fakeUserListService{}
	if rec := do(del, http.MethodDelete, ""); rec.Code != http.StatusNoContent || !del.regionCleared || del.userID != uid {
		t.Fatalf("DELETE status = %d cleared = %v", rec.Code, del.regionCleared)
	}
}

type fakeStaffGuard struct {
	denied map[string]bool
	checks []string
}

func (g *fakeStaffGuard) CheckTarget(_ context.Context, _, targetUserID string) error {
	g.checks = append(g.checks, targetUserID)
	if g.denied[targetUserID] {
		return coreerrors.New("PLATFORM_STAFF_PROTECTED", "platform staff accounts can only be changed by a super admin", http.StatusForbidden)
	}
	return nil
}

const (
	guardActorID  = "a73d7c06-96e9-4ab2-bb32-e025dde5660c"
	guardStaffID  = "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"
	guardTenantID = "11111111-04eb-456a-a19f-e41d590d2a3b"
)

func newGuardedRouter(svc *fakeUserListService, guard *fakeStaffGuard) *gin.Engine {
	gin.SetMode(gin.TestMode)
	handler := NewUserHandler(svc, nil, &fakePermissionChecker{})
	handler.SetStaffGuard(guard)
	router := gin.New()
	group := router.Group("")
	group.Use(seedUserContext(guardActorID))
	handler.RegisterRoutes(group)
	return router
}

func assertStaffProtected(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "PLATFORM_STAFF_PROTECTED") {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestUserHandlerStaffGuardBlocksStatusChange(t *testing.T) {
	cases := []struct{ name, method, path, body string }{
		{"patch status", http.MethodPatch, "/admin/users/" + guardStaffID + "/status", `{"status":"inactive"}`},
		{"activate", http.MethodPost, "/admin/users/" + guardStaffID + "/activate", ``},
		{"suspend", http.MethodPost, "/admin/users/" + guardStaffID + "/suspend", `{"reason":"x"}`},
		{"ban", http.MethodPost, "/admin/users/" + guardStaffID + "/ban", `{"reason":"x"}`},
		{"delete", http.MethodDelete, "/admin/users/" + guardStaffID, ``},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeUserListService{}
			guard := &fakeStaffGuard{denied: map[string]bool{guardStaffID: true}}
			router := newGuardedRouter(svc, guard)
			req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			assertStaffProtected(t, rec)
			if svc.deleteCalled || svc.statusCalled {
				t.Fatalf("service must not be called: delete=%v status=%v", svc.deleteCalled, svc.statusCalled)
			}
		})
	}
}

func TestUserHandlerStaffGuardAllowsTenantUser(t *testing.T) {
	svc := &fakeUserListService{}
	guard := &fakeStaffGuard{denied: map[string]bool{guardStaffID: true}}
	router := newGuardedRouter(svc, guard)
	req := httptest.NewRequest(http.MethodDelete, "/admin/users/"+guardTenantID, nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !svc.deleteCalled {
		t.Fatalf("status = %d deleteCalled=%v body=%s", rec.Code, svc.deleteCalled, rec.Body.String())
	}
}

func TestUserHandlerStaffGuardBlocksSessionRevoke(t *testing.T) {
	svc := &fakeUserListService{}
	guard := &fakeStaffGuard{denied: map[string]bool{guardStaffID: true}}
	router := newGuardedRouter(svc, guard)
	// authService is nil: reaching RevokeSession would panic, so a 403 proves the guard ran first.
	req := httptest.NewRequest(http.MethodDelete, "/admin/users/"+guardStaffID+"/sessions/sess-1", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assertStaffProtected(t, rec)
}

func TestUserHandlerStaffGuardBulkActionRejectsWholeBatch(t *testing.T) {
	svc := &fakeUserListService{}
	guard := &fakeStaffGuard{denied: map[string]bool{guardStaffID: true}}
	router := newGuardedRouter(svc, guard)
	body := `{"action":"update_status","user_ids":["` + guardTenantID + `","` + guardStaffID + `"],"payload":{"status":"inactive"}}`
	req := httptest.NewRequest(http.MethodPost, "/admin/users/bulk-action", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assertStaffProtected(t, rec)
	if svc.bulkCalled {
		t.Fatal("bulk service must not be called when any target is protected")
	}
}
