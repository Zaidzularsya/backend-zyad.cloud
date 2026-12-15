package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/database"
)

// PageRepository reads/writes social_pages (global table, no RLS). Every call
// is keyed by an organization id taken from the verified tenant context.
type PageRepository struct {
	db *database.Pool
}

func NewPageRepository(db *database.Pool) *PageRepository {
	return &PageRepository{db: db}
}

const pageColumns = `organization_id::text, status, display_name, logo_url, service_area_codes,
	COALESCE(activated_at, created_at), refreshed_at`

func scanPage(row pgx.Row) (domain.Page, error) {
	var p domain.Page
	if err := row.Scan(&p.OrganizationID, &p.Status, &p.DisplayName, &p.LogoURL, &p.ServiceAreaCodes, &p.ActivatedAt, &p.RefreshedAt); err != nil {
		return domain.Page{}, err
	}
	if p.ServiceAreaCodes == nil {
		p.ServiceAreaCodes = []string{}
	}
	return p, nil
}

// Upsert activates the page and stores the snapshot. activated_by/activated_at
// only change when the page was not active before, so a refresh keeps them.
func (r *PageRepository) Upsert(ctx context.Context, orgID, actorID string, snap domain.PageSnapshot, now time.Time) (domain.Page, error) {
	codes := snap.ServiceAreaCodes
	if codes == nil {
		codes = []string{}
	}
	p, err := scanPage(r.db.QueryRow(ctx, `
		INSERT INTO social_pages (organization_id, status, display_name, logo_url, service_area_codes,
		                          activated_by, activated_at, refreshed_at, created_at, updated_at)
		VALUES ($1::uuid, 'active', $2, $3, $4::text[], $5::uuid, $6, $6, $6, $6)
		ON CONFLICT (organization_id) DO UPDATE SET
			display_name       = EXCLUDED.display_name,
			logo_url           = EXCLUDED.logo_url,
			service_area_codes = EXCLUDED.service_area_codes,
			activated_by       = CASE WHEN social_pages.status = 'active' THEN social_pages.activated_by ELSE EXCLUDED.activated_by END,
			activated_at       = CASE WHEN social_pages.status = 'active' THEN social_pages.activated_at ELSE EXCLUDED.activated_at END,
			deactivated_at     = NULL,
			status             = 'active',
			refreshed_at       = EXCLUDED.refreshed_at,
			updated_at         = EXCLUDED.updated_at
		RETURNING `+pageColumns,
		orgID, snap.DisplayName, snap.LogoURL, codes, actorID, now))
	if err != nil {
		return domain.Page{}, fmt.Errorf("upsert social page: %w", err)
	}
	return p, nil
}

// Deactivate is idempotent; a missing row is ErrPageNotFound.
func (r *PageRepository) Deactivate(ctx context.Context, orgID string, now time.Time) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE social_pages
		SET status = 'inactive',
		    deactivated_at = CASE WHEN status = 'active' THEN $2 ELSE deactivated_at END,
		    updated_at = CASE WHEN status = 'active' THEN $2 ELSE updated_at END
		WHERE organization_id = $1::uuid`, orgID, now)
	if err != nil {
		return fmt.Errorf("deactivate social page: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPageNotFound
	}
	return nil
}

func (r *PageRepository) Get(ctx context.Context, orgID string) (domain.Page, error) {
	p, err := scanPage(r.db.QueryRow(ctx, `SELECT `+pageColumns+` FROM social_pages WHERE organization_id = $1::uuid`, orgID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Page{}, domain.ErrPageNotFound
	}
	if err != nil {
		return domain.Page{}, fmt.Errorf("get social page: %w", err)
	}
	return p, nil
}

// RefreshSnapshot rewrites the snapshot of an active page (used on every page
// post). It never reactivates: an inactive page stays inactive.
func (r *PageRepository) RefreshSnapshot(ctx context.Context, orgID string, snap domain.PageSnapshot, now time.Time) error {
	codes := snap.ServiceAreaCodes
	if codes == nil {
		codes = []string{}
	}
	tag, err := r.db.Exec(ctx, `
		UPDATE social_pages
		SET display_name = $2, logo_url = $3, service_area_codes = $4::text[], refreshed_at = $5, updated_at = $5
		WHERE organization_id = $1::uuid AND status = 'active'`, orgID, snap.DisplayName, snap.LogoURL, codes, now)
	if err != nil {
		return fmt.Errorf("refresh social page snapshot: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPageNotActive
	}
	return nil
}
