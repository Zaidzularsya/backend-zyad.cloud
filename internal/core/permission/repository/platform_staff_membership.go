package repository

import (
	"context"

	"github.com/jackc/pgx/v5/pgconn"
)

// Execer is satisfied by both *database.Pool and pgx.Tx.
type Execer interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

// EnsurePlatformStaffMembership gives a user who holds a global super_admin or platform_* role an
// active membership in the platform organization. Console endpoints resolve the platform tenant
// context from that membership, so a staff role without it is unusable. Idempotent: an existing
// active membership is left untouched (no version bump); a suspended/removed one is reactivated.
// Revoking the role does not remove the membership.
func EnsurePlatformStaffMembership(ctx context.Context, db Execer, userID string) error {
	_, err := db.Exec(ctx, `
		INSERT INTO organization_memberships (organization_id, user_id, status, is_owner, accepted_at, created_at, updated_at)
		SELECT o.id, $1::uuid, 'active', false, now(), now(), now()
		FROM organizations o
		WHERE o.type = 'platform' AND o.deleted_at IS NULL
		  AND EXISTS (
			SELECT 1
			FROM user_roles ur
			JOIN roles r ON r.id = ur.role_id
			WHERE ur.user_id = $1::uuid
			  AND ur.organization_id IS NULL
			  AND (r.slug = 'super_admin' OR r.slug LIKE 'platform\_%')
		  )
		ORDER BY o.created_at
		LIMIT 1
		ON CONFLICT (user_id, organization_id)
		DO UPDATE SET
			status = 'active',
			accepted_at = COALESCE(organization_memberships.accepted_at, now()),
			removed_at = NULL,
			suspended_at = NULL,
			updated_at = now()
		WHERE organization_memberships.status <> 'active' OR organization_memberships.removed_at IS NOT NULL
	`, userID)
	return err
}
