package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/platform/database"
)

// packageProductSQL sama artinya dengan domain.IsPackageProduct (alias p).
const packageProductSQL = `(p.listing_code IS NOT NULL AND p.charge_type = 'recurring' AND p.payment_timing = 'prepaid'
	AND p.billing_frequency IN ('monthly', 'annual'))`

// SavePackageParams: isi paket utuh. ID kosong = paket baru dengan kode diturunkan dari Code.
type SavePackageParams struct {
	ID           string // produk bulanan
	Code         string
	Name         string
	Description  string
	TaxPercent   string
	MonthlyPrice string
	AnnualPrice  *string // nil = hentikan penjualan tahunan
	IsPublic     bool
	Listed       bool // false untuk set akses dasar: tanpa kode listing dan kategori
	Features     []FeatureValue
	CardTexts    map[string]string
	UserID       string
}

type PackageRepository interface {
	Save(ctx context.Context, scope coretenant.Scope, in SavePackageParams) (string, error)
	// Delete menghapus paket (kedua frekuensi) dan mengembalikan id produk yang terhapus, untuk Restore.
	Delete(ctx context.Context, scope coretenant.Scope, id, userID string) ([]string, error)
	Restore(ctx context.Context, scope coretenant.Scope, productIDs []string, userID string) (int, error)
}

type packageRepository struct{ db *database.Pool }

func NewPackageRepository(db *database.Pool) PackageRepository { return &packageRepository{db: db} }

func (r *packageRepository) Save(ctx context.Context, scope coretenant.Scope, in SavePackageParams) (string, error) {
	org := scope.OrganizationID()
	id := in.ID
	err := withTx(ctx, r.db, scope, func(tx pgx.Tx) error {
		// Satu penyimpanan paket pada satu waktu: kode dan urutan dihitung dari isi katalog.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('catalog-package:' || $1, 0))`, org); err != nil {
			return err
		}
		var code, category *string
		if id != "" {
			if err := tx.QueryRow(ctx, `SELECT listing_code, category_id::text FROM catalog_products
				WHERE id = $1 AND organization_id = $2 AND deleted_at IS NULL FOR UPDATE`, id, org).Scan(&code, &category); err != nil {
				return err
			}
		}
		if in.Listed {
			if code == nil {
				free, err := freePackageCode(ctx, tx, org, in.Code)
				if err != nil {
					return err
				}
				code = &free
			}
			if category == nil {
				picked, err := packageCategory(ctx, tx, org, in.UserID)
				if err != nil {
					return err
				}
				category = &picked
			}
		}
		texts, err := json.Marshal(in.CardTexts)
		if err != nil || in.CardTexts == nil {
			texts = []byte(`{}`)
		}
		save := func(productID, frequency, price, sku string) (string, error) {
			args := []any{org, category, in.Name, nullable(in.Description), price, in.TaxPercent, in.IsPublic, code, texts, nullable(in.UserID)}
			var saved string
			var err error
			if productID == "" {
				err = tx.QueryRow(ctx, `
					INSERT INTO catalog_products (organization_id, category_id, name, description, base_price, tax_percent, is_public, listing_code,
						card_texts, created_by, sku, billing_frequency, unit, currency, charge_type, payment_timing, is_active)
					VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, 'paket', 'IDR', 'recurring', 'prepaid', true) RETURNING id::text`,
					append(args, sku, frequency)...).Scan(&saved)
			} else {
				err = tx.QueryRow(ctx, `
					UPDATE catalog_products SET category_id = $2, name = $3, description = $4, base_price = $5, tax_percent = $6, is_public = $7,
						listing_code = $8, card_texts = $9, updated_by = $10, unit = 'paket', is_active = true, updated_at = now()
					WHERE organization_id = $1 AND id = $11 AND deleted_at IS NULL RETURNING id::text`,
					append(args, productID)...).Scan(&saved)
			}
			if err != nil {
				return "", err
			}
			return saved, replaceFeatures(ctx, tx, scope, saved, in.Features)
		}

		sku := ""
		if code != nil {
			sku = packageSKU(*code)
		}
		if id, err = save(id, "monthly", in.MonthlyPrice, sku); err != nil {
			return err
		}
		if code == nil {
			return nil
		}
		annualID, annualSKU := "", sku+"-THN"
		if err := tx.QueryRow(ctx, `SELECT id::text FROM catalog_products p WHERE organization_id = $1 AND listing_code = $2
			AND deleted_at IS NULL AND billing_frequency = 'annual' AND `+packageProductSQL+` ORDER BY is_public DESC, created_at LIMIT 1 FOR UPDATE`,
			org, *code).Scan(&annualID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if in.AnnualPrice != nil {
			if _, err := save(annualID, "annual", *in.AnnualPrice, annualSKU); err != nil {
				return err
			}
		} else if annualID != "" {
			if _, err := tx.Exec(ctx, `UPDATE catalog_products SET deleted_at = now(), updated_by = $3 WHERE organization_id = $1 AND id = $2`,
				org, annualID, nullable(in.UserID)); err != nil {
				return err
			}
		}
		return orderPackagesByPrice(ctx, tx, org)
	})
	if isUniqueViolation(err, "idx_catalog_products_org_sku_unique") {
		return "", ErrSKUExists
	}
	return id, mapListingErr(err)
}

