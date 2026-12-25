//go:build integration

package repository

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/organization/model"
	"zyad.cloud/internal/platform/database/testutil"
)

// Rilis lama tidak mengenal source base/tenant_contract: down-migration harus membersihkannya supaya
// angka dasar tidak pernah mengalahkan paket. Dijalankan dalam transaksi yang di-rollback.
func TestBaseAccessDownMigrationRemovesNewSources(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx := context.Background()
	suffix := strings.ReplaceAll(testutil.UniqueCode("basedown"), ".", "-")
	org, err := NewOrganizationRepository(db).Create(ctx, CreateOrganizationParams{
		Type: coretenant.OrganizationTypeCustomer, Slug: "basedown-" + suffix, Name: "Base Down Test",
		Status: coretenant.OrganizationStatusActive, DataPlacement: coretenant.DataPlacementShared,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `DELETE FROM organization_entitlements WHERE organization_id = $1`, org.ID)
		_, _ = db.Exec(context.Background(), `DELETE FROM organizations WHERE id = $1`, org.ID)
	})
	repo := NewEntitlementRepository(db)
	from := time.Now().UTC().Add(-time.Hour)
	for _, row := range []struct {
		source model.EntitlementSource
		ref    string
		status model.EntitlementStatus
	}{
		{model.EntitlementSourceBase, "", model.EntitlementStatusActive},
		{model.EntitlementSourceContract, "ctr-t", model.EntitlementStatusExpired},
		{model.EntitlementSourceTenantContract, "ctr-t", model.EntitlementStatusActive},
		{model.EntitlementSourceContract, "ctr-p", model.EntitlementStatusActive},
	} {
		if _, err := repo.Upsert(ctx, UpsertEntitlementParams{
			OrganizationID: org.ID, FeatureKey: "users.max_users", Source: row.source, SourceReference: row.ref,
			Status: row.status, Limits: map[string]any{"value": 2, "limit": 2}, EffectiveFrom: from,
		}); err != nil {
			t.Fatalf("%s: %v", row.source, err)
		}
	}
	down, err := os.ReadFile("../../../../migrations/000207_base_access.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("../../../../migrations/000207_base_access.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down: %v", err)
	}
	rows, err := tx.Query(ctx, `SELECT source || ':' || source_reference || ':' || status FROM organization_entitlements
		WHERE organization_id = $1 ORDER BY 1`, org.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	rows.Close()
	if want := "contract:ctr-p:active,contract:ctr-t:active"; strings.Join(got, ",") != want {
		t.Fatalf("after down = %v, want %s", got, want)
	}
	if _, err := tx.Exec(ctx, string(up)); err != nil {
		t.Fatalf("up again: %v", err)
	}
}
