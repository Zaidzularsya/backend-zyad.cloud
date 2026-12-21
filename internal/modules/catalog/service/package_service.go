package service

import (
	"context"
	"errors"
	"math/big"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	coretenant "zyad.cloud/internal/core/tenant"
	catalogmodule "zyad.cloud/internal/modules/catalog"
	"zyad.cloud/internal/modules/catalog/domain"
	"zyad.cloud/internal/modules/catalog/repository"
)

var ErrInvalidPackage = errors.New("Nama paket wajib (maks 60 karakter), keterangan maks 160, pajak 0 sampai 100, dan paket yang diterbitkan harus punya harga lebih dari 0")

const maxCardText = 80

// BaseAccess membaca isi set akses dasar dan menerapkannya ke workspace; dirangkai di internal/app.
type BaseAccess interface {
	Features(ctx context.Context, sku string) ([]domain.ProductFeature, error)
	// SyncBaseAccess mengembalikan jumlah workspace yang disamakan.
	SyncBaseAccess(ctx context.Context, sku string) (int, error)
}

type PackageInput struct {
	Name, Description, TaxPercent, MonthlyPrice string
	AnnualPrice                                 *string
	IsPublic                                    bool
	Features                                    []repository.FeatureValue
	CardTexts                                   map[string]string
}

type PackageService interface {
	List(ctx context.Context, scope coretenant.Scope) (packages, baseSets []domain.Package, err error)
	// Save membuat (id kosong) atau mengganti isi paket; synced > 0 hanya untuk set akses dasar.
	Save(ctx context.Context, scope coretenant.Scope, id string, in PackageInput, userID string) (pkg domain.Package, synced int, err error)
	Delete(ctx context.Context, scope coretenant.Scope, id, userID string) ([]string, error)
	Restore(ctx context.Context, scope coretenant.Scope, productIDs []string, userID string) error
}

type packageService struct {
	repo     repository.PackageRepository
	products ProductService
	features FeatureRegistry
	base     BaseAccess
	freeSKU  string
}

func NewPackageService(repo repository.PackageRepository, products ProductService, features FeatureRegistry, base BaseAccess, freeSKU string) PackageService {
	return &packageService{repo: repo, products: products, features: features, base: base, freeSKU: strings.TrimSpace(freeSKU)}
}

func (s *packageService) List(ctx context.Context, scope coretenant.Scope) ([]domain.Package, []domain.Package, error) {
	products, _, err := s.products.List(ctx, scope, repository.ProductListFilter{IncludeBaseSets: true})
	if err != nil {
		return nil, nil, err
	}
	packages, baseSets := domain.GroupPackages(products, s.freeSKU)
	sortPackages(packages)
	return packages, baseSets, nil
}

func (s *packageService) find(ctx context.Context, scope coretenant.Scope, id string) (domain.Package, error) {
	packages, baseSets, err := s.List(ctx, scope)
	if err != nil {
		return domain.Package{}, err
	}
	for _, p := range append(packages, baseSets...) {
		if p.ID == id {
			return p, nil
		}
	}
	return domain.Package{}, catalogmodule.MapNotFound(pgx.ErrNoRows, "PACKAGE_NOT_FOUND", "Paket tidak ditemukan atau sudah dihapus")
}

