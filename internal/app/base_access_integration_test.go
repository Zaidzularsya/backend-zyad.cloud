//go:build integration

package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	crmdomain "zyad.cloud/internal/modules/crm/domain"
	organizationrepo "zyad.cloud/internal/modules/organization/repository"
	organizationservice "zyad.cloud/internal/modules/organization/service"
	productrepo "zyad.cloud/internal/modules/product/repository"
	"zyad.cloud/internal/platform/database/testutil"
)

// Pelanggan tenant membeli dari dua penjual: paket Zyad menang, lalu kembali ke produk tenant, lalu ke
// akses dasar pelanggan. Paket Free tidak pernah muncul.
func TestTenantCustomerAccessAcrossTwoSellers(t *testing.T) {
	db := testutil.OpenTestDatabaseKeepNotificationData(t)
	ctx := context.Background()
	code := testutil.UniqueCode("base")
	var org string
	if err := db.QueryRow(ctx, `INSERT INTO organizations (type, slug, name, status, timezone, locale, data_placement, metadata)
		VALUES ('customer', lower(replace($1, '.', '-')), 'Base Access Test', 'active', 'Asia/Jakarta', 'id-ID', 'shared', jsonb_build_object($2::text, 'tenant-x'))
		RETURNING id::text`, code, tenantCheckoutMetadataKey).Scan(&org); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `DELETE FROM organization_entitlements WHERE organization_id = $1`, org)
		_, _ = db.Exec(context.Background(), `DELETE FROM organizations WHERE id = $1`, org)
	})

	kind, err := organizationKinds{db: db}.WorkspaceKind(ctx, org)
	if err != nil || kind != workspaceTenantCustomer {
		t.Fatalf("kind=%q err=%v", kind, err)
	}
	registry := catalogFeatureRegistry{features: productrepo.NewFeatureRepository(db)}
	repo := organizationrepo.NewEntitlementRepository(db)
	svc := organizationservice.NewContractEntitlementService(repo)
	provisioner := defaultAccessProvisioner{
		scopes: daScopes{}, products: &daProducts{},
		features: registry, writer: svc, kinds: organizationKinds{db: db}, sku: "FREE",
	}
	writer := tenantEntitlementWriter{svc: svc, registry: registry, defaults: provisioner}
	users := func() float64 {
		t.Helper()
		e, err := repo.FindEffective(ctx, org, "users.max_users", time.Now().Add(time.Second))
		if err != nil {
			t.Fatal(err)
		}
		return e.Limits["limit"].(float64)
	}
	snap := func(n string) []crmdomain.FeatureSnapshot {
		return []crmdomain.FeatureSnapshot{{FeatureKey: "users.max_users", Value: json.RawMessage(n)}}
	}
	step := func(name string, err error, want float64) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := users(); got != want {
			t.Fatalf("%s: users.max_users = %v, want %v", name, got, want)
		}
	}
	// has: apakah fitur itu punya baris berlaku saat ini.
	has := func(key string) bool {
		t.Helper()
		_, err := repo.FindEffective(ctx, org, key, time.Now().Add(time.Second))
		return err == nil
	}
	step("created", provisioner.ProvisionDefaultAccess(ctx, org), 1)
	step("zyad package", writer.GrantContract(ctx, org, "ctr-zyad", "Z-1", snap("10"), "", true), 10)
	// Paket Zyad tidak menulis kuota lead dan modul tagihan: keduanya harus mengikuti Dasar Tenant.
	if has("crm.max_leads") || !has("receivable.enabled") {
		t.Fatalf("paid workspace: lead cap = %v, receivable = %v; want no cap and receivable on", has("crm.max_leads"), has("receivable.enabled"))
	}
	step("tenant product, bought later", writer.GrantContract(ctx, org, "ctr-tenant", "T-1", snap("3"), "", false), 10)
	step("zyad ends", writer.RevokeContract(ctx, org, "ctr-zyad", "Z-1", "", true), 3)
	if !has("crm.max_leads") || has("receivable.enabled") {
		t.Fatal("after the Zyad contract ends the workspace must be back on the customer base set")
	}
	step("tenant ends", writer.RevokeContract(ctx, org, "ctr-tenant", "T-1", "", false), 1)

	var free int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM organization_entitlements WHERE organization_id = $1 AND source = 'default'`, org).Scan(&free); err != nil || free != 0 {
		t.Fatalf("free rows=%d err=%v", free, err)
	}
	var contacts, paidOnly int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM organization_entitlements WHERE organization_id = $1 AND source = 'base' AND status = 'active'`, org).Scan(&contacts)
	_ = db.QueryRow(ctx, `SELECT count(*) FROM organization_entitlements WHERE organization_id = $1 AND source <> 'base' AND status = 'active'`, org).Scan(&paidOnly)
	if contacts != len(BaseCustomerFeatures()) || paidOnly != 0 {
		t.Fatalf("base rows=%d other active rows=%d", contacts, paidOnly)
	}
}
