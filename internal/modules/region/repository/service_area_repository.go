package repository

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/region/domain"
	"zyad.cloud/internal/platform/database"
)

const (
	auditModuleRegion              = "region"
	auditEventServiceAreasReplaced = "service_areas_replaced"
)

// ServiceAreaRepository stores organization_service_areas (FORCE RLS). Every query runs in a
// tenant transaction and still filters organization_id explicitly.
type ServiceAreaRepository struct {
	tx *database.TenantTransactor
}

func NewServiceAreaRepository(tx *database.TenantTransactor) *ServiceAreaRepository {
	return &ServiceAreaRepository{tx: tx}
}

// List returns the organization's districts with ancestor names, ordered by province,
// regency and district name.
func (r *ServiceAreaRepository) List(ctx context.Context, scope coretenant.Context) ([]domain.RegionWithAncestors, error) {
	tx, err := r.tx.BeginForTenant(ctx, scope)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `
		SELECT `+regionColumns+`, COALESCE(p1.name, ''), COALESCE(p2.name, '')
		FROM organization_service_areas sa
		JOIN regions r ON r.code = sa.region_code
		LEFT JOIN regions p1 ON p1.code = r.parent_code
		LEFT JOIN regions p2 ON p2.code = p1.parent_code
		WHERE sa.organization_id = $1::uuid
		ORDER BY p2.name, p1.name, r.name, r.code`, scope.OrganizationID())
	if err != nil {
		return nil, fmt.Errorf("list service areas: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.RegionWithAncestors, error) {
		return scanWithAncestors(row)
	})
	if err != nil {
		return nil, fmt.Errorf("scan service areas: %w", err)
	}
	return out, tx.Commit(ctx)
}

// Replace swaps the organization's whole list and records an audit row with the codes before
// and after. Concurrent replaces of one organization are serialized by an advisory lock so
// in.Allow sees the count that is actually replaced.
func (r *ServiceAreaRepository) Replace(ctx context.Context, scope coretenant.Context, in domain.ServiceAreaReplace) error {
	orgID := scope.OrganizationID()
	tx, err := r.tx.BeginForTenant(ctx, scope)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('organization_service_areas:' || $1, 0))`, orgID); err != nil {
		return fmt.Errorf("lock service areas: %w", err)
	}
	rows, err := tx.Query(ctx, `
		SELECT region_code FROM organization_service_areas
		WHERE organization_id = $1::uuid ORDER BY region_code`, orgID)
	if err != nil {
		return fmt.Errorf("read current service areas: %w", err)
	}
	before, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("scan current service areas: %w", err)
	}
	if in.Allow != nil {
		if err := in.Allow(ctx, before); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(ctx, `DELETE FROM organization_service_areas WHERE organization_id = $1::uuid`, orgID); err != nil {
		return fmt.Errorf("clear service areas: %w", err)
	}
	after := in.Codes
	if after == nil {
		after = []string{}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO organization_service_areas (organization_id, region_code, created_by, created_at)
		SELECT $1::uuid, code, NULLIF($3, '')::uuid, now()
		FROM unnest($2::text[]) AS code`, orgID, after, in.ActorUserID); err != nil {
		return fmt.Errorf("insert service areas: %w", err)
	}

	metadata, err := json.Marshal(map[string]any{"before": before, "after": after})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_logs (module, event, actor_user_id, target_type, target_id, organization_id, metadata, created_at)
		VALUES ($1, $2, NULLIF($3, '')::uuid, 'organization', $4::uuid, $4::uuid, $5, now())`,
		auditModuleRegion, auditEventServiceAreasReplaced, in.ActorUserID, orgID, metadata); err != nil {
		return fmt.Errorf("insert service areas audit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit service areas: %w", err)
	}
	return nil
}
