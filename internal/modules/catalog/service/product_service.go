package service

import (
	"context"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	coreerrors "zyad.cloud/internal/core/errors"
	coretenant "zyad.cloud/internal/core/tenant"
	catalogmodule "zyad.cloud/internal/modules/catalog"
	"zyad.cloud/internal/modules/catalog/domain"
	"zyad.cloud/internal/modules/catalog/repository"
	"zyad.cloud/internal/shared/pricing"
)

var moneyPattern = regexp.MustCompile(`^\d{1,16}(\.\d{1,2})?$`)
var percentPattern = regexp.MustCompile(`^\d{1,3}(\.\d{1,2})?$`)

func ValidMoney(v string) bool { return moneyPattern.MatchString(v) }

func ValidPercent(v string) bool {
	if !percentPattern.MatchString(v) {
		return false
	}
	r, _ := new(big.Rat).SetString(v)
	return r.Cmp(big.NewRat(100, 1)) <= 0
}

type productService struct {
	repo     repository.ProductRepository
	features FeatureRegistry
	freeSKU  string
}

type ProductOption func(*productService)

// WithFreeSKU menjaga produk paket Free (SKU-nya dari konfigurasi) seperti produk sistem lain.
func WithFreeSKU(sku string) ProductOption {
	return func(s *productService) { s.freeSKU = strings.TrimSpace(sku) }
}

