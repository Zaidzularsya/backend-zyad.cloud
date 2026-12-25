//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	"zyad.cloud/internal/core/notification/domain"
	"zyad.cloud/internal/platform/database/testutil"
)

func TestNotificationLogPersistsEmailAction(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewNotificationLogRepository(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	withAction := domain.NotificationLog{
		EventType:   "auth.password_reset_requested",
		Channel:     domain.ChannelEmail,
		Destination: "admin@example.test",
		Subject:     "Reset",
		Body:        "Buka https://app.example.test/reset",
		ActionURL:   "https://app.example.test/reset",
		ActionLabel: "Atur ulang kata sandi",
	}
	if err := repo.CreatePending(ctx, &withAction); err != nil {
		t.Fatalf("CreatePending() error = %v", err)
	}
	got, err := repo.FindByID(ctx, withAction.ID)
	if err != nil {
		t.Fatalf("FindByID() error = %v", err)
	}
	if got.ActionURL != withAction.ActionURL || got.ActionLabel != withAction.ActionLabel {
		t.Fatalf("action = %q/%q, want %q/%q", got.ActionURL, got.ActionLabel, withAction.ActionURL, withAction.ActionLabel)
	}

	plain := domain.NotificationLog{
		EventType:   "auth.password_reset_requested",
		Channel:     domain.ChannelEmail,
		Destination: "admin@example.test",
		Subject:     "Info",
		Body:        "Tanpa tombol",
	}
	if err := repo.CreatePending(ctx, &plain); err != nil {
		t.Fatalf("CreatePending() plain error = %v", err)
	}
	got, err = repo.FindByID(ctx, plain.ID)
	if err != nil {
		t.Fatalf("FindByID() plain error = %v", err)
	}
	if got.ActionURL != "" || got.ActionLabel != "" {
		t.Fatalf("plain action = %q/%q, want empty", got.ActionURL, got.ActionLabel)
	}
}
