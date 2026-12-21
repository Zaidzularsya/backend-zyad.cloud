package repository

import (
	"context"
	"encoding/json"
	"errors"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/catalog/domain"
	"zyad.cloud/internal/shared/pricing"
)

var (
	ErrSKUExists          = errors.New("sku already used by another product")
	ErrCategoryNameExists = errors.New("category name already exists")
	ErrListingExists      = errors.New("listing_code already has a public product with this billing frequency")
	ErrCategoryNotFound   = errors.New("category not found in this organization's catalog")
)

// ListingParams adalah blok publikasi produk; dikirim utuh.
type ListingParams struct {
	IsPublic     bool
	ListingCode  string
	ListingOrder int
}

type FeatureValue struct {
	FeatureKey   string
	Value        json.RawMessage
	DisplayLabel string
	Position     int
}

type ProductListFilter struct {
	Search     string // nama atau SKU
	CategoryID string
	IsActive   *bool
	// ExcludePackages menyembunyikan produk yang diurus lewat halaman paket.
	ExcludePackages bool
	ExcludeSKUs     []string
	// IncludeBaseSets: hanya halaman paket yang melihat set akses dasar.
	IncludeBaseSets bool
	Limit           int
	Offset          int
}

type CreateProductParams struct {
	CategoryID  string
	SKU         string
	Name        string
	Description string
	Unit        string
	BasePrice   string
	TaxPercent  string
	Currency    string
	Pricing     pricing.Attributes
	IsActive    bool
	CreatedBy   string
	Listing     ListingParams
	Features    []FeatureValue
}

// UpdateProductParams: field nil tidak diubah; string kosong pada field
// nullable (CategoryID, SKU, Description) mengosongkan kolom.
type UpdateProductParams struct {
	CategoryID  *string
	SKU         *string
	Name        *string
	Description *string
	Unit        *string
	BasePrice   *string
	TaxPercent  *string
	Pricing     *pricing.Attributes // dikirim utuh (tiga field); nil = tidak diubah
	IsActive    *bool
	UpdatedBy   string
	Listing     *ListingParams  // nil = tidak diubah
	Features    *[]FeatureValue // nil = tidak diubah; slice kosong = hapus semua
}

type ProductRepository interface {
	Create(ctx context.Context, scope coretenant.Scope, p CreateProductParams) (domain.Product, error)
	FindByID(ctx context.Context, scope coretenant.Scope, id string) (domain.Product, error)
	// CategoryInScope: kategori aktif (belum dihapus) milik org scope.
	CategoryInScope(ctx context.Context, scope coretenant.Scope, categoryID string) (bool, error)
	// FindBySKU mengembalikan produk aktif dengan SKU persis itu (pgx.ErrNoRows bila tidak ada), lengkap dengan fitur.
	FindBySKU(ctx context.Context, scope coretenant.Scope, sku string) (domain.Product, error)
	// FindByIDs mengembalikan produk aktif maupun nonaktif, tetapi tidak yang terhapus.
	FindByIDs(ctx context.Context, scope coretenant.Scope, ids []string) (map[string]domain.Product, error)
	List(ctx context.Context, scope coretenant.Scope, f ProductListFilter) ([]domain.Product, int64, error)
	Update(ctx context.Context, scope coretenant.Scope, id string, p UpdateProductParams) (domain.Product, error)
	Delete(ctx context.Context, scope coretenant.Scope, id, deletedBy string) error
	// ListPublic mengembalikan produk is_public, aktif, belum dihapus, lengkap dengan fitur dan kategori.
	ListPublic(ctx context.Context, scope coretenant.Scope) ([]domain.Product, error)
}

type CategoryRepository interface {
	Create(ctx context.Context, scope coretenant.Scope, name string, position int, createdBy string) (domain.Category, error)
	List(ctx context.Context, scope coretenant.Scope) ([]domain.Category, error)
	Update(ctx context.Context, scope coretenant.Scope, id string, name *string, position *int, updatedBy string) (domain.Category, error)
	Delete(ctx context.Context, scope coretenant.Scope, id, deletedBy string) error
}
