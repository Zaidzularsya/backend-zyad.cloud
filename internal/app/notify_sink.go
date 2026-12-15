package app

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/jackc/pgx/v5"

	inboxdomain "zyad.cloud/internal/modules/inbox/domain"
	inboxservice "zyad.cloud/internal/modules/inbox/service"
	"zyad.cloud/internal/platform/database"
)

// lateNotifySink is an inbox Sink bound after construction: the social services
// are built before the messaging module that owns the inbox service. Until Bind
// is called (or when the feed is off and it is never called) it drops entries.
type lateNotifySink struct {
	target atomic.Pointer[inboxservice.InboxService]
}

var _ inboxservice.Sink = (*lateNotifySink)(nil)

// Bind sets the live inbox service; a nil service is ignored (no typed-nil sink).
func (s *lateNotifySink) Bind(inbox *inboxservice.InboxService) {
	if inbox != nil {
		s.target.Store(inbox)
	}
}

func (s *lateNotifySink) Notify(ctx context.Context, e inboxdomain.Entry) {
	if t := s.target.Load(); t != nil {
		t.Notify(ctx, e)
	}
}

// orgNameLookup reads organizations.name for the lead-assigned notification.
type orgNameLookup struct {
	db *database.Pool
}

func (l orgNameLookup) OrganizationName(ctx context.Context, organizationID string) (string, error) {
	var name string
	err := l.db.QueryRow(ctx, `SELECT name FROM organizations WHERE id = $1::uuid`, organizationID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return name, err
}
