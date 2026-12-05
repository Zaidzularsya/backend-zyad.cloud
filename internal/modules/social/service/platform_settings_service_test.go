package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

type fakePlatformSettingsStore struct {
	s       domain.PlatformSettings
	gets    int
	sets    []int
	actor   string
	getErr  error
	setTime time.Time
}

func (f *fakePlatformSettingsStore) Get(context.Context) (domain.PlatformSettings, error) {
	f.gets++
	return f.s, f.getErr
}

func (f *fakePlatformSettingsStore) SetEditWindow(_ context.Context, minutes int, actor string, now time.Time) (domain.PlatformSettings, error) {
	f.sets = append(f.sets, minutes)
	f.actor, f.setTime = actor, now
	f.s.PostEditWindowMinutes = minutes
	return f.s, nil
}

func TestPlatformSettingsCachesEditWindow(t *testing.T) {
	now := feedNow
	store := &fakePlatformSettingsStore{s: domain.PlatformSettings{PostEditWindowMinutes: 10}}
	svc := NewPlatformSettingsService(store, func() time.Time { return now })
	for range 3 {
		if m, err := svc.EditWindowMinutes(context.Background()); err != nil || m != 10 {
			t.Fatalf("minutes = %d, err = %v", m, err)
		}
	}
	if store.gets != 1 {
		t.Fatalf("store reads = %d, want 1 (cached)", store.gets)
	}
	now = now.Add(31 * time.Second)
	if _, err := svc.EditWindowMinutes(context.Background()); err != nil || store.gets != 2 {
		t.Fatalf("after TTL reads = %d, err = %v", store.gets, err)
	}
}

func TestPlatformSettingsSetValidatesAndRefreshesCache(t *testing.T) {
	store := &fakePlatformSettingsStore{}
	svc := NewPlatformSettingsService(store, func() time.Time { return feedNow })
	for _, bad := range []int{-1, domain.MaxPostEditWindowMinutes + 1} {
		if _, err := svc.SetEditWindow(context.Background(), bad, feedUser); !errors.Is(err, domain.ErrPlatformSettingInvalid) {
			t.Fatalf("SetEditWindow(%d) err = %v", bad, err)
		}
	}
	if _, err := svc.EditWindowMinutes(context.Background()); err != nil {
		t.Fatal(err)
	}
	s, err := svc.SetEditWindow(context.Background(), 60, feedUser)
	if err != nil || s.PostEditWindowMinutes != 60 || store.actor != feedUser || store.setTime.Location() != time.UTC {
		t.Fatalf("set = %+v err %v actor %q", s, err, store.actor)
	}
	if m, _ := svc.EditWindowMinutes(context.Background()); m != 60 {
		t.Fatalf("cached minutes after set = %d, want 60", m)
	}
}

func TestPlatformSettingsGetErrorNotCached(t *testing.T) {
	boom := errors.New("down")
	store := &fakePlatformSettingsStore{getErr: boom}
	svc := NewPlatformSettingsService(store, func() time.Time { return feedNow })
	if _, err := svc.EditWindowMinutes(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	store.getErr = nil
	if _, err := svc.EditWindowMinutes(context.Background()); err != nil || store.gets != 2 {
		t.Fatalf("retry reads = %d err %v", store.gets, err)
	}
}
