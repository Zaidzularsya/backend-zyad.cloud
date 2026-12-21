package app

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"

	coretenant "zyad.cloud/internal/core/tenant"
	catalogdomain "zyad.cloud/internal/modules/catalog/domain"
	"zyad.cloud/internal/platform/database"
)

// Akses dasar disimpan sebagai produk sistem di katalog platform (pola yang sama dengan paket Free)
// supaya angkanya bisa diubah dari console. SKU-nya tidak pernah tampil ke pembeli.
const (
	BaseTenantSKU   = catalogdomain.SKUBaseTenant
	BaseCustomerSKU = catalogdomain.SKUBaseCustomer
)

const (
	baseTenantStorageBytes   int64 = 500 * 1024 * 1024
	baseCustomerStorageBytes int64 = 100 * 1024 * 1024
)

// workspaceKind menentukan akses dasar mana yang diterima sebuah workspace.
type workspaceKind string

const (
	workspacePlatform workspaceKind = "platform" // tidak dibatasi entitlement
	workspaceTenant   workspaceKind = "tenant"
	// workspaceTenantCustomer: dibuat oleh checkout publik tenant; tidak pernah menerima paket Free.
	workspaceTenantCustomer workspaceKind = "tenant_customer"
	// workspacePaidCustomer: pelanggan tenant yang sedang memakai paket Zyad. Akses dasarnya sama dengan
	// tenant, karena batas kecil pelanggan tidak boleh mengurangi paket yang ia beli.
	workspacePaidCustomer workspaceKind = "tenant_customer_paid"
)

func (k workspaceKind) boughtFromTenant() bool {
	return k == workspaceTenantCustomer || k == workspacePaidCustomer
}

func baseBool(key string) catalogdomain.ProductFeature {
	return catalogdomain.ProductFeature{FeatureKey: key, Value: json.RawMessage("true")}
}

func baseInt(key string, v int64) catalogdomain.ProductFeature {
	return catalogdomain.ProductFeature{FeatureKey: key, Value: json.RawMessage(strconv.FormatInt(v, 10))}
}

func withPositions(features ...catalogdomain.ProductFeature) []catalogdomain.ProductFeature {
	for i := range features {
		features[i].Position = i + 1
	}
	return features
}

// BaseTenantFeatures adalah akses dasar tenant Zyad. Kuota yang tidak tercantum (mis. crm.max_leads,
// domain.max_domains) sengaja kosong: tanpa baris berarti tanpa batas, sehingga paket berbayar yang tidak
// menyebutnya tidak tiba-tiba dibatasi.
func BaseTenantFeatures() []catalogdomain.ProductFeature {
	return withPositions(
		baseBool("crm.enabled"), baseBool("crm.pipeline"), baseBool("crm.lead_form"), baseInt("crm.max_contacts", 100),
		baseBool("landing.enabled"), baseInt("landing.max_sections_per_page", 12), baseInt("landing.max_pages", 3),
		baseBool("domain.enabled"),
		baseBool("users.invite_user"), baseInt("users.max_users", 2),
		baseInt("storage.max_bytes", baseTenantStorageBytes),
		baseBool("receivable.enabled"), baseBool("receivable.online_payment"),
		baseBool("whatsapp.enabled"),
	)
}

// BaseCustomerFeatures adalah akses dasar pelanggan produk tenant. Semua kuota ditulis eksplisit karena
// workspace ini tidak pernah punya paket Free yang membatasinya.
func BaseCustomerFeatures() []catalogdomain.ProductFeature {
	return withPositions(
		baseBool("crm.enabled"), baseBool("crm.pipeline"), baseBool("crm.lead_form"), baseInt("crm.max_contacts", 50),
		baseInt("crm.max_leads", 25), baseInt("crm.max_companies", 25), baseInt("crm.max_deals", 10), baseInt("crm.max_pipelines", 1),
		baseInt("crm.max_quotations_per_month", 5), baseInt("crm.max_sales_orders_per_month", 5),
		baseBool("landing.enabled"), baseInt("landing.max_sections_per_page", 12), baseInt("landing.max_pages", 1),
		baseBool("domain.enabled"), baseInt("domain.max_domains", 1),
		baseInt("users.max_users", 1),
		baseInt("storage.max_bytes", baseCustomerStorageBytes),
	)
}

// baseSetFor mengembalikan SKU dan definisi kode akses dasar; ok=false untuk organisasi platform.
func baseSetFor(kind workspaceKind) (sku string, fallback []catalogdomain.ProductFeature, ok bool) {
	switch kind {
	case workspaceTenant, workspacePaidCustomer:
		return BaseTenantSKU, BaseTenantFeatures(), true
	case workspaceTenantCustomer:
		return BaseCustomerSKU, BaseCustomerFeatures(), true
	default:
		return "", nil, false
	}
}

// baseSetFeatures membaca set dasar dari katalog; produk yang belum dibuat memakai definisi di kode,
// supaya workspace baru tidak pernah kosong hanya karena seed belum dijalankan.
func baseSetFeatures(ctx context.Context, products defaultAccessProducts, scope coretenant.Scope, sku string, fallback []catalogdomain.ProductFeature) ([]catalogdomain.ProductFeature, error) {
	product, err := products.FindBySKU(ctx, scope, sku)
	if isProductNotFound(err) {
		return fallback, nil
	}
	if err != nil {
		return nil, err
	}
	return product.Features, nil
}

// catalogBaseAccess memenuhi catalogservice.BaseAccess: isi set dasar dan penerapannya ke semua workspace.
type catalogBaseAccess struct{ baseAccessSyncer }

func (a catalogBaseAccess) Features(ctx context.Context, sku string) ([]catalogdomain.ProductFeature, error) {
	fallback := BaseTenantFeatures()
	if sku == BaseCustomerSKU {
		fallback = BaseCustomerFeatures()
	}
	scope, err := a.provisioner.scopes.PlatformScope(ctx)
	if err != nil {
		return nil, err
	}
	return baseSetFeatures(ctx, a.provisioner.products, scope, sku, fallback)
}

type workspaceKinds interface {
	WorkspaceKind(ctx context.Context, organizationID string) (workspaceKind, error)
}

// organizationKinds membaca jenis workspace dari tabel organizations (tanpa RLS).
type organizationKinds struct{ db *database.Pool }

func (k organizationKinds) WorkspaceKind(ctx context.Context, organizationID string) (workspaceKind, error) {
	var kind string
	err := k.db.QueryRow(ctx, `SELECT `+workspaceKindSQL+` FROM organizations o WHERE o.id = $1::uuid`, organizationID).Scan(&kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errors.New("workspace not found")
	}
	return workspaceKind(kind), err
}

const workspaceKindSQL = `CASE
	WHEN o.type = 'platform' THEN 'platform'
	WHEN COALESCE(o.metadata ->> '` + tenantCheckoutMetadataKey + `', '') <> '' THEN
		CASE WHEN EXISTS (
			SELECT 1 FROM organization_entitlements c
			WHERE c.organization_id = o.id AND c.source = 'contract' AND c.status = 'active'
				AND (c.effective_until IS NULL OR c.effective_until > now())
		) THEN 'tenant_customer_paid' ELSE 'tenant_customer' END
	ELSE 'tenant'
END`
