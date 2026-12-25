package app

import (
	"context"
	"errors"
	"fmt"

	coreerrors "zyad.cloud/internal/core/errors"
	coretenant "zyad.cloud/internal/core/tenant"
	catalogdomain "zyad.cloud/internal/modules/catalog/domain"
	organizationservice "zyad.cloud/internal/modules/organization/service"
)

// ErrDefaultProductNotFound: produk paket gratis (SELF_SERVE_FREE_PRODUCT_SKU) belum ada atau nonaktif.
var ErrDefaultProductNotFound = errors.New("DEFAULT_PRODUCT_NOT_FOUND")

type defaultAccessScopes interface {
	PlatformScope(ctx context.Context) (coretenant.Scope, error)
}

type defaultAccessProducts interface {
	FindBySKU(ctx context.Context, scope coretenant.Scope, sku string) (catalogdomain.Product, error)
}

type defaultAccessFeatures interface {
	FindByKeys(ctx context.Context, keys []string) (map[string]catalogdomain.FeatureDef, error)
}

type defaultAccessWriter interface {
	GrantBase(ctx context.Context, organizationID string, grants []organizationservice.FeatureGrant, actorUserID string) error
	GrantDefault(ctx context.Context, organizationID string, grants []organizationservice.FeatureGrant, actorUserID string) error
}

// defaultAccessProvisioner memberi workspace akses dasarnya, lalu paket gratis dari produk katalog
// platform ber-SKU SELF_SERVE_FREE_PRODUCT_SKU (default "FREE"). Pelanggan produk tenant hanya menerima
// akses dasar; organisasi platform tidak menerima apa pun karena tidak dibatasi entitlement. Aman
// dipanggil ulang: produk yang baru dibuat memperbaiki workspace yang onboarding-nya terlanjur gagal.
type defaultAccessProvisioner struct {
	scopes   defaultAccessScopes
	products defaultAccessProducts
	features defaultAccessFeatures
	writer   defaultAccessWriter
	kinds    workspaceKinds
	sku      string
}

func (p defaultAccessProvisioner) ProvisionDefaultAccess(ctx context.Context, organizationID string) error {
	kind, err := p.kinds.WorkspaceKind(ctx, organizationID)
	if err != nil {
		return fmt.Errorf("read workspace kind: %w", err)
	}
	// Dasar ditulis dulu: workspace tetap bisa dipakai walau paket Free gagal diberikan.
	if err := p.provisionBase(ctx, organizationID, kind); err != nil {
		return err
	}
	if kind != workspaceTenant {
		return nil
	}
	scope, err := p.scopes.PlatformScope(ctx)
	if err != nil {
		return fmt.Errorf("resolve platform scope: %w", err)
	}
	product, err := p.products.FindBySKU(ctx, scope, p.sku)
	if err != nil {
		if isProductNotFound(err) {
			return fmt.Errorf("%w: sku %q", ErrDefaultProductNotFound, p.sku)
		}
		return fmt.Errorf("find default product %q: %w", p.sku, err)
	}
	grants, err := p.grants(ctx, product.Features)
	if err != nil {
		return err
	}
	return p.writer.GrantDefault(ctx, organizationID, grants, "")
}

// provisionBase menyamakan akses dasar satu workspace dengan set untuk jenisnya. Idempoten.
func (p defaultAccessProvisioner) provisionBase(ctx context.Context, organizationID string, kind workspaceKind) error {
	sku, fallback, ok := baseSetFor(kind)
	if !ok {
		return nil
	}
	scope, err := p.scopes.PlatformScope(ctx)
	if err != nil {
		return fmt.Errorf("resolve platform scope: %w", err)
	}
	features, err := baseSetFeatures(ctx, p.products, scope, sku, fallback)
	if err != nil {
		return fmt.Errorf("read base access %q: %w", sku, err)
	}
	grants, err := p.grants(ctx, features)
	if err != nil {
		return err
	}
	if err := p.writer.GrantBase(ctx, organizationID, grants, ""); err != nil {
		return fmt.Errorf("grant base access: %w", err)
	}
	return nil
}

func isProductNotFound(err error) bool {
	var appErr *coreerrors.AppError
	return errors.As(err, &appErr) && appErr.Code == "PRODUCT_NOT_FOUND"
}

// grants melewati fitur yang tidak ada di registry.
func (p defaultAccessProvisioner) grants(ctx context.Context, features []catalogdomain.ProductFeature) ([]organizationservice.FeatureGrant, error) {
	keys := make([]string, len(features))
	for i, f := range features {
		keys[i] = f.FeatureKey
	}
	defs, err := p.features.FindByKeys(ctx, keys)
	if err != nil {
		return nil, fmt.Errorf("read feature registry: %w", err)
	}
	grants := make([]organizationservice.FeatureGrant, 0, len(features))
	for _, f := range features {
		if def, ok := defs[f.FeatureKey]; ok {
			grants = append(grants, organizationservice.FeatureGrant{Key: f.FeatureKey, ValueType: def.ValueType, Value: f.Value})
		}
	}
	return grants, nil
}
