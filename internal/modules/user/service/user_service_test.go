package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	coreauth "zyad.cloud/internal/core/auth"
	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/modules/user/dto"
	"zyad.cloud/internal/modules/user/model"
)

func TestUserServiceListUsersUsesPaginationDefaults(t *testing.T) {
	repo := &fakeUserListRepository{
		users: []UserListRecord{
			{
				ID:        "user-1",
				Name:      "Jane Doe",
				Email:     "jane@example.test",
				Status:    model.UserStatusActive,
				Roles:     []string{"admin"},
				CreatedAt: time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC),
				UpdatedAt: time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC),
			},
		},
		total: 41,
	}
	svc := NewUserService(repo)

	users, meta, err := svc.ListUsers(context.Background(), dto.UserListQuery{})
	if err != nil {
		t.Fatalf("ListUsers() error = %v", err)
	}
	if repo.filter.Page != 1 || repo.filter.PerPage != 20 || repo.filter.Offset != 0 {
		t.Fatalf("filter pagination = %#v", repo.filter)
	}
	if repo.filter.Sort != "created_at" || repo.filter.Direction != "desc" {
		t.Fatalf("filter sorting = %#v", repo.filter)
	}
	if meta.Page != 1 || meta.PerPage != 20 || meta.Total != 41 || meta.TotalPages != 3 {
		t.Fatalf("meta = %#v", meta)
	}
	if len(users) != 1 || users[0].Email != "jane@example.test" {
		t.Fatalf("users = %#v", users)
	}
}

func TestUserServiceListUsersValidatesFilters(t *testing.T) {
	tests := []struct {
		name  string
		query dto.UserListQuery
	}{
		{name: "invalid status", query: dto.UserListQuery{Status: "unknown"}},
		{name: "invalid sort", query: dto.UserListQuery{Sort: "password_hash"}},
		{name: "invalid direction", query: dto.UserListQuery{Direction: "sideways"}},
		{name: "per page too large", query: dto.UserListQuery{PerPage: 101}},
		{name: "invalid organization", query: dto.UserListQuery{OrganizationID: "not-a-uuid"}},
		{name: "invalid date", query: dto.UserListQuery{CreatedFrom: "12-06-2026"}},
		{name: "reversed date", query: dto.UserListQuery{CreatedFrom: "2026-06-13", CreatedTo: "2026-06-12"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewUserService(&fakeUserListRepository{})
			_, _, err := svc.ListUsers(context.Background(), tt.query)
			if err == nil {
				t.Fatal("expected validation error")
			}
			var appErr *coreerrors.AppError
			if !errors.As(err, &appErr) || appErr.Code != "VALIDATION_ERROR" {
				t.Fatalf("error = %v, want VALIDATION_ERROR", err)
			}
		})
	}
}

func TestUserServiceGetUser(t *testing.T) {
	repo := &fakeUserListRepository{
		detail: UserDetailRecord{
			UserListRecord: UserListRecord{
				ID:        "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b",
				Name:      "Jane Doe",
				Email:     "jane@example.test",
				Status:    model.UserStatusActive,
				CreatedAt: time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC),
				UpdatedAt: time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC),
			},
			Profile: UserProfileRecord{JobTitle: "Administrator"},
			Roles: []UserRoleRecord{
				{
					ID:         "role-1",
					Name:       "Admin",
					Slug:       "admin",
					AssignedAt: time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC),
				},
			},
			Permissions: []UserPermissionRecord{
				{
					ID:           "assignment-1",
					PermissionID: "permission-1",
					Slug:         "user.read",
					Effect:       model.PermissionEffectAllow,
					AssignedAt:   time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC),
				},
			},
			Sessions: UserSessionSummaryRecord{Total: 2, Active: 1, Revoked: 1},
			Audit:    UserAuditSummaryRecord{Total: 3, LastEvent: "password_changed"},
		},
	}
	svc := NewUserService(repo)

	user, err := svc.GetUser(context.Background(), "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b", true)
	if err != nil {
		t.Fatalf("GetUser() error = %v", err)
	}
	if !repo.includeDeleted {
		t.Fatal("includeDeleted = false, want true")
	}
	if user.ID == "" || user.Profile.JobTitle != "Administrator" {
		t.Fatalf("user = %#v", user)
	}
	if len(user.Roles) != 1 || user.Roles[0].Slug != "admin" {
		t.Fatalf("roles = %#v", user.Roles)
	}
	if len(user.Permissions) != 1 || user.Permissions[0].Effect != "allow" {
		t.Fatalf("permissions = %#v", user.Permissions)
	}
}

