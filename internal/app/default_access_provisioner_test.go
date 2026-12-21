package app

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	coreerrors "zyad.cloud/internal/core/errors"
	coretenant "zyad.cloud/internal/core/tenant"
	catalogdomain "zyad.cloud/internal/modules/catalog/domain"
	organizationservice "zyad.cloud/internal/modules/organization/service"
)

type daScopes struct{}

func (daScopes) PlatformScope(context.Context) (coretenant.Scope, error) {
	return coretenant.Scope{}, nil
}

type daProducts struct {
	product *catalogdomain.Product // produk FREE
	base    *catalogdomain.Product // produk set dasar (SKU apa pun selain FREE)
	asked   string
	askedBy []string
}

func (p *daProducts) FindBySKU(_ context.Context, _ coretenant.Scope, sku string) (catalogdomain.Product, error) {
	p.askedBy = append(p.askedBy, sku)
	if sku != "FREE" {
		if p.base == nil {
			return catalogdomain.Product{}, coreerrors.New("PRODUCT_NOT_FOUND", "product not found", 404)
		}
		return *p.base, nil
	}
	p.asked = sku
	if p.product == nil {
		return catalogdomain.Product{}, coreerrors.New("PRODUCT_NOT_FOUND", "product not found", 404)
	}
	return *p.product, nil
}

type daFeatures struct{}

func (daFeatures) FindByKeys(context.Context, []string) (map[string]catalogdomain.FeatureDef, error) {
	return map[string]catalogdomain.FeatureDef{
		"user.max":    {Key: "user.max", ValueType: "integer"},
		"crm.enabled": {Key: "crm.enabled", ValueType: "boolean"},
	}, nil
}

type daWriter struct {
	org     string
	grants  []organizationservice.FeatureGrant
	baseOrg string
	base    []organizationservice.FeatureGrant
}

func (w *daWriter) GrantBase(_ context.Context, org string, grants []organizationservice.FeatureGrant, _ string) error {
	w.baseOrg, w.base = org, grants
	return nil
}

type daKinds workspaceKind

func (k daKinds) WorkspaceKind(context.Context, string) (workspaceKind, error) {
	return workspaceKind(k), nil
}

func (w *daWriter) GrantDefault(_ context.Context, org string, grants []organizationservice.FeatureGrant, _ string) error {
	w.org, w.grants = org, grants
	return nil
}

func TestProvisionDefaultAccessGrantsProductFeatures(t *testing.T) {
	products := &daProducts{product: &catalogdomain.Product{Features: []catalogdomain.ProductFeature{
		{FeatureKey: "user.max", Value: json.RawMessage(`1`)},
		{FeatureKey: "crm.enabled", Value: json.RawMessage(`true`)},
		{FeatureKey: "legacy.gone", Value: json.RawMessage(`1`)}, // tidak ada di registry → dilewati
	}}}
	writer := &daWriter{}
	p := defaultAccessProvisioner{scopes: daScopes{}, products: products, features: daFeatures{}, writer: writer, kinds: daKinds(workspaceTenant), sku: "FREE"}
	if err := p.ProvisionDefaultAccess(context.Background(), "org-1"); err != nil {
		t.Fatal(err)
	}
	if products.asked != "FREE" || writer.org != "org-1" || len(writer.grants) != 2 ||
		writer.grants[0].Key != "user.max" || writer.grants[0].ValueType != "integer" || writer.grants[1].ValueType != "boolean" {
		t.Fatalf("asked=%q org=%q grants=%+v", products.asked, writer.org, writer.grants)
	}
}

func TestProvisionDefaultAccessMissingProductThenRecovers(t *testing.T) {
	products := &daProducts{}
	writer := &daWriter{}
	p := defaultAccessProvisioner{scopes: daScopes{}, products: products, features: daFeatures{}, writer: writer, kinds: daKinds(workspaceTenant), sku: "FREE"}
	if err := p.ProvisionDefaultAccess(context.Background(), "org-1"); !errors.Is(err, ErrDefaultProductNotFound) {
		t.Fatalf("err = %v, want DEFAULT_PRODUCT_NOT_FOUND", err)
	}
	if writer.org != "" {
		t.Fatal("nothing must be written when the default product is missing")
	}
	products.product = &catalogdomain.Product{Features: []catalogdomain.ProductFeature{{FeatureKey: "user.max", Value: json.RawMessage(`1`)}}}
	if err := p.ProvisionDefaultAccess(context.Background(), "org-1"); err != nil || len(writer.grants) != 1 {
		t.Fatalf("second call err=%v grants=%+v", err, writer.grants)
	}
}

