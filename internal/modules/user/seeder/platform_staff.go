package seeder

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/core/auth"
	"zyad.cloud/internal/platform/database"
)

const minStaffPasswordLength = 12

var (
	ErrStaffPasswordRequired        = errors.New("SEED_STAFF_PASSWORD wajib diisi minimal 12 karakter")
	ErrStaffSeedRefusedInProduction = errors.New("seed platform-staff ditolak di production")
)

type PlatformStaffSeedConfig struct {
	Password      string
	ResetPassword bool
	AppEnv        string
}

type PlatformStaffResult struct {
	Email    string
	RoleSlug string
	UserID   string
	Created  bool
}

type platformStaffAccount struct {
	Email    string
	Name     string
	RoleSlug string
}

// Urutan tetap; hanya untuk lokal/DEV.
var platformStaffAccounts = []platformStaffAccount{
	{"staf.support@zyad.test", "Staf Support", "platform_support"},
	{"staf.sales@zyad.test", "Staf Sales", "platform_sales"},
	{"staf.finance@zyad.test", "Staf Finance", "platform_finance"},
	{"staf.marketing@zyad.test", "Staf Marketing", "platform_marketing"},
}

func SeedPlatformStaff(ctx context.Context, db *database.Pool, cfg PlatformStaffSeedConfig) ([]PlatformStaffResult, error) {
	// Dicek sebelum menyentuh DB.
	if strings.EqualFold(strings.TrimSpace(cfg.AppEnv), "production") {
		return nil, ErrStaffSeedRefusedInProduction
	}
	if len(cfg.Password) < minStaffPasswordLength {
		return nil, ErrStaffPasswordRequired
	}
	if db == nil {
		return nil, errors.New("database pool is required")
	}

	passwordHash, err := auth.HashPassword(cfg.Password)
	if err != nil {
		return nil, fmt.Errorf("hash staff password: %w", err)
	}

	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var orgID string
	if err := tx.QueryRow(ctx, `
		SELECT id::text FROM organizations
		WHERE type = 'platform' AND deleted_at IS NULL
		ORDER BY created_at LIMIT 1
	`).Scan(&orgID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errors.New("organisasi platform tidak ditemukan: jalankan seed platform-organization dulu")
		}
		return nil, fmt.Errorf("find platform organization: %w", err)
	}

	results := make([]PlatformStaffResult, 0, len(platformStaffAccounts))
	for _, acc := range platformStaffAccounts {
		var roleID string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM roles WHERE slug = $1`, acc.RoleSlug).Scan(&roleID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, fmt.Errorf("role %s tidak ditemukan: jalankan migration dulu", acc.RoleSlug)
			}
			return nil, fmt.Errorf("find role %s: %w", acc.RoleSlug, err)
		}

		userID, created, err := upsertStaffUser(ctx, tx, acc, passwordHash, cfg.ResetPassword)
		if err != nil {
			return nil, err
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO user_profiles (user_id, created_at, updated_at)
			VALUES ($1::uuid, now(), now())
			ON CONFLICT (user_id) DO NOTHING
		`, userID); err != nil {
			return nil, fmt.Errorf("create staff profile %s: %w", acc.Email, err)
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO organization_memberships (organization_id, user_id, status, is_owner, accepted_at, created_at, updated_at)
			VALUES ($1::uuid, $2::uuid, 'active', false, now(), now(), now())
			ON CONFLICT (user_id, organization_id)
			DO UPDATE SET
				status = 'active',
				accepted_at = COALESCE(organization_memberships.accepted_at, now()),
				removed_at = NULL,
				suspended_at = NULL,
				updated_at = now()
		`, orgID, userID); err != nil {
			return nil, fmt.Errorf("upsert staff membership %s: %w", acc.Email, err)
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO user_roles (user_id, role_id, assigned_by, assigned_at)
			VALUES ($1::uuid, $2::uuid, $1::uuid, now())
			ON CONFLICT (user_id, role_id) WHERE organization_id IS NULL DO NOTHING
		`, userID, roleID); err != nil {
			return nil, fmt.Errorf("assign staff role %s: %w", acc.Email, err)
		}

		results = append(results, PlatformStaffResult{Email: acc.Email, RoleSlug: acc.RoleSlug, UserID: userID, Created: created})
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return results, nil
}

func upsertStaffUser(ctx context.Context, tx pgx.Tx, acc platformStaffAccount, passwordHash string, reset bool) (string, bool, error) {
	var id string
	err := tx.QueryRow(ctx, `
		SELECT id::text FROM users
		WHERE lower(email) = lower($1) AND deleted_at IS NULL
		LIMIT 1
	`, acc.Email).Scan(&id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", false, fmt.Errorf("find staff user %s: %w", acc.Email, err)
	}

	if id != "" {
		// Password hanya diganti bila diminta eksplisit.
		if _, err := tx.Exec(ctx, `
			UPDATE users SET
				name = $2,
				status = 'active',
				email_verified_at = COALESCE(email_verified_at, now()),
				password_hash = CASE WHEN $3 THEN $4 ELSE password_hash END,
				updated_at = now()
			WHERE id = $1::uuid
		`, id, acc.Name, reset, passwordHash); err != nil {
			return "", false, fmt.Errorf("update staff user %s: %w", acc.Email, err)
		}
		return id, false, nil
	}

	if err := tx.QueryRow(ctx, `
		INSERT INTO users (name, email, password_hash, status, email_verified_at, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', now(), now(), now())
		RETURNING id::text
	`, acc.Name, acc.Email, passwordHash).Scan(&id); err != nil {
		return "", false, fmt.Errorf("create staff user %s: %w", acc.Email, err)
	}
	return id, true, nil
}
