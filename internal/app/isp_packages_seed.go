package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/config"
	coretenant "zyad.cloud/internal/core/tenant"
	catalogdomain "zyad.cloud/internal/modules/catalog/domain"
	catalogrepo "zyad.cloud/internal/modules/catalog/repository"
	catalogservice "zyad.cloud/internal/modules/catalog/service"
	organizationrepo "zyad.cloud/internal/modules/organization/repository"
	productrepo "zyad.cloud/internal/modules/product/repository"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/shared/pricing"
)

const gbBytes int64 = 1024 * 1024 * 1024

// ISPPackageSpec mendefinisikan satu paket langganan Zyad Cloud untuk ISP & RT/RW Net.
// Dipakai oleh seeder production (`cmd/seed -name isp-packages`) dan diuji kesesuaiannya
// terhadap registry fitur, validasi CheckPackage, serta urutan nilai antar tier.
type ISPPackageSpec struct {
	Code         string
	Name         string
	Description  string
	TaxPercent   string
	MonthlyPrice string
	AnnualPrice  *string
	IsPublic     bool
	IsFree       bool
	Features     []catalogdomain.ProductFeature
	CardTexts    map[string]string
}

// ISPPackageCatalog mengembalikan paketisasi resmi Zyad Cloud untuk ISP & RT/RW Net
// siap deploy ke production: Free, Starter RT/RW Net, Bisnis ISP Pro, dan Skala ISP.
func ISPPackageCatalog() []ISPPackageSpec {
	ptr := func(v string) *string { return &v }
	b := func(key string, v bool) catalogdomain.ProductFeature {
		return catalogdomain.ProductFeature{FeatureKey: key, Value: json.RawMessage(strconv.FormatBool(v))}
	}
	n := func(key string, v int64) catalogdomain.ProductFeature {
		return catalogdomain.ProductFeature{FeatureKey: key, Value: json.RawMessage(strconv.FormatInt(v, 10))}
	}

	starterAnnual := ptr("490000")
	bisnisAnnual := ptr("1490000")
	skalaAnnual := ptr("2990000")

	return []ISPPackageSpec{
		{
			Code:         "free",
			Name:         "Free",
			Description:  "Uji coba website Page Editor, form PSB ke CRM, dan penagihan dasar sebelum menghubungkan MikroTik.",
			TaxPercent:   "0",
			MonthlyPrice: "0",
			AnnualPrice:  nil,
			IsPublic:     true,
			IsFree:       true,
			Features:     FreePlanFeatures(),
			CardTexts: map[string]string{
				"users.max_users":                   "Hingga 2 akun tim",
				"crm.max_contacts":                  "Hingga 100 kontak pelanggan",
				"crm.max_leads":                     "Hingga 50 prospek PSB",
				"landing.max_pages":                 "3 halaman Page Editor gratis",
				"receivable.max_invoices_per_month": "10 invoice per bulan (DOKU QRIS/VA)",
				"storage.max_bytes":                 "Storage 500 MB",
			},
		},
		{
			Code:         "starter-isp",
			Name:         "Starter RT/RW Net",
			Description:  "Untuk RT/RW Net rintisan: 1 router MikroTik, import PPPoE, tagihan WA + DOKU, dan auto-isolir.",
			TaxPercent:   "0",
			MonthlyPrice: "49000",
			AnnualPrice:  starterAnnual,
			IsPublic:     true,
			Features: withPositions(
				b("mikrotik.enabled", true),
				n("mikrotik.max_routers", 1),
				n("users.max_users", 3),
				n("crm.max_contacts", 300),
				n("crm.max_leads", 500),
				n("crm.max_companies", 100),
				n("crm.max_deals", 200),
				n("crm.max_pipelines", 2),
				n("crm.max_quotations_per_month", 100),
				n("crm.max_sales_orders_per_month", 100),
				n("receivable.max_invoices_per_month", 250),
				n("landing.max_pages", 5),
				n("landing.max_sections_per_page", 20),
				n("domain.max_domains", 1),
				n("storage.max_bytes", 2*gbBytes),
				n("whatsapp.max_sessions", 1),
				n("social.max_service_areas", 15),
			),
			CardTexts: map[string]string{
				"mikrotik.enabled":                  "MikroTik ROS v6/v7 & auto-isolir + /isolir",
				"mikrotik.max_routers":              "1 router MikroTik (VPN tanpa IP publik)",
				"receivable.max_invoices_per_month": "Hingga 250 invoice berulang / bulan",
				"crm.max_contacts":                  "Hingga 300 kontak pelanggan PPPoE",
				"landing.max_pages":                 "5 halaman website Page Editor gratis",
				"users.max_users":                   "Hingga 3 user (admin & teknisi)",
				"storage.max_bytes":                 "Storage 2 GB",
			},
		},
		{
			Code:         "bisnis-isp",
			Name:         "Bisnis ISP Pro",
			Description:  "Untuk RT/RW Net & ISP berkembang: multi-router, Tema Pro Non-Editor siap pakai, dan domain sendiri.",
			TaxPercent:   "0",
			MonthlyPrice: "149000",
			AnnualPrice:  bisnisAnnual,
			IsPublic:     true,
			Features: withPositions(
				b("mikrotik.enabled", true),
				n("mikrotik.max_routers", 5),
				b("landing.pro_themes", true),
				b("landing.custom_domain", true),
				n("domain.max_custom_domains", 1),
				n("users.max_users", 10),
				n("crm.max_contacts", 1500),
				n("crm.max_leads", 2500),
				n("crm.max_companies", 300),
				n("crm.max_deals", 1000),
				n("crm.max_pipelines", 5),
				n("crm.max_quotations_per_month", 500),
				n("crm.max_sales_orders_per_month", 500),
				n("receivable.max_invoices_per_month", 1000),
				n("landing.max_pages", 15),
				n("landing.max_sections_per_page", 30),
				n("domain.max_domains", 3),
				n("storage.max_bytes", 10*gbBytes),
				n("whatsapp.max_sessions", 2),
				n("social.max_service_areas", 50),
			),
			CardTexts: map[string]string{
				"mikrotik.enabled":                  "MikroTik ROS v6/v7 & auto-isolir + /isolir",
				"landing.pro_themes":                "Tema Pro Non-Editor khusus ISP (anti-rusak)",
				"landing.custom_domain":             "Domain sendiri (SSL otomatis)",
				"mikrotik.max_routers":              "Hingga 5 router MikroTik",
				"receivable.max_invoices_per_month": "Hingga 1.000 invoice berulang / bulan",
				"crm.max_contacts":                  "Hingga 1.500 kontak pelanggan",
				"users.max_users":                   "Hingga 10 user tim operasional",
				"storage.max_bytes":                 "Storage 10 GB",
			},
		},
		{
			Code:         "skala-isp",
			Name:         "Skala ISP",
			Description:  "Untuk ISP multi-POP & reseller: hingga 20 router, invoice tanpa batas, Tema Pro, dan 3 domain sendiri.",
			TaxPercent:   "0",
			MonthlyPrice: "299000",
			AnnualPrice:  skalaAnnual,
			IsPublic:     true,
			Features: withPositions(
				b("mikrotik.enabled", true),
				n("mikrotik.max_routers", 20),
				b("landing.pro_themes", true),
				b("landing.custom_domain", true),
				n("domain.max_custom_domains", 3),
				b("landing.page_activation", true),
				n("users.max_users", 25),
				n("crm.max_contacts", 10000),
				n("landing.max_pages", 30),
				n("landing.max_sections_per_page", 40),
				n("storage.max_bytes", 25*gbBytes),
				n("whatsapp.max_sessions", 5),
				n("social.max_service_areas", 200),
			),
			CardTexts: map[string]string{
				"mikrotik.enabled":                  "MikroTik ROS v6/v7 & auto-isolir + /isolir",
				"landing.pro_themes":                "Tema Pro Non-Editor khusus ISP (anti-rusak)",
				"landing.custom_domain":             "Hingga 3 domain sendiri (SSL otomatis)",
				"landing.page_activation":           "Jual landing page ke klien / mitra",
				"mikrotik.max_routers":              "Hingga 20 router MikroTik (multi-POP)",
				"receivable.max_invoices_per_month": "Invoice bulanan tanpa batas",
				"crm.max_contacts":                  "Hingga 10.000 kontak pelanggan",
				"users.max_users":                   "Hingga 25 user lintas divisi",
				"storage.max_bytes":                 "Storage 25 GB",
			},
		},
	}
}

