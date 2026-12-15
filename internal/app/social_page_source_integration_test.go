//go:build integration

package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	coretenant "zyad.cloud/internal/core/tenant"
	landingdomain "zyad.cloud/internal/modules/landing/domain"
	regiondomain "zyad.cloud/internal/modules/region/domain"
	regionservice "zyad.cloud/internal/modules/region/service"
	socialdomain "zyad.cloud/internal/modules/social/domain"
	socialrepo "zyad.cloud/internal/modules/social/repository"
	socialservice "zyad.cloud/internal/modules/social/service"
	"zyad.cloud/internal/platform/database/testutil"
)

type fakePageBranding struct {
	logo string
	err  error
}

func (f fakePageBranding) GetDefault(context.Context, coretenant.Scope) (landingdomain.LandingBranding, error) {
	return landingdomain.LandingBranding{LogoLightURL: f.logo}, f.err
}

type fakePageAreas struct{ codes []string }

func (f fakePageAreas) List(context.Context, coretenant.Context) (regionservice.ServiceAreaView, error) {
	v := regionservice.ServiceAreaView{}
	for _, c := range f.codes {
		v.Items = append(v.Items, regionservice.RegionWithAncestors{Region: regiondomain.Region{Code: c}})
	}
	return v, nil
}

func pageOrg(t *testing.T, ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, typ, status, metadata string) (coretenant.Context, bool) {
	t.Helper()
	var id string
	if typ == "platform" { // at most one platform organization may exist: reuse it, never delete it
		var slug string
		if err := db.QueryRow(ctx, `SELECT id::text, slug FROM organizations WHERE type = 'platform' LIMIT 1`).Scan(&id, &slug); err == nil {
			tc, cerr := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
				OrganizationID: id, OrganizationSlug: slug, OrganizationType: coretenant.OrganizationTypePlatform,
				OrganizationStatus: coretenant.OrganizationStatusActive, ResolutionSource: coretenant.ResolutionSourceInternal,
				DataPlacement: coretenant.DataPlacementShared,
			})
			if cerr != nil {
				t.Fatal(cerr)
			}
			return tc, false
		}
	}
	slug := "pg-" + strings.ReplaceAll(testutil.UniqueCode("src"), ".", "-")
	if err := db.QueryRow(ctx, `
		INSERT INTO organizations (type, slug, name, status, data_placement, metadata)
		VALUES ($1, $2, 'BudiNet', $3, 'shared', $4::jsonb) RETURNING id::text`, typ, slug, status, metadata).Scan(&id); err != nil {
		t.Fatalf("insert organization: %v", err)
	}
	tc, err := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
		OrganizationID: id, OrganizationSlug: slug, OrganizationType: coretenant.OrganizationType(typ),
		OrganizationStatus: coretenant.OrganizationStatus(status), ResolutionSource: coretenant.ResolutionSourceInternal,
		DataPlacement: coretenant.DataPlacementShared,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tc, true
}

func TestActivationEligibility(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	src := socialPageSource{db: db, branding: fakePageBranding{logo: "https://cdn.example.test/logo.png"}, areas: fakePageAreas{codes: []string{"3201010", "3201020"}}, frontendURL: "https://app.example.test"}
	var actor string
	if err := db.QueryRow(ctx, `INSERT INTO users (name, email, status) VALUES ('Elig', $1, 'active') RETURNING id::text`,
		"elig-"+strings.ReplaceAll(testutil.UniqueCode("el"), ".", "-")+"@x.test").Scan(&actor); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec(context.Background(), `DELETE FROM users WHERE id = $1::uuid`, actor) })
	cases := []struct {
		name, typ, status, meta string
		allowed                 bool
		reason                  string
	}{
		{"customer active", "customer", "active", `{}`, true, ""},
		{"checkout workspace", "customer", "active", `{"tenant_checkout_organization_id":"x"}`, false, "checkout_workspace"},
		{"platform", "platform", "active", `{}`, false, "not_customer"},
		{"suspended", "customer", "suspended", `{}`, false, "inactive"},
	}
	for _, c := range cases {
		tc, created := pageOrg(t, ctx, db, c.typ, c.status, c.meta)
		if created {
			t.Cleanup(func() {
				_, _ = db.Exec(context.Background(), `DELETE FROM social_pages WHERE organization_id = $1::uuid`, tc.OrganizationID())
				_, _ = db.Exec(context.Background(), `DELETE FROM organizations WHERE id = $1::uuid`, tc.OrganizationID())
			})
		}
		ok, reason, err := src.Eligibility(ctx, tc)
		if err != nil || ok != c.allowed || reason != c.reason {
			t.Fatalf("%s: got (%v, %q, %v), want (%v, %q)", c.name, ok, reason, err, c.allowed, c.reason)
		}
		// End to end through the real service and repository.
		svc := socialservice.NewPageService(src, socialrepo.NewPageRepository(db), time.Now)
		page, aerr := svc.Activate(ctx, tc, actor)
		var rows int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM social_pages WHERE organization_id = $1::uuid`, tc.OrganizationID()).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if c.allowed {
			if aerr == nil && (page.LogoURL == nil || *page.LogoURL != "https://cdn.example.test/logo.png" ||
				len(page.ServiceAreaCodes) != 2 || page.ServiceAreaCodes[0] != "3201010" || page.ServiceAreaCodes[1] != "3201020") {
				t.Fatalf("%s: snapshot logo/areas = %v / %v", c.name, page.LogoURL, page.ServiceAreaCodes)
			}
			if aerr != nil || page.Status != "active" || page.DisplayName != "BudiNet" || rows != 1 {
				t.Fatalf("%s: Activate = %+v, %v, rows=%d", c.name, page, aerr, rows)
			}
		} else if !errors.Is(aerr, socialdomain.ErrPageNotAllowed) || rows != 0 {
			t.Fatalf("%s: Activate err=%v rows=%d, want ErrPageNotAllowed and no row", c.name, aerr, rows)
		}
	}
}

func TestPageSnapshotLogo(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tc, _ := pageOrg(t, ctx, db, "customer", "active", `{}`)
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `DELETE FROM organizations WHERE id = $1::uuid`, tc.OrganizationID())
	})

	mk := func(b socialPageBranding, codes ...string) socialPageSource {
		return socialPageSource{db: db, branding: b, areas: fakePageAreas{codes: codes}, frontendURL: "https://app.example.test"}
	}
	snap, err := mk(fakePageBranding{logo: "/assets/x.png"}, "3201010", "3201020").Snapshot(ctx, tc)
	if err != nil || snap.DisplayName != "BudiNet" || snap.LogoURL == nil || *snap.LogoURL != "https://app.example.test/assets/x.png" || len(snap.ServiceAreaCodes) != 2 {
		t.Fatalf("snapshot = %+v, %v", snap, err)
	}
	snap, err = mk(fakePageBranding{err: pgx.ErrNoRows}).Snapshot(ctx, tc)
	if err != nil || snap.LogoURL != nil || snap.ServiceAreaCodes == nil || len(snap.ServiceAreaCodes) != 0 {
		t.Fatalf("no branding snapshot = %+v, %v", snap, err)
	}
	if _, err := mk(fakePageBranding{err: errors.New("boom")}).Snapshot(ctx, tc); err == nil {
		t.Fatal("branding read error must propagate")
	}
}