func TestUserServiceGetUserReturnsNotFound(t *testing.T) {
	repo := &fakeUserListRepository{detailErr: pgx.ErrNoRows}
	svc := NewUserService(repo)

	_, err := svc.GetUser(context.Background(), "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b", false)
	if err == nil {
		t.Fatal("expected not found error")
	}
	var appErr *coreerrors.AppError
	if !errors.As(err, &appErr) || appErr.Code != "USER_NOT_FOUND" {
		t.Fatalf("error = %v, want USER_NOT_FOUND", err)
	}
}

func TestUserServiceCreateUserHashesPassword(t *testing.T) {
	repo := &fakeUserListRepository{
		createID: "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b",
		detail: UserDetailRecord{
			UserListRecord: UserListRecord{
				ID:        "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b",
				Name:      "Jane Doe",
				Email:     "jane@example.test",
				Status:    model.UserStatusActive,
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
			},
		},
	}
	svc := NewUserService(repo)

	user, err := svc.CreateUser(context.Background(), dto.CreateUserRequest{
		Name:     " Jane Doe ",
		Email:    "JANE@example.test",
		Username: "jane",
		Password: "temporary-secret",
		Status:   "active",
	}, CreateUserMetadata{ActorUserID: "a73d7c06-96e9-4ab2-bb32-e025dde5660c"})
	if err != nil {
		t.Fatalf("CreateUser() error = %v", err)
	}
	if user.ID != repo.createID || repo.created.Email != "jane@example.test" {
		t.Fatalf("user = %#v, created = %#v", user, repo.created)
	}
	if !coreauth.VerifyPassword("temporary-secret", repo.created.PasswordHash) {
		t.Fatal("password was not hashed")
	}
	if repo.created.PasswordSetupToken != nil {
		t.Fatal("unexpected setup token")
	}
}

func TestUserServiceCreateUserWithoutPasswordCreatesInvitation(t *testing.T) {
	repo := &fakeUserListRepository{
		createID: "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b",
		detail: UserDetailRecord{
			UserListRecord: UserListRecord{
				ID:        "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b",
				Name:      "Jane Doe",
				Email:     "jane@example.test",
				Status:    model.UserStatusInvited,
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
			},
		},
	}
	publisher := &fakeNotificationPublisher{}
	svc := NewUserService(repo)
	svc.frontendURL = "https://app.example.test"
	svc.SetNotificationPublisher(publisher)

	_, err := svc.CreateUser(context.Background(), dto.CreateUserRequest{
		Name:  "Jane Doe",
		Email: "jane@example.test",
	}, CreateUserMetadata{ActorUserID: "a73d7c06-96e9-4ab2-bb32-e025dde5660c"})
	if err != nil {
		t.Fatalf("CreateUser() error = %v", err)
	}
	if repo.created.Status != model.UserStatusInvited || repo.created.PasswordSetupToken == nil {
		t.Fatalf("created = %#v", repo.created)
	}
	if !publisher.called || publisher.event.Type != userInvitedEvent {
		t.Fatalf("event = %#v", publisher.event)
	}
	invitationURL, _ := publisher.event.Payload["invitation_url"].(string)
	if !strings.Contains(invitationURL, "/reset-password?token=") {
		t.Fatalf("invitation_url = %q", invitationURL)
	}
}

