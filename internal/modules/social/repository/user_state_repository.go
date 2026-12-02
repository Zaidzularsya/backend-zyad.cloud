package repository

import (
	"context"
	"fmt"
	"time"

	"zyad.cloud/internal/platform/database"
)

// suspendedUserSQL is true when the user in userCol is currently suspended from
// social: state 'suspended' and no end, or an end still in the future. A lapsed
// `until` counts as active again without any cleanup job.
func suspendedUserSQL(userCol string) string {
	return "EXISTS (SELECT 1 FROM social_user_states s WHERE s.user_id = " + userCol +
		" AND s.state = 'suspended' AND (s.until IS NULL OR s.until > now()))"
}

// UserStateRepository reads social_user_states (global table, no RLS).
type UserStateRepository struct {
	db *database.Pool
}

func NewUserStateRepository(db *database.Pool) *UserStateRepository {
	return &UserStateRepository{db: db}
}

// IsSuspended reports whether the user is suspended at now. It is the write
// guard of the services; read paths use suspendedUserSQL instead.
func (r *UserStateRepository) IsSuspended(ctx context.Context, userID string, now time.Time) (bool, error) {
	var suspended bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM social_user_states
		               WHERE user_id = $1::uuid AND state = 'suspended' AND (until IS NULL OR until > $2))`,
		userID, now).Scan(&suspended)
	if err != nil {
		return false, fmt.Errorf("check social suspension: %w", err)
	}
	return suspended, nil
}
