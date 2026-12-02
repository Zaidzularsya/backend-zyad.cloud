package service

import (
	"context"
	"log/slog"
	"regexp"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

const (
	maxEventsPerCall = 100
	maxDwellMS       = 3_600_000
	// Partition maintenance window (spec §6.13): current month + 2 ahead,
	// keep 12 months.
	partitionMonthsAhead = 2
	partitionRetainMonth = 12
)

// eventSurfaces lists the feed surfaces the app may report from; anything else rejects the batch.
var eventSurfaces = map[string]bool{
	"global": true, "following": true, "region": true, "saved": true, "profile": true, "page": true,
}

var eventUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// EventStore is the event persistence (repository.EventRepository).
type EventStore interface {
	Insert(ctx context.Context, events []domain.Event) error
	EnsurePartitions(ctx context.Context, now time.Time, monthsAhead, retainMonths int) (created, dropped []string, err error)
}

// EventInput is one client-reported event.
type EventInput struct {
	PostID  string
	Type    string
	Surface string
	DwellMS *int
}

// EventService records client events (Record) and is the real EventSink for
// server-side events (Emit).
type EventService struct {
	store EventStore
	clock func() time.Time
}

func NewEventService(store EventStore, clock func() time.Time) *EventService {
	if clock == nil {
		clock = time.Now
	}
	return &EventService{store: store, clock: clock}
}

// Record validates the whole batch first; one bad event rejects it all.
// Clients may only report impression/view; like/unlike/comment are server-written.
func (s *EventService) Record(ctx context.Context, userID string, in []EventInput) error {
	if len(in) > maxEventsPerCall {
		return domain.ErrEventInvalid
	}
	if len(in) == 0 {
		return nil
	}
	now := s.clock().UTC()
	events := make([]domain.Event, 0, len(in))
	for _, e := range in {
		if !eventUUID.MatchString(e.PostID) || !eventSurfaces[e.Surface] {
			return domain.ErrEventInvalid
		}
		switch e.Type {
		case "impression":
			if e.DwellMS != nil {
				return domain.ErrEventInvalid
			}
		case "view":
			if e.DwellMS != nil && (*e.DwellMS < 0 || *e.DwellMS > maxDwellMS) {
				return domain.ErrEventInvalid
			}
		default:
			return domain.ErrEventInvalid
		}
		uid := userID
		events = append(events, domain.Event{UserID: &uid, PostID: e.PostID, Type: e.Type, Surface: e.Surface, DwellMS: e.DwellMS, CreatedAt: now})
	}
	return s.store.Insert(ctx, events)
}

// Emit implements EventSink: failures are logged, never returned.
func (s *EventService) Emit(ctx context.Context, e domain.Event) {
	if err := s.store.Insert(ctx, []domain.Event{e}); err != nil {
		slog.WarnContext(ctx, "social event emit failed", "type", e.Type, "error", err)
	}
}

// MaintainPartitions is the daily worker job body (wired in the worker, Task 9).
func (s *EventService) MaintainPartitions(ctx context.Context) (created, dropped []string, err error) {
	return s.store.EnsurePartitions(ctx, s.clock(), partitionMonthsAhead, partitionRetainMonth)
}
