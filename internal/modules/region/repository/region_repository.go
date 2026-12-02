package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/region/domain"
	"zyad.cloud/internal/platform/database"
)

// RegionRepository reads the global regions reference table (no RLS, no organization_id).
type RegionRepository struct {
	db *database.Pool
}

func NewRegionRepository(db *database.Pool) *RegionRepository {
	return &RegionRepository{db: db}
}

const regionColumns = `r.code, COALESCE(r.parent_code, ''), r.level, r.name, r.name_normalized,
	COALESCE(r.regency_kind, ''), r.dataset_version, r.active`

// withAncestorsFrom joins the parent (p1) and grandparent (p2) for disambiguation names.
const withAncestorsFrom = `
	FROM regions r
	LEFT JOIN regions p1 ON p1.code = r.parent_code
	LEFT JOIN regions p2 ON p2.code = p1.parent_code`

func (r *RegionRepository) Children(ctx context.Context, parentCode string) ([]domain.Region, error) {
	rows, err := r.db.Query(ctx, `
		SELECT `+regionColumns+`
		FROM regions r
		WHERE r.active AND r.parent_code IS NOT DISTINCT FROM NULLIF($1, '')
		ORDER BY r.name, r.code`, parentCode)
	if err != nil {
		return nil, fmt.Errorf("list child regions: %w", err)
	}
	regions, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Region, error) {
		return scanRegion(row)
	})
	if err != nil {
		return nil, fmt.Errorf("scan child regions: %w", err)
	}
	return regions, nil
}

// Search matches with strpos/starts_with instead of LIKE so the term needs no escaping.
func (r *RegionRepository) Search(ctx context.Context, query string, level domain.Level, limit int) ([]domain.RegionWithAncestors, error) {
	rows, err := r.db.Query(ctx, `
		SELECT `+regionColumns+`, COALESCE(p1.name, ''), COALESCE(p2.name, '')`+withAncestorsFrom+`
		WHERE r.active AND r.level = $1 AND strpos(r.name_normalized, $2) > 0
		ORDER BY starts_with(r.name_normalized, $2) DESC, r.name, r.code
		LIMIT $3`, string(level), query, limit)
	if err != nil {
		return nil, fmt.Errorf("search regions: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.RegionWithAncestors, error) {
		return scanWithAncestors(row)
	})
	if err != nil {
		return nil, fmt.Errorf("scan region search: %w", err)
	}
	return out, nil
}

func (r *RegionRepository) FindByCode(ctx context.Context, code string) (domain.RegionWithAncestors, bool, error) {
	out, err := scanWithAncestors(r.db.QueryRow(ctx, `
		SELECT `+regionColumns+`, COALESCE(p1.name, ''), COALESCE(p2.name, '')`+withAncestorsFrom+`
		WHERE r.code = $1`, code))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.RegionWithAncestors{}, false, nil
	}
	if err != nil {
		return domain.RegionWithAncestors{}, false, fmt.Errorf("find region %s: %w", code, err)
	}
	return out, true, nil
}

func (r *RegionRepository) ActiveDistrictCodes(ctx context.Context, codes []string) ([]string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT code FROM regions
		WHERE code = ANY($1::text[]) AND level = 'district' AND active`, codes)
	if err != nil {
		return nil, fmt.Errorf("find active districts: %w", err)
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("scan active districts: %w", err)
	}
	return found, nil
}

func (r *RegionRepository) ActiveRegions(ctx context.Context) ([]domain.Region, error) {
	rows, err := r.db.Query(ctx, `SELECT `+regionColumns+` FROM regions r WHERE r.active ORDER BY r.code`)
	if err != nil {
		return nil, fmt.Errorf("list active regions: %w", err)
	}
	regions, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Region, error) {
		return scanRegion(row)
	})
	if err != nil {
		return nil, fmt.Errorf("scan active regions: %w", err)
	}
	return regions, nil
}

func scanRegion(row pgx.Row) (domain.Region, error) {
	var reg domain.Region
	var level string
	err := row.Scan(&reg.Code, &reg.ParentCode, &level, &reg.Name, &reg.NameNormalized,
		&reg.RegencyKind, &reg.DatasetVersion, &reg.Active)
	reg.Level = domain.Level(level)
	return reg, err
}

// scanWithAncestors maps parent/grandparent names by level: a district's parent is its
// regency and grandparent its province; a regency's parent is its province.
func scanWithAncestors(row pgx.Row) (domain.RegionWithAncestors, error) {
	var out domain.RegionWithAncestors
	var level, parentName, grandparentName string
	err := row.Scan(&out.Code, &out.ParentCode, &level, &out.Name, &out.NameNormalized,
		&out.RegencyKind, &out.DatasetVersion, &out.Active, &parentName, &grandparentName)
	out.Level = domain.Level(level)
	switch out.Level {
	case domain.LevelDistrict:
		out.RegencyName, out.ProvinceName = parentName, grandparentName
	case domain.LevelRegency:
		out.ProvinceName = parentName
	}
	return out, err
}