// ISPPackageSeedOptions mengatur eksekusi seeder paketisasi ISP production.
type ISPPackageSeedOptions struct {
	Apply         bool // default false = DRY-RUN
	ArchiveLegacy bool // bila true + Apply: sembunyikan (is_public=false) paket publik non-ISP lama
}

// SeedISPPackages menyelaraskan set akses dasar dan 4 paket ISP resmi Zyad Cloud di katalog platform.
// Idempoten: pemanggilan ulang tidak membuat duplikat; default adalah DRY-RUN kecuali opts.Apply=true.
func SeedISPPackages(ctx context.Context, cfg config.Config, db *database.Pool, opts ISPPackageSeedOptions, out io.Writer) error {
	registry := catalogFeatureRegistry{features: productrepo.NewFeatureRepository(db)}
	productRepo := catalogrepo.NewProductRepository(db)
	productSvc := catalogservice.NewProductService(productRepo, registry, catalogservice.WithFreeSKU(cfg.SelfServe.FreeProductSKU))
	pkgRepo := catalogrepo.NewPackageRepository(db)
	scope, err := newPlatformScopeResolver(organizationrepo.NewOrganizationRepository(db)).PlatformScope(ctx)
	if err != nil {
		return fmt.Errorf("resolve platform scope: %w", err)
	}

	specs := ISPPackageCatalog()
	// Pastikan seluruh feature_key pada katalog ISP sudah terdaftar di product_features.
	missingDefs, err := findMissingFeatureDefs(ctx, registry, specs)
	if err != nil {
		return err
	}
	if len(missingDefs) > 0 {
		return fmt.Errorf("feature registry belum lengkap (jalankan migrate up dulu): %s", strings.Join(missingDefs, ", "))
	}

	existing, err := listAllPlatformProducts(ctx, productSvc, scope)
	if err != nil {
		return err
	}
	bySKU := map[string]catalogdomain.Product{}
	monthlyByCode := map[string]catalogdomain.Product{}
	for _, p := range existing {
		if p.SKU != "" {
			bySKU[strings.ToUpper(p.SKU)] = p
		}
		if p.ListingCode != "" && p.Pricing.Frequency == pricing.Monthly {
			monthlyByCode[strings.ToLower(p.ListingCode)] = p
		}
	}

	// Kumpulkan daftar aksi untuk laporan DRY-RUN / APPLY.
	var missingBase []string
	for _, set := range baseSetProducts {
		sku, _, _ := baseSetFor(set.Kind)
		if _, ok := bySKU[strings.ToUpper(sku)]; !ok {
			missingBase = append(missingBase, sku+" ("+set.Name+")")
		}
	}

	managedCodes := map[string]bool{}
	for _, s := range specs {
		managedCodes[strings.ToLower(s.Code)] = true
	}
	freeSKUUpper := strings.ToUpper(strings.TrimSpace(cfg.SelfServe.FreeProductSKU))
	var legacyPublic []catalogdomain.Product
	for _, p := range existing {
		if !p.IsPublic || !p.IsActive {
			continue
		}
		if strings.EqualFold(p.SKU, freeSKUUpper) || managedCodes[strings.ToLower(p.ListingCode)] {
			continue
		}
		legacyPublic = append(legacyPublic, p)
	}

	if opts.Apply {
		fmt.Fprintln(out, "MODE: APPLY (menulis ke katalog platform)")
	} else {
		fmt.Fprintln(out, "MODE: DRY-RUN (tidak ada yang ditulis; tambahkan -apply untuk menjalankan)")
	}
	if len(missingBase) > 0 {
		fmt.Fprintf(out, "\nSet akses dasar yang akan dibuat: %s\n", strings.Join(missingBase, ", "))
	} else {
		fmt.Fprintln(out, "\nSet akses dasar: sudah lengkap (BASE-TENANT & BASE-CUSTOMER)")
	}

	fmt.Fprintln(out, "\nPaketisasi ISP & RT/RW Net:")
	for _, spec := range specs {
		action := "CREATE"
		if spec.IsFree {
			if _, ok := bySKU[freeSKUUpper]; ok {
				action = "UPDATE"
			}
		} else if _, ok := monthlyByCode[strings.ToLower(spec.Code)]; ok {
			action = "UPDATE"
		}
		annualText := "-"
		if spec.AnnualPrice != nil {
			annualText = "Rp " + *spec.AnnualPrice + "/thn"
		}
		fmt.Fprintf(out, "  [%-6s] %-20s code=%-12s bulanan=Rp %-8s tahunan=%-16s pajak=%s%% fitur=%d\n",
			action, spec.Name, spec.Code, spec.MonthlyPrice, annualText, spec.TaxPercent, len(spec.Features))
	}

	if len(legacyPublic) > 0 {
		status := "dibiarkan publik (tambahkan -archive-legacy untuk menyembunyikan dari /harga)"
		if opts.ArchiveLegacy {
			status = "akan disembunyikan (is_public=false, data kontrak tetap aman)"
		}
		fmt.Fprintf(out, "\nPaket publik non-ISP lama (%d): %s\n", len(legacyPublic), status)
		for _, p := range legacyPublic {
			fmt.Fprintf(out, "  - %s (%s, code=%s, Rp %s/%s)\n", p.SKU, p.Name, p.ListingCode, p.BasePrice, p.Pricing.Frequency)
		}
	}

	if !opts.Apply {
		return nil
	}

	actorID := resolveSeedActorID(ctx, db, cfg.SelfServe.BotEmail)

	// 1. Pastikan set akses dasar tersedia.
	if err := createMissingBaseSets(ctx, db, scope, productSvc, actorID); err != nil {
		return fmt.Errorf("create base sets: %w", err)
	}

	// 2. Baca akses dasar tenant untuk CompletePackage & CheckPackage.
	baseFeatures, err := baseSetFeatures(ctx, productSvc, scope, BaseTenantSKU, BaseTenantFeatures())
	if err != nil {
		return fmt.Errorf("load base tenant features: %w", err)
	}

	// 3. Upsert keempat paket ISP.
	for _, spec := range specs {
		completed := spec.Features
		if !spec.IsFree {
			completed = catalogdomain.CompletePackage(spec.Features, baseFeatures)
		}
		if err := catalogdomain.CheckPackage(completed, baseFeatures); err != nil {
			return fmt.Errorf("validasi paket %s: %w", spec.Name, err)
		}
		featureVals := toRepoFeatureValues(completed)

		if spec.IsFree {
			if err := upsertFreePackage(ctx, db, scope, productSvc, pkgRepo, cfg.SelfServe.FreeProductSKU, spec, featureVals, actorID); err != nil {
				return fmt.Errorf("upsert paket Free: %w", err)
			}
			continue
		}

		existingID := ""
		if cur, ok := monthlyByCode[strings.ToLower(spec.Code)]; ok {
			existingID = cur.ID
		}
		if _, err := pkgRepo.Save(ctx, scope, catalogrepo.SavePackageParams{
			ID:           existingID,
			Code:         spec.Code,
			Name:         spec.Name,
			Description:  spec.Description,
			TaxPercent:   spec.TaxPercent,
			MonthlyPrice: spec.MonthlyPrice,
			AnnualPrice:  spec.AnnualPrice,
			IsPublic:     spec.IsPublic,
			Listed:       true,
			Features:     featureVals,
			CardTexts:    spec.CardTexts,
			UserID:       actorID,
		}); err != nil {
			return fmt.Errorf("save paket %s: %w", spec.Name, err)
		}
	}

	// 4. Opsional: sembunyikan paket publik non-ISP lama (is_public=false, bukan soft-delete).
	if opts.ArchiveLegacy && len(legacyPublic) > 0 {
		if err := hideLegacyPublicProducts(ctx, db, scope.OrganizationID(), legacyPublic, actorID); err != nil {
			return fmt.Errorf("archive legacy packages: %w", err)
		}
		fmt.Fprintf(out, "\nARCHIVED: %d paket publik non-ISP lama disembunyikan (is_public=false)\n", len(legacyPublic))
	}

	fmt.Fprintln(out, "\nAPPLIED: 4 paket ISP Zyad Cloud siap di katalog platform.")
	fmt.Fprintln(out, "Langkah lanjutan (bila ada workspace lama ber-akses default): go run ./cmd/accessmigrate free-plan --apply")
	return nil
}

