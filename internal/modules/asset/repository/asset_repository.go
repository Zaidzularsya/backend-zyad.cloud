package repository

import (
	"context"

	"github.com/jackc/pgx/v5"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/asset/domain"
	"zyad.cloud/internal/platform/database"
)

type assetRepository struct {
	db *database.Pool
}

func NewAssetRepository(db *database.Pool) AssetRepository {
	return &assetRepository{db: db}
}

func (r *assetRepository) withTx(ctx context.Context, scope coretenant.Scope, fn func(pgx.Tx) error) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	_, err = tx.Exec(ctx, "SELECT set_config('app.organization_id', $1, true)", scope.OrganizationID())
	if err != nil {
		return err
	}

	if err := fn(tx); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func (r *assetRepository) Create(ctx context.Context, scope coretenant.Scope, params CreateAssetObjectParams) (domain.AssetObject, error) {
	if !scope.IsValid() {
		return domain.AssetObject{}, coretenant.ErrInvalidScope
	}

	query := `
		INSERT INTO asset_objects (
			organization_id, storage_key, filename, mime_type, size_bytes, class, label, created_by
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8
		) RETURNING
			id, storage_key, filename, mime_type, size_bytes, class, label, created_by,
			created_at, updated_at
	`

	var a domain.AssetObject
	var createdBy, label *string

	if params.Label != "" {
		label = &params.Label
	}
	var cb interface{} = nil
	if params.CreatedBy != "" {
		cb = params.CreatedBy
	}

	err := r.withTx(ctx, scope, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, query,
			scope.OrganizationID(),
			params.StorageKey,
			params.Filename,
			params.MimeType,
			params.SizeBytes,
			params.Class,
			label,
			cb,
		).Scan(
			&a.ID, &a.StorageKey, &a.Filename, &a.MimeType, &a.SizeBytes, &a.Class, &label, &createdBy,
			&a.CreatedAt, &a.UpdatedAt,
		)
	})

	if err != nil {
		return domain.AssetObject{}, err
	}
	a.OrganizationID = scope.OrganizationID()
	if createdBy != nil {
		a.CreatedBy = *createdBy
	}
	if label != nil {
		a.Label = *label
	}

	return a, nil
}

func (r *assetRepository) Get(ctx context.Context, scope coretenant.Scope, id string) (domain.AssetObject, error) {
	if !scope.IsValid() {
		return domain.AssetObject{}, coretenant.ErrInvalidScope
	}

	query := `
		SELECT
			o.id, o.storage_key, o.filename, o.mime_type, o.size_bytes, o.class, o.label, o.created_by,
			o.created_at, o.updated_at, COALESCE(u.name, '')
		FROM asset_objects o
		LEFT JOIN users u ON u.id = o.created_by
		WHERE o.id = $1 AND o.organization_id = $2 AND o.deleted_at IS NULL
	`

	var a domain.AssetObject
	var createdBy, label *string

	err := r.withTx(ctx, scope, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, query, id, scope.OrganizationID()).Scan(
			&a.ID, &a.StorageKey, &a.Filename, &a.MimeType, &a.SizeBytes, &a.Class, &label, &createdBy,
			&a.CreatedAt, &a.UpdatedAt, &a.OwnerName,
		)
	})

	if err != nil {
		return domain.AssetObject{}, err
	}
	a.OrganizationID = scope.OrganizationID()
	if createdBy != nil {
		a.CreatedBy = *createdBy
	}
	if label != nil {
		a.Label = *label
	}

	return a, nil
}

func (r *assetRepository) List(ctx context.Context, scope coretenant.Scope) ([]domain.AssetObject, error) {
	if !scope.IsValid() {
		return nil, coretenant.ErrInvalidScope
	}

	query := `
		SELECT
			o.id, o.storage_key, o.filename, o.mime_type, o.size_bytes, o.class, o.label, o.created_by,
			o.created_at, o.updated_at, COALESCE(u.name, '')
		FROM asset_objects o
		LEFT JOIN users u ON u.id = o.created_by
		WHERE o.organization_id = $1 AND o.deleted_at IS NULL
		ORDER BY o.created_at DESC
	`

	var objects []domain.AssetObject

	err := r.withTx(ctx, scope, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, scope.OrganizationID())
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			a, err := scanListedObject(rows, scope.OrganizationID())
			if err != nil {
				return err
			}
			objects = append(objects, a)
		}
		return rows.Err()
	})

	if err != nil {
		return nil, err
	}

	return objects, nil
}