func (s *packageService) Save(ctx context.Context, scope coretenant.Scope, id string, in PackageInput, userID string) (domain.Package, int, error) {
	system := ""
	if id != "" {
		current, err := s.find(ctx, scope, id)
		if err != nil {
			return domain.Package{}, 0, err
		}
		system = current.System
	}
	in.Name, in.Description = strings.TrimSpace(in.Name), strings.TrimSpace(in.Description)
	if in.MonthlyPrice == "" || system != "" {
		in.MonthlyPrice = "0"
	}
	if in.TaxPercent == "" || system != "" {
		in.TaxPercent = "0"
	}
	switch {
	case domain.IsBaseSet(system):
		in.IsPublic, in.AnnualPrice, in.CardTexts = false, nil, nil
	case system == domain.PackageFree:
		in.IsPublic, in.AnnualPrice = true, nil
	}
	if !validPackage(in, system) {
		return domain.Package{}, 0, ErrInvalidPackage
	}
	products := &productService{features: s.features}
	if err := products.validateFeatures(ctx, in.Features); err != nil {
		return domain.Package{}, 0, err
	}
	features := asProductFeatures(in.Features)
	base := features
	if !domain.IsBaseSet(system) {
		var err error
		if base, err = s.base.Features(ctx, domain.SKUBaseTenant); err != nil {
			return domain.Package{}, 0, err
		}
		features = domain.CompletePackage(features, base)
	}
	if err := domain.CheckPackage(features, base); err != nil {
		return domain.Package{}, 0, err
	}

	savedID, err := s.repo.Save(ctx, scope, repository.SavePackageParams{
		ID: id, Code: domain.PackageCode(in.Name), Name: in.Name, Description: in.Description, TaxPercent: in.TaxPercent,
		MonthlyPrice: in.MonthlyPrice, AnnualPrice: in.AnnualPrice, IsPublic: in.IsPublic, Listed: !domain.IsBaseSet(system),
		Features: asFeatureValues(features), CardTexts: cleanCardTexts(in.CardTexts), UserID: userID,
	})
	if err != nil {
		return domain.Package{}, 0, catalogmodule.MapNotFound(err, "PACKAGE_NOT_FOUND", "Paket tidak ditemukan atau sudah dihapus")
	}
	saved, err := s.find(ctx, scope, savedID)
	if err != nil || !domain.IsBaseSet(system) {
		return saved, 0, err
	}
	sku := domain.SKUBaseTenant
	if system == domain.PackageBaseCustomer {
		sku = domain.SKUBaseCustomer
	}
	synced, err := s.base.SyncBaseAccess(ctx, sku)
	return saved, synced, err
}

func validPackage(in PackageInput, system string) bool {
	if !validText(in.Name, 60, true) || !validText(in.Description, 160, false) || !ValidPercent(in.TaxPercent) || !ValidMoney(in.MonthlyPrice) {
		return false
	}
	if in.AnnualPrice != nil && (!ValidMoney(*in.AnnualPrice) || !positive(*in.AnnualPrice)) {
		return false
	}
	return system != "" || !in.IsPublic || positive(in.MonthlyPrice)
}

func positive(money string) bool {
	r, ok := new(big.Rat).SetString(money)
	return ok && r.Sign() > 0
}

func cleanCardTexts(in map[string]string) map[string]string {
	out := map[string]string{}
	for key, text := range in {
		text = strings.TrimSpace(text)
		if text != "" && validText(text, maxCardText, true) {
			out[key] = text
		}
	}
	return out
}

func asProductFeatures(in []repository.FeatureValue) []domain.ProductFeature {
	out := make([]domain.ProductFeature, 0, len(in))
	for _, f := range in {
		out = append(out, domain.ProductFeature{FeatureKey: f.FeatureKey, Value: f.Value})
	}
	return out
}

func asFeatureValues(in []domain.ProductFeature) []repository.FeatureValue {
	out := make([]repository.FeatureValue, 0, len(in))
	for i, f := range in {
		out = append(out, repository.FeatureValue{FeatureKey: f.FeatureKey, Value: f.Value, Position: i + 1})
	}
	return out
}

// sortPackages: Free dulu, lalu dari yang termurah; nama sebagai penentu bila harganya sama.
func sortPackages(list []domain.Package) {
	price := func(p domain.Package) *big.Rat {
		r, ok := new(big.Rat).SetString(p.MonthlyPrice)
		if !ok {
			return new(big.Rat)
		}
		return r
	}
	slices.SortStableFunc(list, func(a, b domain.Package) int {
		if af, bf := a.System == domain.PackageFree, b.System == domain.PackageFree; af != bf {
			if af {
				return -1
			}
			return 1
		}
		if c := price(a).Cmp(price(b)); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
}

func (s *packageService) Delete(ctx context.Context, scope coretenant.Scope, id, userID string) ([]string, error) {
	current, err := s.find(ctx, scope, id)
	if err != nil {
		return nil, err
	}
	if current.System != "" {
		return nil, ErrSystemProduct
	}
	ids, err := s.repo.Delete(ctx, scope, id, userID)
	return ids, catalogmodule.MapNotFound(err, "PACKAGE_NOT_FOUND", "Paket tidak ditemukan atau sudah dihapus")
}

func (s *packageService) Restore(ctx context.Context, scope coretenant.Scope, productIDs []string, userID string) error {
	_, err := s.repo.Restore(ctx, scope, productIDs, userID)
	return catalogmodule.MapNotFound(err, "PACKAGE_NOT_FOUND", "Paket tidak ditemukan")
}