func upsertFreePackage(
	ctx context.Context,
	db *database.Pool,
	scope coretenant.Scope,
	products catalogservice.ProductService,
	pkgRepo catalogrepo.PackageRepository,
	freeSKU string,
	spec ISPPackageSpec,
	features []catalogrepo.FeatureValue,
	actorID string,
) error {
	cur, err := products.FindBySKU(ctx, scope, freeSKU)
	if err != nil {
		if !isProductNotFound(err) {
			return err
		}
		catID, catErr := ensurePackageCategory(ctx, db, scope.OrganizationID(), actorID)
		if catErr != nil {
			return catErr
		}
		created, createErr := products.Create(ctx, scope, catalogservice.ProductInput{
			SKU:         freeSKU,
			Name:        spec.Name,
			Description: spec.Description,
			Unit:        "paket",
			CategoryID:  catID,
			BasePrice:   "0",
			TaxPercent:  "0",
			IsActive:    true,
			Platform:    true,
			Features:    features,
			Pricing:     pricing.Attributes{ChargeType: pricing.Recurring, Frequency: pricing.Monthly, PaymentTiming: pricing.Prepaid},
			Listing:     catalogrepo.ListingParams{IsPublic: true, ListingCode: spec.Code, ListingOrder: 0},
		}, actorID)
		if createErr != nil {
			return createErr
		}
		cur = created
	}
	_, err = pkgRepo.Save(ctx, scope, catalogrepo.SavePackageParams{
		ID:           cur.ID,
		Code:         spec.Code,
		Name:         spec.Name,
		Description:  spec.Description,
		TaxPercent:   "0",
		MonthlyPrice: "0",
		AnnualPrice:  nil,
		IsPublic:     true,
		Listed:       true,
		Features:     features,
		CardTexts:    spec.CardTexts,
		UserID:       actorID,
	})
	return err
}

