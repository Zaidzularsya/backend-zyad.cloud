package service

import (
	"context"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

// SuspensionChecker reports whether a user is currently suspended from social
// writes (repository.UserStateRepository). A lapsed `until` counts as active.
type SuspensionChecker interface {
	IsSuspended(ctx context.Context, userID string, now time.Time) (bool, error)
}

// requireNotSuspended is the single write guard: ErrSocialSuspended when the
// user is suspended, the checker's error (fail closed) when it cannot tell.
// A nil checker disables the guard (services built without moderation).
func requireNotSuspended(ctx context.Context, g SuspensionChecker, userID string, now time.Time) error {
	if g == nil {
		return nil
	}
	suspended, err := g.IsSuspended(ctx, userID, now.UTC())
	if err != nil {
		return err
	}
	if suspended {
		return domain.ErrSocialSuspended
	}
	return nil
}