func TestUserServiceUpdateUserPartial(t *testing.T) {
	userID := "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"
	repo := &fakeUserListRepository{
		detail: UserDetailRecord{
			UserListRecord: UserListRecord{
				ID:        userID,
				Name:      "Jane Updated",
				Email:     "jane@example.test",
				Status:    model.UserStatusActive,
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
			},
			Profile: UserProfileRecord{JobTitle: "Senior Editor"},
		},
	}
	svc := NewUserService(repo)
	jobTitle := " Senior Editor "

	user, err := svc.UpdateUser(context.Background(), userID, dto.UpdateUserRequest{
		JobTitle: &jobTitle,
	}, UpdateUserMetadata{ActorUserID: "a73d7c06-96e9-4ab2-bb32-e025dde5660c"})
	if err != nil {
		t.Fatalf("UpdateUser() error = %v", err)
	}
	if repo.updated.JobTitle == nil || *repo.updated.JobTitle != "Senior Editor" {
		t.Fatalf("updated = %#v", repo.updated)
	}
	if user.Profile.JobTitle != "Senior Editor" {
		t.Fatalf("user = %#v", user)
	}
}

func TestUserServiceUpdateUserRejectsStatus(t *testing.T) {
	repo := &fakeUserListRepository{}
	svc := NewUserService(repo)
	status := "inactive"

	_, err := svc.UpdateUser(context.Background(), "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b", dto.UpdateUserRequest{
		Status: &status,
	}, UpdateUserMetadata{})
	if err == nil {
		t.Fatal("expected error")
	}
	var appErr *coreerrors.AppError
	if !errors.As(err, &appErr) || appErr.Code != "USER_STATUS_UPDATE_REQUIRES_PERMISSION" {
		t.Fatalf("error = %v", err)
	}
	if repo.updateCalled {
		t.Fatal("repository should not be called")
	}
}

func TestUserServiceDeleteUser(t *testing.T) {
	repo := &fakeUserListRepository{}
	svc := NewUserService(repo)
	now := time.Date(2026, 6, 12, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }

	err := svc.DeleteUser(context.Background(), "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b", UserLifecycleMetadata{
		ActorUserID: "a73d7c06-96e9-4ab2-bb32-e025dde5660c",
	})
	if err != nil {
		t.Fatalf("DeleteUser() error = %v", err)
	}
	if !repo.deleteCalled || !repo.deletedAt.Equal(now) {
		t.Fatalf("deleteCalled=%v deletedAt=%v", repo.deleteCalled, repo.deletedAt)
	}
}

func TestUserServiceRestoreUser(t *testing.T) {
	userID := "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"
	repo := &fakeUserListRepository{
		detail: UserDetailRecord{
			UserListRecord: UserListRecord{
				ID:        userID,
				Name:      "Restored User",
				Email:     "restored@example.test",
				Status:    model.UserStatusActive,
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
			},
		},
	}
	svc := NewUserService(repo)

	user, err := svc.RestoreUser(context.Background(), userID, UserLifecycleMetadata{})
	if err != nil {
		t.Fatalf("RestoreUser() error = %v", err)
	}
	if !repo.restoreCalled || user.Status != "active" {
		t.Fatalf("restoreCalled=%v user=%#v", repo.restoreCalled, user)
	}
}

func TestUserServiceBulkActionReportsPartialFailure(t *testing.T) {
	firstID := "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"
	secondID := "a73d7c06-96e9-4ab2-bb32-e025dde5660c"
	repo := &fakeUserListRepository{
		deleteErrors: map[string]error{secondID: ErrDeleteUserNotFound},
	}
	svc := NewUserService(repo)

	result, err := svc.BulkAction(context.Background(), dto.BulkUserActionRequest{
		Action:  "delete",
		UserIDs: []string{firstID, secondID},
	}, UserLifecycleMetadata{})
	if err != nil {
		t.Fatalf("BulkAction() error = %v", err)
	}
	if result.Succeeded != 1 || result.Failed != 1 || len(result.Results) != 2 {
		t.Fatalf("result = %#v", result)
	}
	if result.Results[1].Error == nil || result.Results[1].Error.Code != "USER_NOT_FOUND" {
		t.Fatalf("failed result = %#v", result.Results[1])
	}
}

func TestUserServiceBulkActionValidatesLimit(t *testing.T) {
	svc := NewUserService(&fakeUserListRepository{})
	userIDs := make([]string, maxBulkUserActionItems+1)

	_, err := svc.BulkAction(context.Background(), dto.BulkUserActionRequest{
		Action:  "delete",
		UserIDs: userIDs,
	}, UserLifecycleMetadata{})
	if err == nil {
		t.Fatal("expected validation error")
	}
	var appErr *coreerrors.AppError
	if !errors.As(err, &appErr) || appErr.Code != "VALIDATION_ERROR" {
		t.Fatalf("error = %v", err)
	}
}

