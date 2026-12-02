package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

const eUser = "11111111-1111-4111-8111-111111111111"
const ePost = "33333333-3333-4333-8333-333333333333"

type fakeEventStore struct {
	inserted [][]domain.Event
	err      error
}

func (f *fakeEventStore) Insert(_ context.Context, events []domain.Event) error {
	f.inserted = append(f.inserted, events)
	return f.err
}

func (f *fakeEventStore) EnsurePartitions(context.Context, time.Time, int, int) ([]string, []string, error) {
	return nil, nil, nil
}

func fixedNow() time.Time { return time.Date(2026, 11, 30, 3, 0, 0, 0, time.UTC) }

func TestRecordRejectsInvalidBatches(t *testing.T) {
	dwell := func(v int) *int { return &v }
	valid := EventInput{PostID: ePost, Type: "impression", Surface: "global"}
	cases := map[string][]EventInput{
		"client like":        {{PostID: ePost, Type: "like", Surface: "global"}},
		"bad surface":        {{PostID: ePost, Type: "view", Surface: "home"}},
		"bad post id":        {{PostID: "x", Type: "view", Surface: "global"}},
		"dwell on impress":   {{PostID: ePost, Type: "impression", Surface: "global", DwellMS: dwell(5)}},
		"negative dwell":     {{PostID: ePost, Type: "view", Surface: "global", DwellMS: dwell(-1)}},
		"dwell over an hour": {{PostID: ePost, Type: "view", Surface: "global", DwellMS: dwell(3_600_001)}},
		"one bad in batch":   {valid, {PostID: ePost, Type: "like", Surface: "global"}},
	}
	big := make([]EventInput, 101)
	for i := range big {
		big[i] = valid
	}
	cases["101 events"] = big
	for name, in := range cases {
		store := &fakeEventStore{}
		err := NewEventService(store, fixedNow).Record(context.Background(), eUser, in)
		if !errors.Is(err, domain.ErrEventInvalid) {
			t.Fatalf("%s: err = %v, want ErrEventInvalid", name, err)
		}
		if len(store.inserted) != 0 {
			t.Fatalf("%s: store written despite invalid batch", name)
		}
	}
}

func TestRecordStoresValidBatchWithUserAndTime(t *testing.T) {
	store := &fakeEventStore{}
	d := 3_600_000
	err := NewEventService(store, fixedNow).Record(context.Background(), eUser, []EventInput{
		{PostID: ePost, Type: "impression", Surface: "global"},
		{PostID: ePost, Type: "view", Surface: "profile", DwellMS: &d},
	})
	if err != nil || len(store.inserted) != 1 || len(store.inserted[0]) != 2 {
		t.Fatalf("err=%v inserted=%v", err, store.inserted)
	}
	e := store.inserted[0][1]
	if e.UserID == nil || *e.UserID != eUser || e.Surface != "profile" || e.DwellMS == nil || !e.CreatedAt.Equal(fixedNow()) {
		t.Fatalf("event = %+v", e)
	}
	if err := NewEventService(store, fixedNow).Record(context.Background(), eUser, nil); err != nil || len(store.inserted) != 1 {
		t.Fatalf("empty batch should be a no-op, err=%v", err)
	}
}

func TestEmitSwallowsStoreErrors(t *testing.T) {
	store := &fakeEventStore{err: errors.New("db down")}
	NewEventService(store, fixedNow).Emit(context.Background(), domain.Event{PostID: ePost, Type: EventLike})
	if len(store.inserted) != 1 {
		t.Fatal("Emit must attempt the insert")
	}
}

// Every feed surface the app renders (Global, Mengikuti, Wilayah, Tersimpan, profile, business page) may report events.
func TestRecordAcceptsEveryFeedSurface(t *testing.T) {
	for _, surface := range []string{"global", "following", "region", "saved", "profile", "page"} {
		store := &fakeEventStore{}
		err := NewEventService(store, fixedNow).Record(context.Background(), eUser, []EventInput{
			{PostID: ePost, Type: "impression", Surface: surface},
		})
		if err != nil || len(store.inserted) != 1 {
			t.Fatalf("surface %q: err=%v inserted=%v", surface, err, store.inserted)
		}
	}
}
