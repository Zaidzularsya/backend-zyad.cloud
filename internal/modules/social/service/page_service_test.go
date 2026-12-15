package service

import (
	"context"
	"errors"
	"testing"
	"time"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/social/domain"
)

type fakePageSource struct {
	allowed bool
	reason  string
	snap    domain.PageSnapshot
}

func (f fakePageSource) Eligibility(context.Context, coretenant.Context) (bool, string, error) {
	return f.allowed, f.reason, nil
}
func (f fakePageSource) Snapshot(context.Context, coretenant.Context) (domain.PageSnapshot, error) {
	return f.snap, nil
}

type fakePageStore struct {
	page    *domain.Page
	upserts int
	deact   int
}

func (f *fakePageStore) Upsert(_ context.Context, org, _ string, snap domain.PageSnapshot, now time.Time) (domain.Page, error) {
	f.upserts++
	p := domain.Page{OrganizationID: org, Status: domain.PageActive, DisplayName: snap.DisplayName, LogoURL: snap.LogoURL, ServiceAreaCodes: snap.ServiceAreaCodes, RefreshedAt: now}
	f.page = &p
	return p, nil
}
func (f *fakePageStore) Deactivate(context.Context, string, time.Time) error {
	if f.page == nil {
		return domain.ErrPageNotFound
	}
	f.deact++
	f.page.Status = domain.PageInactive
	return nil
}
func (f *fakePageStore) Get(context.Context, string) (domain.Page, error) {
	if f.page == nil {
		return domain.Page{}, domain.ErrPageNotFound
	}
	return *f.page, nil
}

func pageScope(t *testing.T) coretenant.Context {
	t.Helper()
	tc, err := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
		OrganizationID: "org-1", OrganizationSlug: "budinet", OrganizationType: coretenant.OrganizationTypeCustomer,
		OrganizationStatus: coretenant.OrganizationStatusActive, ResolutionSource: coretenant.ResolutionSourceInternal,
		DataPlacement: coretenant.DataPlacementShared,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tc
}

func TestPageActivateDeniedWritesNothing(t *testing.T) {
	store := &fakePageStore{}
	svc := NewPageService(fakePageSource{reason: "checkout_workspace"}, store, time.Now)
	if _, err := svc.Activate(context.Background(), pageScope(t), "u1"); !errors.Is(err, domain.ErrPageNotAllowed) {
		t.Fatalf("Activate = %v, want ErrPageNotAllowed", err)
	}
	if store.upserts != 0 {
		t.Fatal("denied activation must not write")
	}
	st, err := svc.Status(context.Background(), pageScope(t))
	if err != nil || st.Status != "none" || st.CanActivate || st.Reason == nil || *st.Reason != "checkout_workspace" || st.Page != nil {
		t.Fatalf("Status = %+v, %v", st, err)
	}
}

func TestPageActivateRefreshDeactivate(t *testing.T) {
	store := &fakePageStore{}
	src := fakePageSource{allowed: true, snap: domain.PageSnapshot{DisplayName: "BudiNet", ServiceAreaCodes: []string{"a", "b"}}}
	svc := NewPageService(src, store, time.Now)
	ctx := context.Background()
	if p, err := svc.Activate(ctx, pageScope(t), "u1"); err != nil || len(p.ServiceAreaCodes) != 2 {
		t.Fatalf("Activate = %+v, %v", p, err)
	}
	src.snap.DisplayName = "BudiNet 2"
	svc = NewPageService(src, store, time.Now)
	if p, err := svc.Activate(ctx, pageScope(t), "u1"); err != nil || p.DisplayName != "BudiNet 2" {
		t.Fatalf("re-activate must refresh snapshot: %+v, %v", p, err)
	}
	if err := svc.Deactivate(ctx, pageScope(t)); err != nil {
		t.Fatal(err)
	}
	st, err := svc.Status(ctx, pageScope(t))
	if err != nil || st.Status != domain.PageInactive || !st.CanActivate || st.Reason != nil || st.Page == nil {
		t.Fatalf("Status = %+v, %v", st, err)
	}
}

func TestPageDeactivateWithoutPage(t *testing.T) {
	svc := NewPageService(fakePageSource{allowed: true}, &fakePageStore{}, time.Now)
	if err := svc.Deactivate(context.Background(), pageScope(t)); !errors.Is(err, domain.ErrPageNotFound) {
		t.Fatalf("Deactivate = %v", err)
	}
}