func scanListedObject(rows pgx.Rows, orgID string) (domain.AssetObject, error) {
	var a domain.AssetObject
	var createdBy, label *string
	if err := rows.Scan(
		&a.ID, &a.StorageKey, &a.Filename, &a.MimeType, &a.SizeBytes, &a.Class, &label, &createdBy,
		&a.CreatedAt, &a.UpdatedAt, &a.OwnerName,
	); err != nil {
		return domain.AssetObject{}, err
	}
	a.OrganizationID = orgID
	if createdBy != nil {
		a.CreatedBy = *createdBy
	}
	if label != nil {
		a.Label = *label
	}
	return a, nil
}

func (r *assetRepository) ListPage(ctx context.Context, scope coretenant.Scope, f ListFilter) ([]domain.AssetObject, int64, error) {
	if !scope.IsValid() {
		return nil, 0, coretenant.ErrInvalidScope
	}

	listSQL, countSQL, args := buildListQuery(scope.OrganizationID(), f)
	countArgs := args
	if f.Limit > 0 {
		countArgs = args[:len(args)-2] // dua argumen terakhir = LIMIT/OFFSET
	}

	var objects []domain.AssetObject
	var total int64
	err := r.withTx(ctx, scope, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, countSQL, countArgs...).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, listSQL, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			a, err := scanListedObject(rows, scope.OrganizationID())
			if err != nil {
				return err
			}
			objects = append(objects, a)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, 0, err
	}
	return objects, total, nil
}

func (r *assetRepository) MimeTotals(ctx context.Context, scope coretenant.Scope) ([]MimeTotal, error) {
	if !scope.IsValid() {
		return nil, coretenant.ErrInvalidScope
	}

	query := `
		SELECT mime_type, count(*), COALESCE(SUM(size_bytes), 0)
		FROM asset_objects
		WHERE organization_id = $1 AND deleted_at IS NULL
		GROUP BY mime_type
		ORDER BY mime_type
	`

	var totals []MimeTotal
	err := r.withTx(ctx, scope, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, scope.OrganizationID())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m MimeTotal
			if err := rows.Scan(&m.MimeType, &m.Count, &m.SizeBytes); err != nil {
				return err
			}
			totals = append(totals, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return totals, nil
}

func (r *assetRepository) UpdateLocation(ctx context.Context, scope coretenant.Scope, id string, class domain.ObjectClass, storageKey, expectedOldKey string) error {
	if !scope.IsValid() {
		return coretenant.ErrInvalidScope
	}

	query := `
		UPDATE asset_objects
		SET class = $3, storage_key = $4, updated_at = NOW()
		WHERE id = $1 AND organization_id = $2 AND deleted_at IS NULL AND storage_key = $5
	`

	return r.withTx(ctx, scope, func(tx pgx.Tx) error {
		cmdTag, err := tx.Exec(ctx, query, id, scope.OrganizationID(), class, storageKey, expectedOldKey)
		if err != nil {
			return err
		}
		if cmdTag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return nil
	})
}

func (r *assetRepository) Delete(ctx context.Context, scope coretenant.Scope, id string) (string, error) {
	if !scope.IsValid() {
		return "", coretenant.ErrInvalidScope
	}

	query := `
		UPDATE asset_objects
		SET deleted_at = NOW()
		WHERE id = $1 AND organization_id = $2 AND deleted_at IS NULL
		RETURNING storage_key
	`

	var storageKey string
	err := r.withTx(ctx, scope, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, query, id, scope.OrganizationID()).Scan(&storageKey)
	})
	if err != nil {
		return "", err
	}
	return storageKey, nil
}

func (r *assetRepository) SumSizeBytes(ctx context.Context, scope coretenant.Scope) (int64, error) {
	if !scope.IsValid() {
		return 0, coretenant.ErrInvalidScope
	}

	query := `
		SELECT COALESCE(SUM(size_bytes), 0)
		FROM asset_objects
		WHERE organization_id = $1 AND deleted_at IS NULL
	`

	var total int64
	err := r.withTx(ctx, scope, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, query, scope.OrganizationID()).Scan(&total)
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}
