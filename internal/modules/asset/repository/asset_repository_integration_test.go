//go:build integration

package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/asset/domain"
	"zyad.cloud/internal/platform/database/testutil"
)

func TestAssetRepositoryListPageAndUpdateLocation(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	suffix := strings.ReplaceAll(testutil.UniqueCode("ast"), ".", "-")

	var orgID, userID string
	if err := db.QueryRow(ctx, `INSERT INTO organizations (type, slug, name, status, data_placement)
		VALUES ('customer', $1, $1, 'active', 'shared') RETURNING id::text`, "asset-"+suffix).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `INSERT INTO users (name, email, status) VALUES ('Asset Owner', $1, 'active') RETURNING id::text`,
		fmt.Sprintf("ast-%s@x.test", suffix)).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = db.Exec(c, `DELETE FROM asset_objects WHERE organization_id = $1::uuid`, orgID)
		_, _ = db.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, userID)
		_, _ = db.Exec(c, `DELETE FROM organizations WHERE id = $1::uuid`, orgID)
	})

	tc, err := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
		OrganizationID:     orgID,
		OrganizationSlug:   "asset-" + suffix,
		OrganizationType:   coretenant.OrganizationTypeCustomer,
		OrganizationStatus: coretenant.OrganizationStatusActive,
		ResolutionSource:   coretenant.ResolutionSourceInternal,
		DataPlacement:      coretenant.DataPlacementShared,
	})
	if err != nil {
		t.Fatal(err)
	}
	scope, err := coretenant.NewScope(tc)
	if err != nil {
		t.Fatal(err)
	}

	r := NewAssetRepository(db)
	seed := []struct {
		name, mime string
		size       int64
	}{
		{"a_50%.png", "image/png", 300},
		{"b.pdf", "application/pdf", 100},
		{"c.png", "image/png", 200},
	}
	ids := map[string]string{}
	for _, s := range seed {
		a, err := r.Create(ctx, scope, CreateAssetObjectParams{
			StorageKey: "k/" + suffix + "/" + s.name, Filename: s.name, MimeType: s.mime,
			SizeBytes: s.size, Class: domain.ObjectClassPrivate, CreatedBy: userID,
		})
		if err != nil {
			t.Fatal(err)
		}
		ids[s.name] = a.ID
	}

	got, total, err := r.ListPage(ctx, scope, ListFilter{Category: domain.CategoryImage, Sort: "size", Order: "asc", Limit: 1})
	if err != nil || total != 2 || len(got) != 1 || got[0].Filename != "c.png" || got[0].OwnerName != "Asset Owner" {
		t.Fatalf("ListPage image = %+v total=%d err=%v", got, total, err)
	}

	// '%' pada pencarian harus literal, bukan wildcard.
	got, total, err = r.ListPage(ctx, scope, ListFilter{Search: "50%"})
	if err != nil || total != 1 || got[0].Filename != "a_50%.png" {
		t.Fatalf("ListPage search = %+v total=%d err=%v", got, total, err)
	}

	totals, err := r.MimeTotals(ctx, scope)
	if err != nil || len(totals) != 2 {
		t.Fatalf("MimeTotals = %+v err=%v", totals, err)
	}

	before, err := r.Get(ctx, scope, ids["b.pdf"])
	if err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateLocation(ctx, scope, ids["b.pdf"], domain.ObjectClassPublic, "k/new", "k/stale"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("UpdateLocation stale key = %v, want ErrNoRows", err)
	}
	if err := r.UpdateLocation(ctx, scope, ids["b.pdf"], domain.ObjectClassPublic, "k/new", before.StorageKey); err != nil {
		t.Fatal(err)
	}
	moved, err := r.Get(ctx, scope, ids["b.pdf"])
	if err != nil || moved.Class != domain.ObjectClassPublic || moved.StorageKey != "k/new" || moved.OwnerName != "Asset Owner" {
		t.Fatalf("Get after move = %+v err=%v", moved, err)
	}
	var missing string
	if err := db.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&missing); err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateLocation(ctx, scope, missing, domain.ObjectClassPublic, "x", "y"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("UpdateLocation missing = %v, want ErrNoRows", err)
	}

	// Delete harus mengembalikan key yang dimiliki row saat ini (hasil pemindahan di atas).
	deletedKey, err := r.Delete(ctx, scope, ids["b.pdf"])
	if err != nil || deletedKey != "k/new" {
		t.Fatalf("Delete = %q err=%v, want k/new", deletedKey, err)
	}
	if _, err := r.Delete(ctx, scope, ids["b.pdf"]); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("second Delete = %v, want ErrNoRows", err)
	}
	if _, err := r.Get(ctx, scope, ids["b.pdf"]); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("Get after Delete = %v, want ErrNoRows", err)
	}
}