func grantValues(grants []organizationservice.FeatureGrant) map[string]string {
	out := map[string]string{}
	for _, g := range grants {
		out[g.Key] = string(g.Value)
	}
	return out
}

func newBaseProvisioner(kind workspaceKind, products *daProducts, writer *daWriter) defaultAccessProvisioner {
	return defaultAccessProvisioner{scopes: daScopes{}, products: products, features: daFeatures{}, writer: writer, kinds: daKinds(kind), sku: "FREE"}
}

func TestProvisionTenantGetsBaseAndFree(t *testing.T) {
	products := &daProducts{
		product: &catalogdomain.Product{Features: []catalogdomain.ProductFeature{{FeatureKey: "user.max", Value: json.RawMessage(`9`)}}},
		base:    &catalogdomain.Product{Features: []catalogdomain.ProductFeature{{FeatureKey: "user.max", Value: json.RawMessage(`2`)}}},
	}
	writer := &daWriter{}
	if err := newBaseProvisioner(workspaceTenant, products, writer).ProvisionDefaultAccess(context.Background(), "org-1"); err != nil {
		t.Fatal(err)
	}
	if writer.baseOrg != "org-1" || grantValues(writer.base)["user.max"] != "2" || grantValues(writer.grants)["user.max"] != "9" {
		t.Fatalf("writer = %+v", writer)
	}
	if products.askedBy[0] != BaseTenantSKU {
		t.Fatalf("asked %v, want %s first", products.askedBy, BaseTenantSKU)
	}
}

func TestProvisionTenantCustomerGetsBaseOnly(t *testing.T) {
	products := &daProducts{product: &catalogdomain.Product{Features: []catalogdomain.ProductFeature{{FeatureKey: "user.max", Value: json.RawMessage(`9`)}}}}
	writer := &daWriter{}
	if err := newBaseProvisioner(workspaceTenantCustomer, products, writer).ProvisionDefaultAccess(context.Background(), "org-1"); err != nil {
		t.Fatal(err)
	}
	if writer.org != "" {
		t.Fatalf("tenant customer must never receive the free plan: %+v", writer)
	}
	if len(products.askedBy) != 1 || products.askedBy[0] != BaseCustomerSKU || writer.baseOrg != "org-1" {
		t.Fatalf("asked=%v base=%q", products.askedBy, writer.baseOrg)
	}
}

func TestProvisionPlatformOrgGetsNothing(t *testing.T) {
	products, writer := &daProducts{}, &daWriter{}
	if err := newBaseProvisioner(workspacePlatform, products, writer).ProvisionDefaultAccess(context.Background(), "org-1"); err != nil {
		t.Fatal(err)
	}
	if writer.org != "" || writer.baseOrg != "" {
		t.Fatalf("platform org is not entitlement-gated: %+v", writer)
	}
}

// Produk set dasar belum dibuat di katalog: angka di kode tetap berlaku.
func TestProvisionBaseFallsBackToCodeDefinition(t *testing.T) {
	writer := &daWriter{}
	p := newBaseProvisioner(workspaceTenantCustomer, &daProducts{}, writer)
	p.features = daAllFeatures{}
	if err := p.ProvisionDefaultAccess(context.Background(), "org-1"); err != nil {
		t.Fatal(err)
	}
	got := grantValues(writer.base)
	if len(got) != len(BaseCustomerFeatures()) || got["users.max_users"] != "1" || got["storage.max_bytes"] != "104857600" {
		t.Fatalf("base = %v", got)
	}
}

func TestProvisionFreeFailureStillGrantsBase(t *testing.T) {
	writer := &daWriter{}
	err := newBaseProvisioner(workspaceTenant, &daProducts{}, writer).ProvisionDefaultAccess(context.Background(), "org-1")
	if !errors.Is(err, ErrDefaultProductNotFound) || writer.baseOrg != "org-1" {
		t.Fatalf("err=%v writer=%+v", err, writer)
	}
}

type daAllFeatures struct{}

func (daAllFeatures) FindByKeys(_ context.Context, keys []string) (map[string]catalogdomain.FeatureDef, error) {
	out := map[string]catalogdomain.FeatureDef{}
	for _, k := range keys {
		vt := "integer"
		for _, f := range append(BaseTenantFeatures(), BaseCustomerFeatures()...) {
			if f.FeatureKey == k && (string(f.Value) == "true" || string(f.Value) == "false") {
				vt = "boolean"
			}
		}
		out[k] = catalogdomain.FeatureDef{Key: k, ValueType: vt}
	}
	return out, nil
}