func TestUserServiceBulkUpdateStatus(t *testing.T) {
	userID := "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"
	repo := &fakeUserListRepository{}
	svc := NewUserService(repo)

	result, err := svc.BulkAction(context.Background(), dto.BulkUserActionRequest{
		Action:  "update_status",
		UserIDs: []string{userID},
		Payload: dto.BulkUserActionPayload{Status: "suspended", Reason: "Security review"},
	}, UserLifecycleMetadata{})
	if err != nil {
		t.Fatalf("BulkAction() error = %v", err)
	}
	if result.Succeeded != 1 || len(repo.statusChanges) != 1 {
		t.Fatalf("result=%#v changes=%#v", result, repo.statusChanges)
	}
	if repo.statusChanges[0].Status != model.UserStatusSuspended || repo.statusChanges[0].Reason != "Security review" {
		t.Fatalf("change = %#v", repo.statusChanges[0])
	}
}

func TestUserServiceChangeUserStatus(t *testing.T) {
	userID := "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"
	repo := &fakeUserListRepository{
		detail: UserDetailRecord{
			UserListRecord: UserListRecord{
				ID:        userID,
				Name:      "Suspended User",
				Email:     "suspended@example.test",
				Status:    model.UserStatusSuspended,
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
			},
		},
	}
	svc := NewUserService(repo)

	user, err := svc.ChangeUserStatus(context.Background(), userID, dto.UpdateUserStatusRequest{
		Status: "suspended",
		Reason: " Security review ",
	}, UserLifecycleMetadata{ActorUserID: "a73d7c06-96e9-4ab2-bb32-e025dde5660c"})
	if err != nil {
		t.Fatalf("ChangeUserStatus() error = %v", err)
	}
	if user.Status != "suspended" || len(repo.statusChanges) != 1 {
		t.Fatalf("user=%#v changes=%#v", user, repo.statusChanges)
	}
	if repo.statusChanges[0].Reason != "Security review" {
		t.Fatalf("change = %#v", repo.statusChanges[0])
	}
}

func TestUserServiceChangeUserStatusRequiresReason(t *testing.T) {
	repo := &fakeUserListRepository{}
	svc := NewUserService(repo)

	_, err := svc.ChangeUserStatus(context.Background(), "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b", dto.UpdateUserStatusRequest{
		Status: "banned",
	}, UserLifecycleMetadata{})
	if err == nil {
		t.Fatal("expected validation error")
	}
	var appErr *coreerrors.AppError
	if !errors.As(err, &appErr) || appErr.Code != "VALIDATION_ERROR" {
		t.Fatalf("error = %v", err)
	}
	if len(repo.statusChanges) != 0 {
		t.Fatal("repository should not be called")
	}
}

type fakeUserListRepository struct {
	filter              UserListFilter
	users               []UserListRecord
	total               int64
	err                 error
	detail              UserDetailRecord
	includeDeleted      bool
	detailErr           error
	created             NewUser
	createID            string
	createErr           error
	updateCalled        bool
	updated             UserUpdate
	updateErr           error
	deleteCalled        bool
	deletedAt           time.Time
	deleteErr           error
	restoreCalled       bool
	restoredAt          time.Time
	restoreErr          error
	deleteErrors        map[string]error
	statusChanges       []UserStatusChange
	statusErrors        map[string]error
	loginHistories      []model.LoginHistory
	loginHistoriesTotal int64
	loginHistoriesErr   error
	loginHistoryFilter  LoginHistoryFilter
	auditLogs           []model.AuditLog
	auditLogsTotal      int64
	auditLogsErr        error
	auditLogFilter      AuditLogFilter
	identities          []IdentityRecord
	regionSetCalls      int
	regionSetCode       string
	regionSetSource     string
	regionClearCalls    int
}

func (r *fakeUserListRepository) SetUserRegion(_ context.Context, _, code, source string) error {
	r.regionSetCalls++
	r.regionSetCode = code
	r.regionSetSource = source
	return nil
}

func (r *fakeUserListRepository) ClearUserRegion(_ context.Context, _ string) error {
	r.regionClearCalls++
	return nil
}