func NewProductService(repo repository.ProductRepository, features FeatureRegistry, opts ...ProductOption) ProductService {
	s := &productService{repo: repo, features: features}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func isPlatformCaller(ctx context.Context) bool {
	tc, err := coretenant.RequireContext(ctx)
	return err == nil && tc.OrganizationType() == coretenant.OrganizationTypePlatform
}

// checkSystemProduct menolak perubahan yang memutus akses workspace: provisioning mencari produk ini lewat SKU.
func (s *productService) checkSystemProduct(ctx context.Context, scope coretenant.Scope, id string, breaks func(domain.Product, string) bool) error {
	cur, err := s.repo.FindByID(ctx, scope, id)
	if err != nil {
		return catalogmodule.MapNotFound(err, "PRODUCT_NOT_FOUND", "product not found or already deleted")
	}
	if system := domain.SystemPackage(cur.SKU, s.freeSKU); system != "" && breaks(cur, system) {
		return ErrSystemProduct
	}
	return nil
}

func validText(v string, max int, required bool) bool {
	v = strings.TrimSpace(v)
	return (!required || v != "") && utf8.RuneCountInString(v) <= max
}

func errManageEntitlementsForbidden() error {
	return coreerrors.New("FORBIDDEN", "Izin catalog_product.manage_entitlements diperlukan untuk mengelola fitur produk", http.StatusForbidden)
}

func (s *productService) Create(ctx context.Context, scope coretenant.Scope, in ProductInput, userID string) (domain.Product, error) {
	in.Name, in.Unit, in.SKU = strings.TrimSpace(in.Name), strings.TrimSpace(in.Unit), strings.TrimSpace(in.SKU)
	if in.Unit == "" {
		in.Unit = "pcs"
	}
	if in.BasePrice == "" {
		in.BasePrice = "0"
	}
	if in.TaxPercent == "" {
		in.TaxPercent = "0"
	}
	attrs, err := pricing.Normalize(in.Pricing)
	if err != nil || !validText(in.Name, 200, true) || !validText(in.Unit, 30, true) || !validText(in.SKU, 64, false) ||
		!ValidMoney(in.BasePrice) || !ValidPercent(in.TaxPercent) {
		return domain.Product{}, ErrInvalidProduct
	}
	if err := validateListing(in.Listing, in.CategoryID); err != nil {
		return domain.Product{}, err
	}
	if !in.Platform && in.Listing.IsPublic {
		if err := s.requireOwnCategory(ctx, scope, in.CategoryID); err != nil {
			return domain.Product{}, err
		}
	}
	if in.Platform {
		if err := s.validateFeatures(ctx, in.Features); err != nil {
			return domain.Product{}, err
		}
	} else if len(in.Features) > 0 {
		if !in.CanManageEntitlements {
			return domain.Product{}, errManageEntitlementsForbidden()
		}
		if err := s.validateTenantFeatures(ctx, in.Features); err != nil {
			return domain.Product{}, err
		}
	}
	in.Listing.ListingCode = strings.TrimSpace(in.Listing.ListingCode)
	p, err := s.repo.Create(ctx, scope, repository.CreateProductParams{
		CategoryID: in.CategoryID, SKU: in.SKU, Name: in.Name, Description: in.Description, Unit: in.Unit,
		BasePrice: in.BasePrice, TaxPercent: in.TaxPercent, Pricing: attrs, IsActive: in.IsActive, CreatedBy: userID,
		Listing: in.Listing, Features: in.Features,
	})
	return s.withLabels(ctx, p, err)
}

// isTenantOrg: true bila ctx membawa org non-platform. Tanpa tenant context (mis.
// pemanggil internal) produk tidak ditandai (fail-open), sehingga Product.NeedsUpdate
// hanya andal di jalur handler. Gate listing/checkout WAJIB memakai
// ProductsNeedingUpdate / ExcludeNeedsUpdate, bukan field itu.
func isTenantOrg(ctx context.Context) bool {
	tc, err := coretenant.RequireContext(ctx)
	return err == nil && tc.OrganizationType() != coretenant.OrganizationTypePlatform
}

// withLabels melewatkan error repository apa adanya, dan memperkaya label fitur bila sukses.
func (s *productService) withLabels(ctx context.Context, p domain.Product, err error) (domain.Product, error) {
	if err != nil {
		return p, err
	}
	list := []domain.Product{p}
	if err := fillFeatureInfo(ctx, s.features, list, isTenantOrg(ctx)); err != nil {
		return p, err
	}
	return list[0], nil
}

func (s *productService) Get(ctx context.Context, scope coretenant.Scope, id string) (domain.Product, error) {
	p, err := s.repo.FindByID(ctx, scope, id)
	err = catalogmodule.MapNotFound(err, "PRODUCT_NOT_FOUND", "product not found or already deleted")
	return s.withLabels(ctx, p, err)
}

func (s *productService) FindBySKU(ctx context.Context, scope coretenant.Scope, sku string) (domain.Product, error) {
	p, err := s.repo.FindBySKU(ctx, scope, strings.TrimSpace(sku))
	err = catalogmodule.MapNotFound(err, "PRODUCT_NOT_FOUND", "product not found or already deleted")
	return s.withLabels(ctx, p, err)
}

func (s *productService) List(ctx context.Context, scope coretenant.Scope, f repository.ProductListFilter) ([]domain.Product, int64, error) {
	if isPlatformCaller(ctx) && !f.IncludeBaseSets {
		// Set akses dasar bukan barang dagangan: tidak boleh terpilih di penawaran.
		f.ExcludeSKUs = []string{domain.SKUBaseTenant, domain.SKUBaseCustomer}
	}
	list, total, err := s.repo.List(ctx, scope, f)
	if err != nil {
		return list, total, err
	}
	return list, total, fillFeatureInfo(ctx, s.features, list, isTenantOrg(ctx))
}

func (s *productService) FindByIDs(ctx context.Context, scope coretenant.Scope, ids []string) (map[string]domain.Product, error) {
	m, err := s.repo.FindByIDs(ctx, scope, ids)
	if err != nil {
		return m, err
	}
	list := make([]domain.Product, 0, len(m))
	for _, p := range m {
		list = append(list, p)
	}
	if err := fillFeatureInfo(ctx, s.features, list, isTenantOrg(ctx)); err != nil {
		return m, err
	}
	for _, p := range list {
		m[p.ID] = p
	}
	return m, nil
}

// ProductsNeedingUpdate mengevaluasi domain.NeedsUpdate tanpa syarat (tidak bergantung
// ctx) dengan satu FindByKeys. Pemanggil menjamin produk-produk ini non-platform.
// Hasil: id produk -> true bila perlu diperbarui.
func (s *productService) ProductsNeedingUpdate(ctx context.Context, products []domain.Product) (map[string]bool, error) {
	cp := append([]domain.Product(nil), products...)
	if err := fillFeatureInfo(ctx, s.features, cp, true); err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(cp))
	for _, p := range cp {
		if p.NeedsUpdate {
			out[p.ID] = true
		}
	}
	return out, nil
}

func (s *productService) ListFeatures(ctx context.Context) ([]domain.FeatureDef, error) {
	return s.features.ListActive(ctx)
}

