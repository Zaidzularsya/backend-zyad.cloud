//go:build integration

package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	coreerrors "zyad.cloud/internal/core/errors"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/catalog/domain"
	"zyad.cloud/internal/modules/catalog/repository"
	"zyad.cloud/internal/modules/catalog/service"
	"zyad.cloud/internal/platform/database/testutil"
	"zyad.cloud/internal/shared/pricing"
)

type registry struct{}

var defs = map[string]domain.FeatureDef{}

func init() {
	for _, k := range []string{"crm.enabled", "receivable.enabled", "mikrotik.enabled", "landing.page_activation", "landing.custom_domain"} {
		defs[k] = domain.FeatureDef{Key: k, Name: k, ValueType: "boolean", IsActive: true}
	}
	for _, k := range []string{"users.max_users", "crm.max_leads", "landing.max_pages", "landing.max_sections_per_page", "storage.max_bytes", "domain.max_custom_domains"} {
		defs[k] = domain.FeatureDef{Key: k, Name: k, ValueType: "integer", IsActive: true}
	}
}

func (registry) ListActive(context.Context) ([]domain.FeatureDef, error) { return nil, nil }
func (registry) FindByKeys(_ context.Context, keys []string) (map[string]domain.FeatureDef, error) {
	return defs, nil
}

type baseAccess struct{ synced []string }

func (b *baseAccess) Features(context.Context, string) ([]domain.ProductFeature, error) {
	return []domain.ProductFeature{
		{FeatureKey: "crm.enabled", Value: json.RawMessage("true")}, {FeatureKey: "receivable.enabled", Value: json.RawMessage("true")},
		{FeatureKey: "users.max_users", Value: json.RawMessage("2")}, {FeatureKey: "landing.max_pages", Value: json.RawMessage("3")},
	}, nil
}
func (b *baseAccess) SyncBaseAccess(_ context.Context, sku string) (int, error) {
	b.synced = append(b.synced, sku)
	return 4, nil
}

func feature(key, value string) repository.FeatureValue {
	return repository.FeatureValue{FeatureKey: key, Value: json.RawMessage(value)}
}

func strp(s string) *string { return &s }

