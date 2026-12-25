package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/landing/domain"
	"zyad.cloud/internal/modules/landing/repository"
	organizationmodel "zyad.cloud/internal/modules/organization/model"
)

type stubProThemeFeatureGate struct {
	err       error
	calledKey string
	calledOrg string
	callCount int
}

func (g *stubProThemeFeatureGate) RequireFeature(_ context.Context, orgID, featureKey string) (organizationmodel.Entitlement, error) {
	g.callCount++
	g.calledOrg = orgID
	g.calledKey = featureKey
	if g.err != nil {
		return organizationmodel.Entitlement{}, g.err
	}
	return organizationmodel.Entitlement{FeatureKey: featureKey}, nil
}

func TestPageServiceCreate_ProThemeEnforcesFeatureGate(t *testing.T) {
	blockedErr := errors.New("feature disabled")
	gate := &stubProThemeFeatureGate{err: blockedErr}
	pageRepo := &pageServicePageRepoStub{}
	sectionRepo := &pageServiceSectionRepoStub{}

	svc := NewPageService(pageRepo, sectionRepo, WithLandingPageFeatureGate(gate))

	scope := mustLandingScope(t)
	_, err := svc.Create(context.Background(), scope, repository.CreatePageParams{
		Name:    "Web ISP Pro",
		Title:   "Web ISP Pro",
		Slug:    "web-isp-pro",
		Type:    domain.PageTypeHomepage,
		Builder: domain.PageBuilderProTheme,
	})
	if !errors.Is(err, blockedErr) {
		t.Fatalf("expected blockedErr, got %v", err)
	}
	if gate.calledKey != domain.FeatureLandingProThemes {
		t.Fatalf("expected feature key %q, got %q", domain.FeatureLandingProThemes, gate.calledKey)
	}
	if gate.calledOrg != scope.OrganizationID() {
		t.Fatalf("expected %q, got %q", scope.OrganizationID(), gate.calledOrg)
	}
}

func TestPageServiceCreate_ProThemeSucceedsWhenEntitled(t *testing.T) {
	gate := &stubProThemeFeatureGate{}
	pageRepo := &pageServicePageRepoStub{}
	sectionRepo := &pageServiceSectionRepoStub{}

	svc := NewPageService(pageRepo, sectionRepo, WithLandingPageFeatureGate(gate))

	_, err := svc.Create(context.Background(), mustLandingScope(t), repository.CreatePageParams{
		Name:    "ISP Pro",
		Title:   "ISP Pro",
		Slug:    "isp-pro",
		Type:    domain.PageTypeHomepage,
		Builder: domain.PageBuilderProTheme,
	})
	if err != nil {
		t.Fatalf("expected create to succeed, got %v", err)
	}
	if gate.callCount != 1 {
		t.Fatalf("expected feature gate to be checked once, got %d", gate.callCount)
	}
	if !pageRepo.createCalled {
		t.Fatalf("expected pageRepo.Create to be called")
	}
}

func TestProThemeSnapshotRoundTrip(t *testing.T) {
	page := domain.LandingPage{
		ID:      "p-pro-1",
		Title:   "NusaNet Fiber",
		Slug:    "nusanet",
		Builder: domain.PageBuilderProTheme,
	}
	doc := domain.LandingPageDocument{
		LandingPageID: page.ID,
		Project: map[string]any{
			"theme_key":     "isp-pro-sky",
			"hero_headline": "Internet Fiber Rumahan Stabil",
		},
	}

	snap := buildProThemeSnapshot(page, doc, time.Unix(1700000000, 0).UTC())
	if snap["builder"] != string(domain.PageBuilderProTheme) {
		t.Fatalf("snapshot builder = %v, want pro_theme", snap["builder"])
	}
	got := proThemeSnapshotProject(snap)
	if got["theme_key"] != "isp-pro-sky" || got["hero_headline"] != "Internet Fiber Rumahan Stabil" {
		t.Fatalf("unexpected project roundtrip: %+v", got)
	}
	if empty := proThemeSnapshotProject(nil); len(empty) != 0 {
		t.Fatalf("expected empty map for nil snapshot, got %+v", empty)
	}
}