func packageSKU(code string) string { return "PKT-" + strings.ToUpper(code) }

// freePackageCode menambah angka di belakang kode sampai tidak dipakai kode listing atau SKU mana pun.
func freePackageCode(ctx context.Context, tx pgx.Tx, org, code string) (string, error) {
	for n := 1; ; n++ {
		candidate := code
		if n > 1 {
			candidate = fmt.Sprintf("%s-%d", code, n)
		}
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM catalog_products WHERE organization_id = $1 AND deleted_at IS NULL
			AND (listing_code = $2 OR lower(sku) = ANY($3)))`, org, candidate,
			[]string{strings.ToLower(packageSKU(candidate)), strings.ToLower(packageSKU(candidate) + "-THN")}).Scan(&taken); err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
	}
}

// packageCategory: kategori yang dipakai paket lain, atau kategori pertama, atau "Paket" bila belum ada satu pun.
func packageCategory(ctx context.Context, tx pgx.Tx, org, userID string) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `SELECT c.id::text FROM catalog_product_categories c
		LEFT JOIN catalog_products p ON p.category_id = c.id AND p.organization_id = c.organization_id AND p.deleted_at IS NULL AND `+packageProductSQL+`
		WHERE c.organization_id = $1 AND c.deleted_at IS NULL
		GROUP BY c.id ORDER BY count(p.id) DESC, c.position, lower(c.name) LIMIT 1`, org).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `INSERT INTO catalog_product_categories (organization_id, name, position, created_by)
			VALUES ($1, 'Paket', 0, $2) RETURNING id::text`, org, nullable(userID)).Scan(&id)
	}
	return id, err
}

// orderPackagesByPrice: kartu di halaman harga selalu urut dari yang termurah.
func orderPackagesByPrice(ctx context.Context, tx pgx.Tx, org string) error {
	_, err := tx.Exec(ctx, `
		WITH ranked AS (
			SELECT p.listing_code, row_number() OVER (ORDER BY min(p.base_price), p.listing_code) - 1 AS n
			FROM catalog_products p
			WHERE p.organization_id = $1 AND p.deleted_at IS NULL AND p.billing_frequency = 'monthly' AND `+packageProductSQL+`
			GROUP BY p.listing_code)
		UPDATE catalog_products t SET listing_order = ranked.n
		FROM ranked WHERE t.organization_id = $1 AND t.deleted_at IS NULL AND t.listing_code = ranked.listing_code AND t.listing_order <> ranked.n`, org)
	return err
}

func (r *packageRepository) Delete(ctx context.Context, scope coretenant.Scope, id, userID string) ([]string, error) {
	var ids []string
	err := withTx(ctx, r.db, scope, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			UPDATE catalog_products p SET deleted_at = now(), updated_by = $3
			FROM catalog_products m
			WHERE m.id = $2 AND m.organization_id = $1 AND m.deleted_at IS NULL
				AND p.organization_id = $1 AND p.deleted_at IS NULL
				AND (p.id = m.id OR (p.listing_code = m.listing_code AND p.billing_frequency = 'annual' AND `+packageProductSQL+`))
			RETURNING p.id::text`, scope.OrganizationID(), id, nullable(userID))
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
		if err == nil && len(ids) == 0 {
			return pgx.ErrNoRows
		}
		return err
	})
	return ids, err
}

func (r *packageRepository) Restore(ctx context.Context, scope coretenant.Scope, productIDs []string, userID string) (int, error) {
	restored := 0
	err := withTx(ctx, r.db, scope, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE catalog_products p SET deleted_at = NULL, updated_by = $3, updated_at = now()
			WHERE p.organization_id = $1 AND p.id::text = ANY($2) AND p.deleted_at IS NOT NULL AND `+packageProductSQL,
			scope.OrganizationID(), productIDs, nullable(userID))
		if err != nil {
			return err
		}
		restored = int(tag.RowsAffected())
		if restored == 0 {
			return pgx.ErrNoRows
		}
		return orderPackagesByPrice(ctx, tx, scope.OrganizationID())
	})
	if isUniqueViolation(err, "idx_catalog_products_org_sku_unique") {
		return 0, ErrSKUExists
	}
	return restored, mapListingErr(err)
}
