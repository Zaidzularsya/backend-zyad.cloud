package service

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"zyad.cloud/internal/core/businesstime"
	"zyad.cloud/internal/modules/social/domain"
)

// Storage warning thresholds, percent of SOCIAL_MEDIA_TOTAL_CAP_BYTES (highest first).
var storageAlertThresholds = []int{90, 80}

// StorageAlertStore is the usage read and the (threshold, day) dedup table
// (repository.ModerationRepository).
type StorageAlertStore interface {
	StorageUsage(ctx context.Context) (active, quarantine int64, err error)
	RecordStorageAlert(ctx context.Context, threshold int, date time.Time) (bool, error)
	DeleteStorageAlert(ctx context.Context, threshold int, date time.Time) error
}

// StorageNotifier emails the super admins (adapter in internal/app).
type StorageNotifier interface {
	StorageWarning(ctx context.Context, threshold int, usage domain.StorageUsage) error
}

// StorageAlerter warns the super admins when social media storage passes 80%
// or 90% of the cap: at most one email per threshold per WIB day.
type StorageAlerter struct {
	store    StorageAlertStore
	notifier StorageNotifier
	capBytes int64
	log      *slog.Logger
}

func NewStorageAlerter(store StorageAlertStore, notifier StorageNotifier, capBytes int64, log *slog.Logger) *StorageAlerter {
	if log == nil {
		log = slog.Default()
	}
	return &StorageAlerter{store: store, notifier: notifier, capBytes: capBytes, log: log}
}

// RunOnce sends the warning for the highest threshold currently crossed, unless
// it was already sent today. With no cap configured it does nothing. When the
// notification fails the dedup row is released so the next run retries.
func (a *StorageAlerter) RunOnce(ctx context.Context, now time.Time) error {
	if a.capBytes <= 0 {
		return nil
	}
	active, quarantine, err := a.store.StorageUsage(ctx)
	if err != nil {
		return err
	}
	usage := domain.NewStorageUsage(active, quarantine, a.capBytes)
	// Integer math: total * 100 >= cap * threshold, no float edge at exactly 80%/90%.
	threshold := 0
	for _, t := range storageAlertThresholds {
		if usage.TotalBytes*100 >= a.capBytes*int64(t) {
			threshold = t
			break
		}
	}
	if threshold == 0 {
		return nil
	}
	date := businesstime.DayOf(now)
	isNew, err := a.store.RecordStorageAlert(ctx, threshold, date)
	if err != nil || !isNew {
		return err
	}
	if err := a.notifier.StorageWarning(ctx, threshold, usage); err != nil {
		if delErr := a.store.DeleteStorageAlert(ctx, threshold, date); delErr != nil {
			a.log.ErrorContext(ctx, "release storage alert after failed notification", "threshold", threshold, "error", delErr)
		}
		return fmt.Errorf("send storage warning at %d%%: %w", threshold, err)
	}
	a.log.WarnContext(ctx, "social media storage warning sent", "threshold", threshold, "total_bytes", usage.TotalBytes, "cap_bytes", usage.CapBytes)
	return nil
}
