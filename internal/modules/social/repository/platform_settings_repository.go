package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/database"
)

// PlatformSettingsRepository reads/writes the single social_platform_settings
// row (super admin settings, no tenant).
type PlatformSettingsRepository struct {
	db *database.Pool
}

func NewPlatformSettingsRepository(db *database.Pool) *PlatformSettingsRepository {
	return &PlatformSettingsRepository{db: db}
}

// Get returns the settings; a missing row (never expected after the
// migration seed) reads as the defaults.
func (r *PlatformSettingsRepository) Get(ctx context.Context) (domain.PlatformSettings, error) {
	var s domain.PlatformSettings
	err := r.db.QueryRow(ctx, `
		SELECT COALESCE(MAX(post_edit_window_minutes), 0), MAX(updated_by::text), MAX(updated_at)
		FROM social_platform_settings WHERE id`).Scan(&s.PostEditWindowMinutes, &s.UpdatedBy, &s.UpdatedAt)
	if err != nil {
		return domain.PlatformSettings{}, fmt.Errorf("read social platform settings: %w", err)
	}
	return s, nil
}

// SetEditWindow stores the edit window and writes the audit row in one transaction.
func (r *PlatformSettingsRepository) SetEditWindow(ctx context.Context, minutes int, actorID string, now time.Time) (domain.PlatformSettings, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return domain.PlatformSettings{}, err
	}
	defer tx.Rollback(context.Background())

	var previous int
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE((SELECT post_edit_window_minutes FROM social_platform_settings WHERE id FOR UPDATE), 0)`).
		Scan(&previous); err != nil {
		return domain.PlatformSettings{}, fmt.Errorf("lock social platform settings: %w", err)
	}
	var s domain.PlatformSettings
	if err := tx.QueryRow(ctx, `
		INSERT INTO social_platform_settings (id, post_edit_window_minutes, updated_by, updated_at)
		VALUES (true, $1, $2::uuid, $3)
		ON CONFLICT (id) DO UPDATE SET
			post_edit_window_minutes = EXCLUDED.post_edit_window_minutes,
			updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at
		RETURNING post_edit_window_minutes, updated_by::text, updated_at`, minutes, actorID, now).
		Scan(&s.PostEditWindowMinutes, &s.UpdatedBy, &s.UpdatedAt); err != nil {
		return domain.PlatformSettings{}, fmt.Errorf("save social platform settings: %w", err)
	}
	meta, err := json.Marshal(map[string]any{
		"setting": "post_edit_window_minutes", "from": previous, "to": minutes,
	})
	if err != nil {
		return domain.PlatformSettings{}, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_logs (module, event, actor_user_id, target_type, metadata, created_at)
		VALUES ('social', $1, $2::uuid, 'social_platform_settings', $3, now())`,
		domain.AuditPlatformSettingsChanged, actorID, meta); err != nil {
		return domain.PlatformSettings{}, fmt.Errorf("audit social platform settings: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.PlatformSettings{}, err
	}
	return s, nil
}