// requireOwnCategory: produk publik org non-platform wajib memakai kategori aktif milik
// org itu sendiri (FK komposit sudah menolak kategori org lain, tapi bukan yang terhapus).
func (s *productService) requireOwnCategory(ctx context.Context, scope coretenant.Scope, categoryID string) error {
	ok, err := s.repo.CategoryInScope(ctx, scope, strings.TrimSpace(categoryID))
	if err != nil {
		return err
	}
	if !ok {
		return repository.ErrCategoryNotFound
	}
	return nil
}

// validateListingUpdate memeriksa blok listing pada update. Kategori efektif (yang
// tersimpan, atau yang baru dikirim) menentukan sah-tidaknya produk publik; org
// non-platform juga wajib memakai kategori miliknya sendiri.
func (s *productService) validateListingUpdate(ctx context.Context, scope coretenant.Scope, id string, in repository.UpdateProductParams, platform bool) error {
	if in.Listing == nil && in.CategoryID == nil {
		return nil
	}
	cur, err := s.repo.FindByID(ctx, scope, id)
	if err != nil {
		return catalogmodule.MapNotFound(err, "PRODUCT_NOT_FOUND", "product not found or already deleted")
	}
	listing := repository.ListingParams{IsPublic: cur.IsPublic, ListingCode: cur.ListingCode, ListingOrder: cur.ListingOrder}
	if in.Listing != nil {
		listing = *in.Listing
	}
	category := ""
	if cur.CategoryID != nil {
		category = *cur.CategoryID
	}
	if in.CategoryID != nil {
		category = *in.CategoryID
	}
	if err := validateListing(listing, category); err != nil {
		return err
	}
	if !platform && listing.IsPublic {
		return s.requireOwnCategory(ctx, scope, category)
	}
	return nil
}

func (s *productService) Update(ctx context.Context, scope coretenant.Scope, id string, in repository.UpdateProductParams, platform, canManageEntitlements bool) (domain.Product, error) {
	// Mengirim features (termasuk [] = hapus semua) mengubah entitlement, jadi butuh
	// permission; update yang tidak menyentuh features tidak.
	if !platform && in.Features != nil && !canManageEntitlements {
		return domain.Product{}, errManageEntitlementsForbidden()
	}
	if (in.Name != nil && !validText(*in.Name, 200, true)) || (in.Unit != nil && !validText(*in.Unit, 30, true)) ||
		(in.SKU != nil && !validText(*in.SKU, 64, false)) ||
		(in.BasePrice != nil && !ValidMoney(*in.BasePrice)) || (in.TaxPercent != nil && !ValidPercent(*in.TaxPercent)) {
		return domain.Product{}, ErrInvalidProduct
	}
	if in.Pricing != nil {
		attrs, err := pricing.Normalize(*in.Pricing)
		if err != nil {
			return domain.Product{}, ErrInvalidProduct
		}
		in.Pricing = &attrs
	}
	if !platform && in.Features != nil {
		if err := s.validateTenantFeatures(ctx, *in.Features); err != nil {
			return domain.Product{}, err
		}
	}
	if platform && in.Features != nil {
		if err := s.validateFeatures(ctx, *in.Features); err != nil {
			return domain.Product{}, err
		}
	}
	if platform && (in.SKU != nil || in.IsActive != nil || in.Listing != nil) {
		if err := s.checkSystemProduct(ctx, scope, id, func(cur domain.Product, system string) bool {
			return (in.SKU != nil && strings.TrimSpace(*in.SKU) != cur.SKU) || (in.IsActive != nil && !*in.IsActive) ||
				(in.Listing != nil && in.Listing.IsPublic && domain.IsBaseSet(system))
		}); err != nil {
			return domain.Product{}, err
		}
	}
	if err := s.validateListingUpdate(ctx, scope, id, in, platform); err != nil {
		return domain.Product{}, err
	}
	if in.Listing != nil {
		l := *in.Listing
		l.ListingCode = strings.TrimSpace(l.ListingCode)
		in.Listing = &l
	}
	p, err := s.repo.Update(ctx, scope, id, in)
	err = catalogmodule.MapNotFound(err, "PRODUCT_NOT_FOUND", "product not found or already deleted")
	return s.withLabels(ctx, p, err)
}

func (s *productService) Delete(ctx context.Context, scope coretenant.Scope, id, userID string) error {
	if isPlatformCaller(ctx) {
		if err := s.checkSystemProduct(ctx, scope, id, func(domain.Product, string) bool { return true }); err != nil {
			return err
		}
	}
	return catalogmodule.MapNotFound(s.repo.Delete(ctx, scope, id, userID), "PRODUCT_NOT_FOUND", "product not found or already deleted")
}