func (r *fakeUserListRepository) DeleteUser(_ context.Context, userID string, _ UserLifecycleMetadata, deletedAt time.Time) error {
	r.deleteCalled = true
	r.deletedAt = deletedAt
	if r.deleteErrors != nil {
		if err := r.deleteErrors[userID]; err != nil {
			return err
		}
	}
	return r.deleteErr
}

func (r *fakeUserListRepository) RestoreUser(_ context.Context, _ string, _ UserLifecycleMetadata, restoredAt time.Time) error {
	r.restoreCalled = true
	r.restoredAt = restoredAt
	return r.restoreErr
}

func (r *fakeUserListRepository) UpdateUserStatus(_ context.Context, change UserStatusChange) error {
	r.statusChanges = append(r.statusChanges, change)
	if r.statusErrors != nil {
		return r.statusErrors[change.UserID]
	}
	return nil
}

func (r *fakeUserListRepository) UpdateUser(_ context.Context, update UserUpdate) error {
	r.updateCalled = true
	r.updated = update
	return r.updateErr
}

func (r *fakeUserListRepository) CreateUser(_ context.Context, user NewUser) (string, error) {
	r.created = user
	return r.createID, r.createErr
}

func (r *fakeUserListRepository) ListUsers(_ context.Context, filter UserListFilter) ([]UserListRecord, int64, error) {
	r.filter = filter
	return r.users, r.total, r.err
}

func (r *fakeUserListRepository) FindUserDetail(_ context.Context, _ string, includeDeleted bool) (UserDetailRecord, error) {
	r.includeDeleted = includeDeleted
	return r.detail, r.detailErr
}

func (r *fakeUserListRepository) ListLoginHistories(_ context.Context, filter LoginHistoryFilter) ([]model.LoginHistory, int64, error) {
	r.loginHistoryFilter = filter
	return r.loginHistories, r.loginHistoriesTotal, r.loginHistoriesErr
}

func (r *fakeUserListRepository) ListAuditLogs(_ context.Context, filter AuditLogFilter) ([]model.AuditLog, int64, error) {
	r.auditLogFilter = filter
	return r.auditLogs, r.auditLogsTotal, r.auditLogsErr
}

func TestUserServiceListLoginHistories(t *testing.T) {
	createdAt := time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC)
	repo := &fakeUserListRepository{
		loginHistories: []model.LoginHistory{
			{
				ID:         "history-1",
				UserID:     "user-1",
				Identifier: "user-1",
				Event:      model.LoginEventLogin,
				Success:    true,
				IPAddress:  "127.0.0.1",
				UserAgent:  "test-agent",
				DeviceName: "Desktop",
				Reason:     "",
				CreatedAt:  createdAt,
			},
		},
		loginHistoriesTotal: 1,
	}
	svc := NewUserService(repo)

	resp, meta, err := svc.ListLoginHistories(context.Background(), dto.LoginHistoryQuery{
		Page:    1,
		PerPage: 10,
		UserID:  "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b",
	})
	if err != nil {
		t.Fatalf("ListLoginHistories() error = %v", err)
	}
	if repo.loginHistoryFilter.UserID != "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b" {
		t.Fatalf("filter = %#v", repo.loginHistoryFilter)
	}
	if meta.Total != 1 || len(resp) != 1 || resp[0].ID != "history-1" {
		t.Fatalf("resp = %#v, meta = %#v", resp, meta)
	}
}

func TestUserServiceListAuditLogs(t *testing.T) {
	createdAt := time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC)
	repo := &fakeUserListRepository{
		auditLogs: []model.AuditLog{
			{
				ID:           "audit-1",
				Module:       "user",
				Event:        "user_created",
				ActorUserID:  "actor-1",
				TargetUserID: "target-1",
				TargetType:   "user",
				TargetID:     "target-1",
				Metadata:     map[string]any{"test": "create"},
				IPAddress:    "127.0.0.1",
				UserAgent:    "test-agent",
				CreatedAt:    createdAt,
			},
		},
		auditLogsTotal: 1,
	}
	svc := NewUserService(repo)

	resp, meta, err := svc.ListAuditLogs(context.Background(), dto.AuditLogQuery{
		Page:         1,
		PerPage:      10,
		TargetUserID: "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b",
	})
	if err != nil {
		t.Fatalf("ListAuditLogs() error = %v", err)
	}
	if repo.auditLogFilter.TargetUserID != "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b" {
		t.Fatalf("filter = %#v", repo.auditLogFilter)
	}
	if meta.Total != 1 || len(resp) != 1 || resp[0].ID != "audit-1" {
		t.Fatalf("resp = %#v, meta = %#v", resp, meta)
	}
}

