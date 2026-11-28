//go:build integration

package repository

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/region/domain"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/database/testutil"
)

func serviceAreaTenant(t *testing.T, ctx context.Context, db *database.Pool, slug string) coretenant.Context {
	t.Helper()
	var orgID string
	if err := db.QueryRow(ctx, `
		INSERT INTO organizations (type, slug, name, status, data_placement)
		VALUES ('customer', $1, $1, 'active', 'shared') RETURNING id::text`, slug).Scan(&orgID); err != nil {
		t.Fatalf("insert organization: %v", err)
	}
	tc, err := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
		OrganizationID: orgID, OrganizationSlug: slug,
		OrganizationType: coretenant.OrganizationTypeCustomer, OrganizationStatus: coretenant.OrganizationStatusActive,
		ResolutionSource: coretenant.ResolutionSourceInternal, DataPlacement: coretenant.DataPlacementShared,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tc
}

func listCodes(t *testing.T, ctx context.Context, repo *ServiceAreaRepository, tc coretenant.Context) []string {
	t.Helper()
	items, err := repo.List(ctx, tc)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Code)
	}
	return out
}

func TestServiceAreaRepositoryTenantIsolated(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	repo := NewServiceAreaRepository(database.NewSharedTenantTransactor(db))
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	orgA := serviceAreaTenant(t, ctx, db, "sa-a-"+suffix)
	orgB := serviceAreaTenant(t, ctx, db, "sa-b-"+suffix)

	allowAll := func(context.Context, []string) error { return nil }
	if err := repo.Replace(ctx, orgA, domain.ServiceAreaReplace{Codes: []string{"32.16.09", "32.16.04"}, Allow: allowAll}); err != nil {
		t.Fatalf("replace A: %v", err)
	}
	if err := repo.Replace(ctx, orgB, domain.ServiceAreaReplace{Codes: []string{"32.15.25"}, Allow: allowAll}); err != nil {
		t.Fatalf("replace B: %v", err)
	}

	items, err := repo.List(ctx, orgA)
	if err != nil || len(items) != 2 {
		t.Fatalf("list A = %+v, %v", items, err)
	}
	for _, it := range items {
		if it.Level != domain.LevelDistrict || it.RegencyName != "Kabupaten Bekasi" || it.ProvinceName != "Jawa Barat" {
			t.Fatalf("item without ancestors: %+v", it)
		}
	}
	if got := listCodes(t, ctx, repo, orgB); !slices.Equal(got, []string{"32.15.25"}) {
		t.Fatalf("list B = %v", got)
	}

	// RLS: inside B's tenant transaction, A's rows are invisible even when filtered by A's id.
	tx, err := database.NewSharedTenantTransactor(db).BeginForTenant(ctx, orgB)
	if err != nil {
		t.Fatal(err)
	}
	var leaked int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM organization_service_areas WHERE organization_id = $1::uuid`, orgA.OrganizationID()).Scan(&leaked); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback(ctx)
	if leaked != 0 {
		t.Fatalf("org B saw %d rows of org A", leaked)
	}
	// Without a tenant context nothing is visible.
	var bare int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM organization_service_areas WHERE organization_id = $1::uuid`, orgA.OrganizationID()).Scan(&bare); err != nil {
		t.Fatal(err)
	}
	if bare != 0 {
		t.Fatalf("bare query saw %d rows (RLS not enforced: is the test role a superuser?)", bare)
	}

	// Replace sees the current codes, aborts on Allow error, and audits before/after.
	var seen []string
	stop := errors.New("stop")
	err = repo.Replace(ctx, orgA, domain.ServiceAreaReplace{Codes: []string{"32.16.09"}, Allow: func(_ context.Context, current []string) error {
		seen = current
		return stop
	}})
	if !errors.Is(err, stop) || !slices.Equal(seen, []string{"32.16.04", "32.16.09"}) {
		t.Fatalf("aborted replace: err=%v seen=%v", err, seen)
	}
	if got := listCodes(t, ctx, repo, orgA); len(got) != 2 {
		t.Fatalf("aborted replace changed data: %v", got)
	}
	if err := repo.Replace(ctx, orgA, domain.ServiceAreaReplace{Codes: []string{"32.16.09"}, Allow: allowAll}); err != nil {
		t.Fatalf("shrink A: %v", err)
	}
	if got := listCodes(t, ctx, repo, orgA); !slices.Equal(got, []string{"32.16.09"}) {
		t.Fatalf("after shrink = %v", got)
	}

	var raw []byte
	if err := db.QueryRow(ctx, `
		SELECT metadata FROM audit_logs
		WHERE module = 'region' AND event = 'service_areas_replaced' AND organization_id = $1::uuid
		ORDER BY created_at DESC, id DESC LIMIT 1`, orgA.OrganizationID()).Scan(&raw); err != nil {
		t.Fatalf("audit row: %v", err)
	}
	var meta struct{ Before, After []string }
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(meta.Before, []string{"32.16.04", "32.16.09"}) || !slices.Equal(meta.After, []string{"32.16.09"}) {
		t.Fatalf("audit metadata = %s", raw)
	}

	// The FK rejects unknown codes; the district/active rule is the service's job.
	if err := repo.Replace(ctx, orgA, domain.ServiceAreaReplace{Codes: []string{"00.00.00"}, Allow: allowAll}); err == nil {
		t.Fatal("unknown region code accepted by the database")
	}
}
