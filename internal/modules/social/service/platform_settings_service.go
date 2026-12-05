package service

import (
	"context"
	"sync"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

// platformSettingsTTL bounds how long a changed setting takes to reach other API
// processes; the process that saved it sees the new value at once.
const platformSettingsTTL = 30 * time.Second

// PlatformSettingsStore persists social_platform_settings (repository.PlatformSettingsRepository).
type PlatformSettingsStore interface {
	Get(ctx context.Context) (domain.PlatformSettings, error)
	// SetEditWindow saves the window and writes the audit row atomically.
	SetEditWindow(ctx context.Context, minutes int, actorID string, now time.Time) (domain.PlatformSettings, error)
}

// PlatformSettingsService serves the super admin settings of the social module
// with a short in-process cache.
type PlatformSettingsService struct {
	store PlatformSettingsStore
	clock func() time.Time

	mu       sync.Mutex
	cached   domain.PlatformSettings
	cachedAt time.Time
	valid    bool
}

func NewPlatformSettingsService(store PlatformSettingsStore, clock func() time.Time) *PlatformSettingsService {
	if clock == nil {
		clock = time.Now
	}
	return &PlatformSettingsService{store: store, clock: clock}
}

// Get returns the settings, from the cache when it is fresh.
func (s *PlatformSettingsService) Get(ctx context.Context) (domain.PlatformSettings, error) {
	now := s.clock()
	s.mu.Lock()
	if s.valid && now.Sub(s.cachedAt) < platformSettingsTTL {
		v := s.cached
		s.mu.Unlock()
		return v, nil
	}
	s.mu.Unlock()
	v, err := s.store.Get(ctx)
	if err != nil {
		return domain.PlatformSettings{}, err
	}
	s.remember(v, now)
	return v, nil
}

// EditWindowMinutes implements EditWindowSource.
func (s *PlatformSettingsService) EditWindowMinutes(ctx context.Context) (int, error) {
	v, err := s.Get(ctx)
	if err != nil {
		return 0, err
	}
	return v.PostEditWindowMinutes, nil
}

// SetEditWindow stores a new edit window (0..MaxPostEditWindowMinutes).
func (s *PlatformSettingsService) SetEditWindow(ctx context.Context, minutes int, actorID string) (domain.PlatformSettings, error) {
	if minutes < 0 || minutes > domain.MaxPostEditWindowMinutes {
		return domain.PlatformSettings{}, domain.ErrPlatformSettingInvalid
	}
	now := s.clock()
	v, err := s.store.SetEditWindow(ctx, minutes, actorID, now.UTC())
	if err != nil {
		return domain.PlatformSettings{}, err
	}
	s.remember(v, now)
	return v, nil
}

func (s *PlatformSettingsService) remember(v domain.PlatformSettings, at time.Time) {
	s.mu.Lock()
	s.cached, s.cachedAt, s.valid = v, at, true
	s.mu.Unlock()
}
