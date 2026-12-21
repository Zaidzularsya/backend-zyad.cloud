//go:build integration

package app

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/config"
	catalogdomain "zyad.cloud/internal/modules/catalog/domain"
	organizationmodel "zyad.cloud/internal/modules/organization/model"
	organizationrepo "zyad.cloud/internal/modules/organization/repository"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/database/testutil"
)

func baseAccessTestOrg(t *testing.T, db *database.Pool, orgType, metadata string) (id, slug string) {
	t.Helper()
	slug = "ba-" + strings.ToLower(strings.NewReplacer(".", "-", "_", "-").Replace(testutil.UniqueCode("x")))
	if err := db.QueryRow(context.Background(), `INSERT INTO organizations (type, slug, name, status, data_placement, metadata)
		VALUES ($1, $2, 'Base Runner', 'active', 'shared', $3::jsonb) RETURNING id::text`, orgType, slug, metadata).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = db.Exec(ctx, `DELETE FROM organization_entitlements WHERE organization_id = $1`, id)
		_, _ = db.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, id)
	})
	return id, slug
}

func activeRows(t *testing.T, db *database.Pool, org string) map[string]string {
	t.Helper()
	rows, err := db.Query(context.Background(), `SELECT source || '/' || feature_key, version::text || limits::text FROM organization_entitlements
		WHERE organization_id = $1 AND status = 'active'`, org)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		out[k] = v
	}
	return out
}

func TestBaseAccessPlanAndGrant(t *testing.T) {
	db := testutil.OpenTestDatabaseKeepNotificationData(t)
	ctx := context.Background()
	paid, paidSlug := baseAccessTestOrg(t, db, "customer", `{}`)
	customer, _ := baseAccessTestOrg(t, db, "customer", `{"tenant_checkout_organization_id":"t"}`)
	if _, err := organizationrepo.NewEntitlementRepository(db).Upsert(ctx, organizationrepo.UpsertEntitlementParams{
		OrganizationID: paid, FeatureKey: "crm.enabled", Source: organizationmodel.EntitlementSourceContract, SourceReference: "11111111-1111-1111-1111-111111111111",
		Status: organizationmodel.EntitlementStatusActive, Limits: map[string]any{"value": true, "enabled": true}, EffectiveFrom: time.Now().UTC().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	seedAsset := func(size int64) {
		t.Helper()
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SELECT set_config('app.organization_id', $1, true)`, paid); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO asset_objects (organization_id, storage_key, filename, mime_type, size_bytes)
			VALUES ($1, $2, 'a.bin', 'application/octet-stream', $3)`, paid, "k-"+paid, size); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			tx, err := db.Begin(context.Background())
			if err != nil {
				return
			}
			_, _ = tx.Exec(context.Background(), `SELECT set_config('app.organization_id', $1, true)`, paid)
			_, _ = tx.Exec(context.Background(), `DELETE FROM asset_objects WHERE organization_id = $1`, paid)
			_ = tx.Commit(context.Background())
		})
	}
	seedAsset(600 * 1024 * 1024)

	store := dbBaseAccessStore{db: db}
	orgs, err := store.ListWorkspaces(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mine := orgs[:0:0]
	for _, o := range orgs {
		if o.ID == paid || o.ID == customer {
			mine = append(mine, o)
		}
	}
	sets := map[workspaceKind][]catalogdomain.ProductFeature{}
	for _, kind := range []workspaceKind{workspaceTenant, workspaceTenantCustomer} {
		_, features, _ := baseSetFor(kind)
		sets[kind] = features
	}
	plan, err := planBaseAccess(mine, sets)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 2 || len(activeRows(t, db, customer)) != 0 {
		t.Fatalf("plan = %+v; planning must not write", plan)
	}
	byID := map[string]workspaceBasePlan{}
	for _, p := range plan {
		byID[p.Workspace.ID] = p
	}
	got := byID[paid]
	if strings.Contains(strings.Join(got.Gains, ","), "crm.enabled") || !strings.Contains(strings.Join(got.Gains, ","), "users.max_users") {
		t.Fatalf("gains = %v", got.Gains)
	}
	if strings.Join(got.NewLimits, ",") != "storage.max_bytes" || !got.OverStorage {
		t.Fatalf("new limits = %v over storage = %v", got.NewLimits, got.OverStorage)
	}
	if lim := strings.Join(byID[customer].NewLimits, ","); !strings.Contains(lim, "crm.max_leads") || byID[customer].OverStorage {
		t.Fatalf("customer = %+v", byID[customer])
	}
	var out bytes.Buffer
	writeBaseAccessReport(&out, baseAccessPlan{Workspaces: plan}, false)
	if s := out.String(); !strings.Contains(s, "DRY-RUN") || !strings.Contains(s, paidSlug) || !strings.Contains(s, "600 MB") {
		t.Fatalf("report:\n%s", s)
	}
}

// Menjalankan seluruh perintah: dry-run tidak menulis, apply kedua tidak mengubah apa pun.
func TestRunBaseAccessIsIdempotent(t *testing.T) {
	db := testutil.OpenTestDatabaseKeepNotificationData(t)
	ctx := context.Background()
	var platforms int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM organizations WHERE type = 'platform' AND deleted_at IS NULL`).Scan(&platforms); err != nil {
		t.Fatal(err)
	}
	if platforms == 0 {
		t.Skip("test database has no platform organization")
	}
	customer, _ := baseAccessTestOrg(t, db, "customer", `{"tenant_checkout_organization_id":"t"}`)
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `UPDATE product_features SET is_active = true WHERE feature_key = ANY($1)`, unusedFeatureKeys)
	})
	cfg := config.Load()
	cfg.SelfServe.BotEmail = testutil.UniqueCode("bot") + "@example.test"
	var bot string
	if err := db.QueryRow(ctx, `INSERT INTO users (name, email, password_hash) VALUES ('Bot', $1, 'x') RETURNING id::text`, cfg.SelfServe.BotEmail).Scan(&bot); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := RunBaseAccess(ctx, cfg, db, false, &out); err != nil {
		t.Fatal(err)
	}
	if rows := activeRows(t, db, customer); len(rows) != 0 {
		t.Fatalf("dry-run wrote %v", rows)
	}
	if err := RunBaseAccess(ctx, cfg, db, true, &out); err != nil {
		t.Fatalf("apply: %v\n%s", err, out.String())
	}
	first := activeRows(t, db, customer)
	if len(first) != len(BaseCustomerFeatures()) {
		t.Fatalf("rows = %v", first)
	}
	if err := RunBaseAccess(ctx, cfg, db, true, &out); err != nil {
		t.Fatal(err)
	}
	second := activeRows(t, db, customer)
	for k, v := range first {
		if second[k] != v {
			t.Fatalf("%s changed on second apply: %s -> %s", k, v, second[k])
		}
	}

	// Mengubah isi set dasar lalu menyinkronkan hanya menyentuh jenis workspace itu.
	tenant, _ := baseAccessTestOrg(t, db, "customer", `{}`)
	synced, err := baseAccessSyncer{store: dbBaseAccessStore{db: db}, provisioner: workerDefaultAccess(cfg, db)}.SyncBaseAccess(ctx, BaseCustomerSKU)
	if err != nil || synced < 1 {
		t.Fatalf("synced = %d, err = %v", synced, err)
	}
	if rows := activeRows(t, db, tenant); len(rows) != 0 {
		t.Fatalf("customer sync touched a tenant: %v", rows)
	}
}