func TestPackageLifecycle(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	tenants := testutil.NewTenantPair(t)
	scope := tenants.A.Scope
	ctx := platformContext(t, scope)
	if _, err := db.Exec(ctx, `INSERT INTO organizations (id, type, slug, name, status) VALUES ($1, 'customer', $2, 'Paket Test', 'active') ON CONFLICT DO NOTHING`,
		scope.OrganizationID(), "pkg-"+scope.OrganizationID()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		tx, err := db.Begin(context.Background())
		if err != nil {
			return
		}
		_, _ = tx.Exec(context.Background(), "SELECT set_config('app.organization_id', $1, true)", scope.OrganizationID())
		_, _ = tx.Exec(context.Background(), "DELETE FROM catalog_products WHERE organization_id = $1", scope.OrganizationID())
		_, _ = tx.Exec(context.Background(), "DELETE FROM catalog_product_categories WHERE organization_id = $1", scope.OrganizationID())
		_ = tx.Commit(context.Background())
	})

	products := service.NewProductService(repository.NewProductRepository(db), registry{}, service.WithFreeSKU("FREE"))
	base := &baseAccess{}
	svc := service.NewPackageService(repository.NewPackageRepository(db), products, registry{}, base, "FREE")
	must := func(p domain.Package, _ int, err error) domain.Package {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	all := func() []domain.Product {
		t.Helper()
		list, _, err := products.List(ctx, scope, repository.ProductListFilter{IncludeBaseSets: true})
		if err != nil {
			t.Fatal(err)
		}
		return list
	}

	// Dua frekuensi, satu kode listing, satu isi.
	in := service.PackageInput{Name: "Bisnis", MonthlyPrice: "100000", AnnualPrice: strp("1000000"), TaxPercent: "12", IsPublic: true,
		Features: []repository.FeatureValue{feature("users.max_users", "10")}, CardTexts: map[string]string{"users.max_users": " Tim 10 orang ", "crm.max_leads": ""}}
	bisnis := must(svc.Save(ctx, scope, "", in, ""))
	if bisnis.AnnualPrice == nil || *bisnis.AnnualPrice != "1000000.00" || len(bisnis.CardTexts) != 1 || bisnis.CardTexts["users.max_users"] != "Tim 10 orang" {
		t.Fatalf("package = %+v", bisnis)
	}
	list := all()
	if len(list) != 2 || list[0].ListingCode != "bisnis" || list[1].ListingCode != "bisnis" || list[0].CategoryID == nil ||
		len(list[0].Features) != 1 || len(list[1].Features) != 1 || list[0].Unit != "paket" {
		t.Fatalf("products = %+v", list)
	}

	// Nama kembar tidak bentrok; yang lebih murah tampil lebih dulu.
	murah := must(svc.Save(ctx, scope, "", service.PackageInput{Name: "Bisnis!", MonthlyPrice: "50000", IsPublic: true}, ""))
	for _, p := range all() {
		want := 1
		if p.ID == murah.ID {
			want = 0
			if p.ListingCode != "bisnis-2" {
				t.Fatalf("code = %q", p.ListingCode)
			}
		}
		if p.ListingOrder != want {
			t.Fatalf("%s order = %d, want %d", p.ListingCode, p.ListingOrder, want)
		}
	}

	// Mematikan tahunan hanya menghapus produk tahunan; mengganti nama tidak mengganti kode.
	in.AnnualPrice, in.Name = nil, "Bisnis Plus"
	if got := must(svc.Save(ctx, scope, bisnis.ID, in, "")); got.ID != bisnis.ID || got.AnnualPrice != nil || got.Name != "Bisnis Plus" {
		t.Fatalf("package = %+v", got)
	}
	if n := len(all()); n != 2 {
		t.Fatalf("products = %d", n)
	}
	in.AnnualPrice = strp("900000")
	must(svc.Save(ctx, scope, bisnis.ID, in, ""))

	// Hapus membawa kedua frekuensi, urungkan mengembalikan keduanya.
	ids, err := svc.Delete(ctx, scope, bisnis.ID, "")
	if err != nil || len(ids) != 2 || len(all()) != 1 {
		t.Fatalf("deleted %v err=%v", ids, err)
	}
	if err := svc.Restore(ctx, scope, ids, ""); err != nil || len(all()) != 3 {
		t.Fatalf("restore err=%v", err)
	}

	// Paket "jual halaman" menulis angka yang tertulis di kartu.
	resell := must(svc.Save(ctx, scope, "", service.PackageInput{Name: "Agensi", Features: []repository.FeatureValue{feature("landing.page_activation", "true")}}, ""))
	if len(resell.Features) != 2 || resell.IsPublic {
		t.Fatalf("features = %+v", resell.Features)
	}

	for name, bad := range map[string]service.PackageInput{
		"published without a price": {Name: "X", IsPublic: true},
		"no name":                   {MonthlyPrice: "1"},
		"quota with module off":     {Name: "X", Features: []repository.FeatureValue{feature("crm.enabled", "false"), feature("crm.max_leads", "5")}},
		"yearly without a price":    {Name: "X", MonthlyPrice: "1", AnnualPrice: strp("0")},
	} {
		if _, _, err := svc.Save(ctx, scope, "", bad, ""); err == nil {
			t.Fatalf("%s: want an error", name)
		}
	}

	// Produk sistem.
	system := func(sku, name string) domain.Product {
		t.Helper()
		p, err := repository.NewProductRepository(db).Create(ctx, scope, repository.CreateProductParams{SKU: sku, Name: name, Unit: "paket", BasePrice: "0", TaxPercent: "0",
			IsActive: true, Pricing: pricing.Attributes{ChargeType: pricing.Recurring, Frequency: pricing.Monthly, PaymentTiming: pricing.Prepaid}})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	free, baseSet := system("FREE", "Free"), system(domain.SKUBaseTenant, "Dasar Tenant")
	off, sku, pub := false, "LAIN", repository.ListingParams{IsPublic: true, ListingCode: "dasar"}
	for name, err := range map[string]error{
		"delete free package":  second(svc.Delete(ctx, scope, free.ID, "")),
		"delete free product":  products.Delete(ctx, scope, free.ID, ""),
		"deactivate base":      second(products.Update(ctx, scope, baseSet.ID, repository.UpdateProductParams{IsActive: &off}, true, true)),
		"change free sku":      second(products.Update(ctx, scope, free.ID, repository.UpdateProductParams{SKU: &sku}, true, true)),
		"publish the base set": second(products.Update(ctx, scope, baseSet.ID, repository.UpdateProductParams{Listing: &pub}, true, true)),
	} {
		if !errors.Is(err, service.ErrSystemProduct) {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	saved, synced, err := svc.Save(ctx, scope, baseSet.ID, service.PackageInput{Name: "Dasar Tenant", IsPublic: true, MonthlyPrice: "5",
		Features: []repository.FeatureValue{feature("users.max_users", "3")}}, "")
	if err != nil || synced != 4 || saved.IsPublic || saved.MonthlyPrice != "0.00" || strings.Join(base.synced, ",") != domain.SKUBaseTenant {
		t.Fatalf("base set = %+v synced=%d err=%v", saved, synced, err)
	}
	packages, baseSets, err := svc.List(ctx, scope)
	if err != nil || len(packages) != 4 || len(baseSets) != 1 || packages[0].System != domain.PackageFree {
		t.Fatalf("packages = %d base = %d err = %v", len(packages), len(baseSets), err)
	}
	if visible, _, _ := products.List(ctx, scope, repository.ProductListFilter{}); len(visible) != 5 {
		t.Fatalf("the ordinary product list must hide the base set, got %d", len(visible))
	}
	if other, _, _ := products.List(ctx, scope, repository.ProductListFilter{ExcludePackages: true}); len(other) != 1 || other[0].ID != free.ID {
		t.Fatalf("other products = %+v", other)
	}

	var appErr *coreerrors.AppError
	if _, _, err := svc.Save(platformContext(t, tenants.B.Scope), tenants.B.Scope, bisnis.ID, in, ""); !errors.As(err, &appErr) || appErr.Status != 404 {
		t.Fatalf("other organization: err = %v", err)
	}
}

func second[T any](_ T, err error) error { return err }

func platformContext(t *testing.T, scope coretenant.Scope) context.Context {
	t.Helper()
	tc, err := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
		OrganizationID: scope.OrganizationID(), OrganizationSlug: "platform-test",
		OrganizationType: coretenant.OrganizationTypePlatform, OrganizationStatus: coretenant.OrganizationStatusActive,
		MembershipID: "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", MembershipStatus: "active", MembershipVersion: 1,
		ResolutionSource: coretenant.ResolutionSourceSession, DataPlacement: coretenant.DataPlacementShared,
	})
	if err != nil {
		t.Fatal(err)
	}
	return coretenant.WithContext(context.Background(), tc)
}
