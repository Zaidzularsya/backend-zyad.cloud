//go:build integration

package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/database/testutil"
)

func TestPageRepositoryLifecycle(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	suffix := strings.ReplaceAll(testutil.UniqueCode("pgr"), ".", "-")
	var orgID, userID string
	if err := db.QueryRow(ctx, `INSERT INTO organizations (type, slug, name, status, data_placement)
		VALUES ('customer', $1, $1, 'active', 'shared') RETURNING id::text`, "page-"+suffix).Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `INSERT INTO users (name, email, status) VALUES ('Page Repo', $1, 'active') RETURNING id::text`,
		fmt.Sprintf("pgr-%s@x.test", suffix)).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = db.Exec(c, `DELETE FROM social_pages WHERE organization_id = $1::uuid`, orgID)
		_, _ = db.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, userID)
		_, _ = db.Exec(c, `DELETE FROM organizations WHERE id = $1::uuid`, orgID)
	})
	r := NewPageRepository(db)
	t0 := time.Now().UTC().Truncate(time.Microsecond)

	if _, err := r.Get(ctx, orgID); !errors.Is(err, domain.ErrPageNotFound) {
		t.Fatalf("Get missing = %v", err)
	}
	if err := r.Deactivate(ctx, orgID, t0); !errors.Is(err, domain.ErrPageNotFound) {
		t.Fatalf("Deactivate missing = %v", err)
	}
	logo := "https://x.test/l.png"
	p, err := r.Upsert(ctx, orgID, userID, domain.PageSnapshot{DisplayName: "BudiNet", LogoURL: &logo, ServiceAreaCodes: []string{"a", "b"}}, t0)
	if err != nil || p.Status != domain.PageActive || len(p.ServiceAreaCodes) != 2 || !p.ActivatedAt.Equal(t0) {
		t.Fatalf("Upsert = %+v, %v", p, err)
	}

	// Refresh while active updates the snapshot but keeps activated_at.
	t1 := t0.Add(time.Hour)
	p, err = r.Upsert(ctx, orgID, userID, domain.PageSnapshot{DisplayName: "BudiNet 2"}, t1)
	if err != nil || p.DisplayName != "BudiNet 2" || p.LogoURL != nil || len(p.ServiceAreaCodes) != 0 || !p.ActivatedAt.Equal(t0) || !p.RefreshedAt.Equal(t1) {
		t.Fatalf("refresh = %+v, %v", p, err)
	}

	if err := r.Deactivate(ctx, orgID, t1); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.Get(ctx, orgID); got.Status != domain.PageInactive {
		t.Fatalf("after Deactivate status = %q", got.Status)
	}
	if err := r.RefreshSnapshot(ctx, orgID, domain.PageSnapshot{DisplayName: "X"}, t1); !errors.Is(err, domain.ErrPageNotActive) {
		t.Fatalf("RefreshSnapshot inactive = %v", err)
	}

	// Reactivation after deactivation resets activated_at.
	t2 := t1.Add(time.Hour)
	p, err = r.Upsert(ctx, orgID, userID, domain.PageSnapshot{DisplayName: "BudiNet 3", ServiceAreaCodes: []string{"c"}}, t2)
	if err != nil || p.Status != domain.PageActive || !p.ActivatedAt.Equal(t2) {
		t.Fatalf("reactivate = %+v, %v", p, err)
	}
	if err := r.RefreshSnapshot(ctx, orgID, domain.PageSnapshot{DisplayName: "BudiNet 4", ServiceAreaCodes: []string{"d", "e"}}, t2); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.Get(ctx, orgID); got.DisplayName != "BudiNet 4" || len(got.ServiceAreaCodes) != 2 {
		t.Fatalf("after RefreshSnapshot = %+v", got)
	}
}
