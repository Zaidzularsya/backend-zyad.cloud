package service

import (
	"context"
	"errors"
	"net/http"
	"testing"

	coreerrors "zyad.cloud/internal/core/errors"
)

type fakeGlobalRoles struct {
	roles map[string][]string
	err   error
}

func (f fakeGlobalRoles) GlobalRoleSlugs(_ context.Context, userID string) ([]string, error) {
	return f.roles[userID], f.err
}

func TestPlatformStaffGuard(t *testing.T) {
	roles := map[string][]string{
		"support":  {"platform_support"},
		"sales":    {"platform_sales"},
		"admin":    {"super_admin"},
		"tenant":   {},
		"finance":  {"platform_finance"},
		"marketer": {"platform_marketing"},
	}
	tests := []struct {
		name          string
		actor, target string
		listerErr     error
		wantProtected bool
		wantErr       bool
	}{
		{name: "support to tenant user", actor: "support", target: "tenant"},
		{name: "support to sales", actor: "support", target: "sales", wantProtected: true},
		{name: "support to finance", actor: "support", target: "finance", wantProtected: true},
		{name: "support to marketing", actor: "support", target: "marketer", wantProtected: true},
		{name: "support to super admin", actor: "support", target: "admin", wantProtected: true},
		{name: "super admin to support", actor: "admin", target: "support"},
		{name: "support to self", actor: "support", target: "support", wantProtected: true},
		{name: "lister error is propagated", actor: "support", target: "sales", listerErr: errors.New("db down"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			guard := NewPlatformStaffGuard(fakeGlobalRoles{roles: roles, err: tt.listerErr})
			err := guard.CheckTarget(context.Background(), tt.actor, tt.target)
			if tt.wantProtected {
				var appErr *coreerrors.AppError
				if !errors.As(err, &appErr) || appErr.Code != "PLATFORM_STAFF_PROTECTED" || appErr.Status != http.StatusForbidden {
					t.Fatalf("err = %#v, want PLATFORM_STAFF_PROTECTED 403", err)
				}
				return
			}
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				var appErr *coreerrors.AppError
				if errors.As(err, &appErr) && appErr.Code == "PLATFORM_STAFF_PROTECTED" {
					t.Fatalf("lister error must not be reported as protected: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
		})
	}
}
