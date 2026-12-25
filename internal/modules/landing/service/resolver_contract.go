package service

import (
	"context"

	"zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/landing/domain"
)

type ResolvedPage struct {
	Page         domain.LandingPage
	Branding     domain.LandingBranding
	Sections     []domain.LandingSection
	Forms        []domain.LandingForm
	Menus        []ResolvedMenu
	CTAs         []ResolvedCTA
	PricingPlans []ResolvedPricingPlan
	Snapshot     map[string]any
	IsDraft      bool

	// OrganizationType is "platform" or "customer", filled by the public
	// handler from the verified tenant context (not by the resolver) so the
	// renderer can gate platform-only slots such as catalog-pricing.
	OrganizationType string

	// Set for GrapesJS ("grapesjs") and Pro Theme ("pro_theme") pages.
	// GrapesJS uses HTML+CSS; Pro Theme uses the typed Project config map.
	Builder string
	HTML    string
	CSS     string
	Project map[string]any `json:"project,omitempty"`
}

// ResolvedCTA is the public-safe projection of domain.LandingCTA. The footer
// secondary CTA now reads PageSettings.SecondaryCTALabel/SecondaryCTAURL
// directly instead of looking one of these up by tracking key — this type
// stays for other reusable-CTA consumers of the admin CTA API
// (/admin/landing/ctas), not the footer secondary CTA anymore.
type ResolvedCTA struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Target      string `json:"target"`
	Destination string `json:"destination"`
	TrackingKey string `json:"tracking_key"`
}

// ResolvedPricingPlan is the public-safe projection of a tenant's own
// domain.LandingPricingPlan, used to fill the `zyad-pricing-plans` block
// (data-zyad-slot="pricing-plans") client-side.
type ResolvedPricingPlan struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	PriceLabel    string   `json:"price_label"`
	IntervalLabel string   `json:"interval_label,omitempty"`
	Description   string   `json:"description,omitempty"`
	Features      []string `json:"features"`
	CTALabel      string   `json:"cta_label"`
	CTAURL        string   `json:"cta_url,omitempty"`
	IsFeatured    bool     `json:"is_featured"`
}

type ResolvedMenu struct {
	ID       string             `json:"id"`
	Name     string             `json:"name"`
	Location string             `json:"location"`
	IsActive bool               `json:"is_active"`
	Items    []ResolvedMenuItem `json:"items"`
}

type ResolvedMenuItem struct {
	ID          string             `json:"id"`
	ParentID    *string            `json:"parent_id,omitempty"`
	Label       string             `json:"label"`
	LinkType    string             `json:"link_type"`
	Destination string             `json:"destination"`
	Target      string             `json:"target"`
	SortOrder   int                `json:"sort_order"`
	IsEnabled   bool               `json:"is_enabled"`
	Children    []ResolvedMenuItem `json:"children,omitempty"`
}

type ResolverService interface {
	// ResolveBySlug finds a published page (or draft if preview token valid) by its slug
	ResolveBySlug(ctx context.Context, scope tenant.Scope, slug string, previewToken string) (ResolvedPage, error)

	// ResolveHomepage serves the organization's published is_homepage page, or
	// the "public-marketing" page when there is none (or it is not published).
	// Never serves drafts: no preview token is accepted.
	ResolveHomepage(ctx context.Context, scope tenant.Scope) (ResolvedPage, error)

	// ResolveActivationPreview serves the one page an activation preview token
	// belongs to while the activation is open and its invoice not yet due.
	// ErrActivationTokenNotFound when the host organization has no such token;
	// ErrPageNotFound when the activation is due, paid or void.
	ResolveActivationPreview(ctx context.Context, scope tenant.Scope, token string) (ResolvedPage, error)

	// ResolveByDomain finds a published page by a custom domain
	ResolveByDomain(ctx context.Context, scope tenant.Scope, customDomain string, previewToken string) (ResolvedPage, error)
}