func ensurePackageCategory(ctx context.Context, db *database.Pool, orgID, actorID string) (string, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.organization_id', $1, true)", orgID); err != nil {
		return "", err
	}
	var id string
	err = tx.QueryRow(ctx, `SELECT id::text FROM catalog_product_categories WHERE organization_id = $1 AND deleted_at IS NULL ORDER BY position, lower(name) LIMIT 1`, orgID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		var by any
		if actorID != "" {
			by = actorID
		}
		err = tx.QueryRow(ctx, `INSERT INTO catalog_product_categories (organization_id, name, position, created_by) VALUES ($1, 'Paket ISP & RT/RW Net', 0, $2) RETURNING id::text`, orgID, by).Scan(&id)
	}
	if err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

func hideLegacyPublicProducts(ctx context.Context, db *database.Pool, orgID string, products []catalogdomain.Product, actorID string) error {
	ids := make([]string, len(products))
	for i, p := range products {
		ids[i] = p.ID
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.organization_id', $1, true)", orgID); err != nil {
		return err
	}
	var by any
	if actorID != "" {
		by = actorID
	}
	if _, err := tx.Exec(ctx, `UPDATE catalog_products SET is_public = false, updated_by = $3, updated_at = now()
		WHERE organization_id = $1 AND id::text = ANY($2) AND deleted_at IS NULL`, orgID, ids, by); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func findMissingFeatureDefs(ctx context.Context, registry catalogFeatureRegistry, specs []ISPPackageSpec) ([]string, error) {
	seen := map[string]bool{}
	var keys []string
	for _, s := range specs {
		for _, f := range s.Features {
			if !seen[f.FeatureKey] {
				seen[f.FeatureKey] = true
				keys = append(keys, f.FeatureKey)
			}
		}
	}
	for _, f := range append(BaseTenantFeatures(), BaseCustomerFeatures()...) {
		if !seen[f.FeatureKey] {
			seen[f.FeatureKey] = true
			keys = append(keys, f.FeatureKey)
		}
	}
	defs, err := registry.FindByKeys(ctx, keys)
	if err != nil {
		return nil, fmt.Errorf("read feature registry: %w", err)
	}
	var missing []string
	for _, k := range keys {
		if def, ok := defs[k]; !ok || !def.IsActive {
			missing = append(missing, k)
		}
	}
	return missing, nil
}

func listAllPlatformProducts(ctx context.Context, products catalogservice.ProductService, scope coretenant.Scope) ([]catalogdomain.Product, error) {
	var all []catalogdomain.Product
	for offset := 0; ; {
		page, total, err := products.List(ctx, scope, catalogrepo.ProductListFilter{
			Limit: 100, Offset: offset, IncludeBaseSets: true,
		})
		if err != nil {
			return nil, fmt.Errorf("list platform products: %w", err)
		}
		all = append(all, page...)
		offset += len(page)
		if len(page) == 0 || int64(offset) >= total {
			break
		}
	}
	return all, nil
}

func resolveSeedActorID(ctx context.Context, db *database.Pool, botEmail string) string {
	if id, err := (&botUser{db: db, email: botEmail}).ID(ctx); err == nil {
		return id
	}
	var id string
	if err := db.QueryRow(ctx, `SELECT id::text FROM users WHERE deleted_at IS NULL ORDER BY created_at ASC LIMIT 1`).Scan(&id); err == nil {
		return id
	}
	return ""
}

func toRepoFeatureValues(in []catalogdomain.ProductFeature) []catalogrepo.FeatureValue {
	out := make([]catalogrepo.FeatureValue, len(in))
	for i, f := range in {
		out[i] = catalogrepo.FeatureValue{FeatureKey: f.FeatureKey, Value: f.Value, Position: i + 1}
	}
	return out
}
