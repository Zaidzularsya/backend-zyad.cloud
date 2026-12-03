package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

type fakeAlertStore struct {
	active, quarantine int64
	recorded           map[string]bool
	deleted            int
}

func (f *fakeAlertStore) StorageUsage(context.Context) (int64, int64, error) {
	return f.active, f.quarantine, nil
}

func (f *fakeAlertStore) RecordStorageAlert(_ context.Context, threshold int, date time.Time) (bool, error) {
	if f.recorded == nil {
		f.recorded = map[string]bool{}
	}
	key := date.Format("2006-01-02") + "/" + string(rune('0'+threshold/10))
	if f.recorded[key] {
		return false, nil
	}
	f.recorded[key] = true
	return true, nil
}

func (f *fakeAlertStore) DeleteStorageAlert(_ context.Context, threshold int, date time.Time) error {
	f.deleted++
	delete(f.recorded, date.Format("2006-01-02")+"/"+string(rune('0'+threshold/10)))
	return nil
}

type fakeAlertNotifier struct {
	thresholds []int
	usage      []domain.StorageUsage
	err        error
}

func (f *fakeAlertNotifier) StorageWarning(_ context.Context, threshold int, u domain.StorageUsage) error {
	if f.err != nil {
		return f.err
	}
	f.thresholds, f.usage = append(f.thresholds, threshold), append(f.usage, u)
	return nil
}

func newAlerter(store *fakeAlertStore, n *fakeAlertNotifier, cap int64) *StorageAlerter {
	return NewStorageAlerter(store, n, cap, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestStorageAlertOncePerThresholdPerDay(t *testing.T) {
	const cap = 1000
	store, n := &fakeAlertStore{active: 700, quarantine: 150}, &fakeAlertNotifier{}
	a := newAlerter(store, n, cap)
	ctx := context.Background()
	day1 := time.Date(2026, 12, 3, 3, 0, 0, 0, time.UTC)

	// 85%: one email, threshold 80.
	if err := a.RunOnce(ctx, day1); err != nil {
		t.Fatal(err)
	}
	if len(n.thresholds) != 1 || n.thresholds[0] != 80 {
		t.Fatalf("85%%: thresholds = %v, want [80]", n.thresholds)
	}
	if u := n.usage[0]; u.ActiveBytes != 700 || u.QuarantineBytes != 150 || u.TotalBytes != 850 || u.CapBytes != cap {
		t.Fatalf("usage = %+v", u)
	}
	// Same day, same level: nothing.
	if err := a.RunOnce(ctx, day1.Add(15*time.Minute)); err != nil || len(n.thresholds) != 1 {
		t.Fatalf("repeat: err=%v thresholds=%v", err, n.thresholds)
	}
	// 92% the same day: one email, threshold 90 (not 80 again).
	store.active = 770
	if err := a.RunOnce(ctx, day1.Add(time.Hour)); err != nil || len(n.thresholds) != 2 || n.thresholds[1] != 90 {
		t.Fatalf("92%%: err=%v thresholds=%v", err, n.thresholds)
	}
	if err := a.RunOnce(ctx, day1.Add(2*time.Hour)); err != nil || len(n.thresholds) != 2 {
		t.Fatalf("92%% repeat: err=%v thresholds=%v", err, n.thresholds)
	}
	// Next WIB day at 92%: one more email.
	if err := a.RunOnce(ctx, day1.Add(24*time.Hour)); err != nil || len(n.thresholds) != 3 || n.thresholds[2] != 90 {
		t.Fatalf("next day: err=%v thresholds=%v", err, n.thresholds)
	}
}

func TestStorageAlertDayIsWIB(t *testing.T) {
	store, n := &fakeAlertStore{active: 850}, &fakeAlertNotifier{}
	a := newAlerter(store, n, 1000)
	ctx := context.Background()
	// 16:30 UTC and 17:30 UTC on 3 Dec are 23:30 WIB 3 Dec and 00:30 WIB 4 Dec: two alert days.
	_ = a.RunOnce(ctx, time.Date(2026, 12, 3, 16, 30, 0, 0, time.UTC))
	_ = a.RunOnce(ctx, time.Date(2026, 12, 3, 17, 30, 0, 0, time.UTC))
	if len(n.thresholds) != 2 {
		t.Fatalf("thresholds = %v, want one email per WIB day", n.thresholds)
	}
}

func TestStorageAlertBelowThresholdOrNoCap(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 3, 3, 0, 0, 0, time.UTC)
	store, n := &fakeAlertStore{active: 790}, &fakeAlertNotifier{}
	if err := newAlerter(store, n, 1000).RunOnce(ctx, now); err != nil || len(n.thresholds) != 0 || len(store.recorded) != 0 {
		t.Fatalf("79%%: err=%v thresholds=%v recorded=%v", err, n.thresholds, store.recorded)
	}
	store.active = 1 << 40
	if err := newAlerter(store, n, 0).RunOnce(ctx, now); err != nil || len(n.thresholds) != 0 {
		t.Fatalf("cap 0: err=%v thresholds=%v", err, n.thresholds)
	}
}

func TestStorageAlertRetriesAfterNotifyFailure(t *testing.T) {
	store, n := &fakeAlertStore{active: 850}, &fakeAlertNotifier{err: errors.New("outbox down")}
	a := newAlerter(store, n, 1000)
	now := time.Date(2026, 12, 3, 3, 0, 0, 0, time.UTC)
	if err := a.RunOnce(context.Background(), now); err == nil {
		t.Fatal("RunOnce must return the notify error")
	}
	if store.deleted != 1 || len(store.recorded) != 0 {
		t.Fatalf("alert row must be released for retry: deleted=%d recorded=%v", store.deleted, store.recorded)
	}
	n.err = nil
	if err := a.RunOnce(context.Background(), now.Add(15*time.Minute)); err != nil || len(n.thresholds) != 1 {
		t.Fatalf("retry: err=%v thresholds=%v", err, n.thresholds)
	}
}

func TestStorageUsagePercent(t *testing.T) {
	if u := domain.NewStorageUsage(700, 150, 1000); u.TotalBytes != 850 || u.Percent == nil || *u.Percent != 85 {
		t.Fatalf("usage = %+v", u)
	}
	if u := domain.NewStorageUsage(1, 0, 3); u.Percent == nil || *u.Percent != 33.3 {
		t.Fatalf("rounding: %+v", u)
	}
	if u := domain.NewStorageUsage(5, 5, 0); u.Percent != nil {
		t.Fatalf("cap 0 must give nil percent: %+v", u)
	}
}