func usernameTestService(repo *fakeUserListRepository, now time.Time) *UserService {
	svc := NewUserService(repo)
	svc.now = func() time.Time { return now }
	svc.reservedUsernames = []string{"www"}
	return svc
}

func TestChangeSelfUsernameCooldown(t *testing.T) {
	userID := "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"
	now := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	changedAt := now.Add(-10 * 24 * time.Hour)
	repo := &fakeUserListRepository{detail: UserDetailRecord{
		UserListRecord:    UserListRecord{ID: userID, Username: "old.name"},
		UsernameChangedAt: &changedAt,
	}}
	svc := usernameTestService(repo, now)

	_, err := svc.ChangeSelfUsername(context.Background(), userID, dto.UpdateUsernameRequest{Username: "new.name"}, UpdateUserMetadata{})
	var appErr *coreerrors.AppError
	if !errors.As(err, &appErr) || appErr.Code != "USERNAME_CHANGE_COOLDOWN" || appErr.Status != 429 {
		t.Fatalf("error = %v, want USERNAME_CHANGE_COOLDOWN 429", err)
	}
	data, ok := appErr.Data.(map[string]any)
	if !ok || data["available_at"] != changedAt.Add(UsernameChangeCooldown).Format(time.RFC3339) {
		t.Fatalf("data = %#v", appErr.Data)
	}
	if repo.updateCalled {
		t.Fatal("UpdateUser must not be called during cooldown")
	}
}

func TestChangeSelfUsernameFirstChangeAllowed(t *testing.T) {
	userID := "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"
	now := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	repo := &fakeUserListRepository{detail: UserDetailRecord{UserListRecord: UserListRecord{ID: userID, Username: "old.name"}}}
	svc := usernameTestService(repo, now)

	if _, err := svc.ChangeSelfUsername(context.Background(), userID, dto.UpdateUsernameRequest{Username: " New.Name "}, UpdateUserMetadata{ActorUserID: userID}); err != nil {
		t.Fatalf("error = %v", err)
	}
	if repo.updated.Username == nil || *repo.updated.Username != "new.name" {
		t.Fatalf("updated = %#v", repo.updated)
	}
	if repo.updated.UsernameChangedAt == nil || !repo.updated.UsernameChangedAt.Equal(now) {
		t.Fatalf("UsernameChangedAt = %v, want %v", repo.updated.UsernameChangedAt, now)
	}
}

func TestChangeSelfUsernameAfterCooldownAllowed(t *testing.T) {
	userID := "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"
	now := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	changedAt := now.Add(-UsernameChangeCooldown)
	repo := &fakeUserListRepository{detail: UserDetailRecord{
		UserListRecord:    UserListRecord{ID: userID, Username: "old.name"},
		UsernameChangedAt: &changedAt,
	}}
	svc := usernameTestService(repo, now)
	if _, err := svc.ChangeSelfUsername(context.Background(), userID, dto.UpdateUsernameRequest{Username: "new.name"}, UpdateUserMetadata{}); err != nil {
		t.Fatalf("error = %v", err)
	}
	if !repo.updateCalled {
		t.Fatal("UpdateUser should be called")
	}
}

func TestChangeSelfUsernameCaseOnlyIsNoop(t *testing.T) {
	userID := "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"
	now := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	changedAt := now.Add(-time.Hour)
	repo := &fakeUserListRepository{detail: UserDetailRecord{
		UserListRecord:    UserListRecord{ID: userID, Username: "Budi"},
		UsernameChangedAt: &changedAt,
	}}
	svc := usernameTestService(repo, now)

	// "Budi" is grandfathered (too short for the new pattern) and still in cooldown: both must be skipped.
	if _, err := svc.ChangeSelfUsername(context.Background(), userID, dto.UpdateUsernameRequest{Username: "budi"}, UpdateUserMetadata{}); err != nil {
		t.Fatalf("error = %v", err)
	}
	if repo.updateCalled {
		t.Fatal("UpdateUser must not be called for a case-only change")
	}
}

