package service

import (
	"context"
	"net/http"

	coreerrors "zyad.cloud/internal/core/errors"
)

const superAdminRoleSlug = "super_admin"

// protectedStaffRoleSlugs are the global roles whose holders only a super admin may modify.
var protectedStaffRoleSlugs = map[string]struct{}{
	superAdminRoleSlug:   {},
	"platform_support":   {},
	"platform_sales":     {},
	"platform_finance":   {},
	"platform_marketing": {},
}

// GlobalRoleLister returns the slugs of roles assigned to a user with no organization scope.
type GlobalRoleLister interface {
	GlobalRoleSlugs(ctx context.Context, userID string) ([]string, error)
}

// PlatformStaffGuard stops non-super-admins from changing platform staff accounts.
type PlatformStaffGuard struct {
	roles GlobalRoleLister
}

func NewPlatformStaffGuard(roles GlobalRoleLister) *PlatformStaffGuard {
	return &PlatformStaffGuard{roles: roles}
}

// CheckTarget returns PLATFORM_STAFF_PROTECTED when the target holds a platform staff role and the
// actor is not a super admin. Actor == target is not exempt. Lookup errors are returned as-is (fail closed).
func (g *PlatformStaffGuard) CheckTarget(ctx context.Context, actorUserID, targetUserID string) error {
	targetRoles, err := g.roles.GlobalRoleSlugs(ctx, targetUserID)
	if err != nil {
		return err
	}
	if !hasProtectedRole(targetRoles) {
		return nil
	}
	actorRoles, err := g.roles.GlobalRoleSlugs(ctx, actorUserID)
	if err != nil {
		return err
	}
	for _, slug := range actorRoles {
		if slug == superAdminRoleSlug {
			return nil
		}
	}
	return coreerrors.New("PLATFORM_STAFF_PROTECTED", "platform staff accounts can only be changed by a super admin", http.StatusForbidden)
}

func hasProtectedRole(slugs []string) bool {
	for _, slug := range slugs {
		if _, ok := protectedStaffRoleSlugs[slug]; ok {
			return true
		}
	}
	return false
}