func TestChangeSelfUsernameRejectsInvalidAndReserved(t *testing.T) {
	userID := "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"
	repo := &fakeUserListRepository{detail: UserDetailRecord{UserListRecord: UserListRecord{ID: userID, Username: "old.name"}}}
	svc := usernameTestService(repo, time.Now())
	for raw, code := range map[string]string{"ab": "USERNAME_INVALID", "www": "USERNAME_RESERVED"} {
		_, err := svc.ChangeSelfUsername(context.Background(), userID, dto.UpdateUsernameRequest{Username: raw}, UpdateUserMetadata{})
		var appErr *coreerrors.AppError
		if !errors.As(err, &appErr) || appErr.Code != code || appErr.Status != 422 {
			t.Fatalf("%q: error = %v, want %s 422", raw, err, code)
		}
	}
	if repo.updateCalled {
		t.Fatal("UpdateUser must not be called")
	}
}

func TestChangeSelfUsernameMapsUniqueViolation(t *testing.T) {
	userID := "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"
	repo := &fakeUserListRepository{
		detail:    UserDetailRecord{UserListRecord: UserListRecord{ID: userID, Username: "old.name"}},
		updateErr: &pgconn.PgError{Code: "23505", ConstraintName: "idx_users_username_active_unique"},
	}
	svc := usernameTestService(repo, time.Now())
	_, err := svc.ChangeSelfUsername(context.Background(), userID, dto.UpdateUsernameRequest{Username: "taken.name"}, UpdateUserMetadata{})
	var appErr *coreerrors.AppError
	if !errors.As(err, &appErr) || appErr.Code != "USER_USERNAME_ALREADY_EXISTS" || appErr.Status != 409 {
		t.Fatalf("error = %v", err)
	}
}

func TestAdminUpdateUsernameValidatesButNoCooldown(t *testing.T) {
	userID := "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"
	now := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	yesterday := now.Add(-24 * time.Hour)
	repo := &fakeUserListRepository{detail: UserDetailRecord{
		UserListRecord:    UserListRecord{ID: userID, Username: "old.name"},
		UsernameChangedAt: &yesterday,
	}}
	svc := usernameTestService(repo, now)

	good := "New.Name"
	if _, err := svc.UpdateUser(context.Background(), userID, dto.UpdateUserRequest{Username: &good}, UpdateUserMetadata{}); err != nil {
		t.Fatalf("error = %v", err)
	}
	if repo.updated.Username == nil || *repo.updated.Username != "new.name" {
		t.Fatalf("updated = %#v", repo.updated)
	}
	if repo.updated.UsernameChangedAt != nil {
		t.Fatal("admin update must not touch username_changed_at")
	}

	bad := "ab"
	_, err := svc.UpdateUser(context.Background(), userID, dto.UpdateUserRequest{Username: &bad}, UpdateUserMetadata{})
	var appErr *coreerrors.AppError
	if !errors.As(err, &appErr) || appErr.Code != "USERNAME_INVALID" {
		t.Fatalf("error = %v, want USERNAME_INVALID", err)
	}
}

func TestAdminUpdateKeepsGrandfatheredUsername(t *testing.T) {
	userID := "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"
	repo := &fakeUserListRepository{detail: UserDetailRecord{UserListRecord: UserListRecord{ID: userID, Username: "Bu"}}}
	svc := usernameTestService(repo, time.Now())
	same := "bu"
	if _, err := svc.UpdateUser(context.Background(), userID, dto.UpdateUserRequest{Username: &same}, UpdateUserMetadata{}); err != nil {
		t.Fatalf("error = %v", err)
	}
}

type fakeCurrentOrganizationProvider struct {
	value     any
	err       error
	userID    string
	sessionID string
}

func (f *fakeCurrentOrganizationProvider) CurrentOrganization(_ context.Context, userID, sessionID string) (any, error) {
	f.userID = userID
	f.sessionID = sessionID
	return f.value, f.err
}

func TestGetMeIncludesAccountFields(t *testing.T) {
	userID := "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"
	now := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	changedAt := now.Add(-10 * 24 * time.Hour)
	repo := &fakeUserListRepository{detail: UserDetailRecord{
		UserListRecord:    UserListRecord{ID: userID, Username: "old.name"},
		UsernameChangedAt: &changedAt,
		HasPassword:       false,
	}}
	provider := &fakeCurrentOrganizationProvider{value: map[string]any{"is_current": true}}
	svc := usernameTestService(repo, now)
	svc.SetCurrentOrganizationProvider(provider)

	me, err := svc.GetMe(context.Background(), userID, "session-1")
	if err != nil {
		t.Fatalf("GetMe() error = %v", err)
	}
	if me.HasPassword {
		t.Fatal("has_password must be false for empty hash")
	}
	want := changedAt.Add(UsernameChangeCooldown).Format(time.RFC3339)
	if me.UsernameChangeAvailableAt == nil || *me.UsernameChangeAvailableAt != want {
		t.Fatalf("username_change_available_at = %v, want %s", me.UsernameChangeAvailableAt, want)
	}
	if m, ok := me.CurrentOrganization.(map[string]any); !ok || m["is_current"] != true {
		t.Fatalf("current_organization = %#v", me.CurrentOrganization)
	}
	if provider.userID != userID || provider.sessionID != "session-1" {
		t.Fatalf("provider args = %q %q", provider.userID, provider.sessionID)
	}

	// Cooldown sudah lewat -> null; belum pernah ganti -> null.
	old := now.Add(-UsernameChangeCooldown - time.Hour)
	repo.detail.UsernameChangedAt = &old
	me, _ = svc.GetMe(context.Background(), userID, "session-1")
	if me.UsernameChangeAvailableAt != nil {
		t.Fatalf("expected nil after cooldown, got %v", *me.UsernameChangeAvailableAt)
	}
	repo.detail.UsernameChangedAt = nil
	me, _ = svc.GetMe(context.Background(), userID, "session-1")
	if me.UsernameChangeAvailableAt != nil {
		t.Fatal("expected nil when never changed")
	}
}

func TestGetMeWithoutOrganization(t *testing.T) {
	userID := "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b"
	repo := &fakeUserListRepository{detail: UserDetailRecord{UserListRecord: UserListRecord{ID: userID}, HasPassword: true}}
	svc := NewUserService(repo)
	svc.SetCurrentOrganizationProvider(&fakeCurrentOrganizationProvider{})

	me, err := svc.GetMe(context.Background(), userID, "s")
	if err != nil {
		t.Fatalf("GetMe() error = %v", err)
	}
	raw, _ := json.Marshal(me)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if v, ok := out["current_organization"]; !ok || v != nil {
		t.Fatalf("current_organization = %v (present=%v), want null", v, ok)
	}
	if out["has_password"] != true || out["username_change_available_at"] != nil {
		t.Fatalf("json = %s", raw)
	}
	if out["id"] != userID {
		t.Fatalf("embedded fields must stay flat: %s", raw)
	}

	// provider error tidak menggagalkan GetMe
	svc.SetCurrentOrganizationProvider(&fakeCurrentOrganizationProvider{err: errors.New("boom")})
	me, err = svc.GetMe(context.Background(), userID, "s")
	if err != nil || me.CurrentOrganization != nil {
		t.Fatalf("provider error must degrade to null, got %v / %v", err, me.CurrentOrganization)
	}
}

func TestListIdentities(t *testing.T) {
	linked := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	repo := &fakeUserListRepository{identities: []IdentityRecord{{Provider: "google", ProviderEmail: "a@b.c", CreatedAt: linked}}}
	svc := NewUserService(repo)
	got, err := svc.ListIdentities(context.Background(), "7ea7b1cb-04eb-456a-a19f-e41d590d2a3b")
	if err != nil || len(got) != 1 || got[0].Provider != "google" || got[0].ProviderEmail != "a@b.c" || got[0].LinkedAt != linked.Format(time.RFC3339) {
		t.Fatalf("got %#v err %v", got, err)
	}
}

func (r *fakeUserListRepository) ListIdentities(_ context.Context, _ string) ([]IdentityRecord, error) {
	return r.identities, nil
}
