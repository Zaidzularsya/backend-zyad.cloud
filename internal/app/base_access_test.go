package app

import (
	"testing"

	catalogdomain "zyad.cloud/internal/modules/catalog/domain"
)

func featureValues(features []catalogdomain.ProductFeature) map[string]string {
	out := map[string]string{}
	for _, f := range features {
		out[f.FeatureKey] = string(f.Value)
	}
	return out
}

func assertFeatures(t *testing.T, got []catalogdomain.ProductFeature, want map[string]string) {
	t.Helper()
	values := featureValues(got)
	for k, v := range want {
		if values[k] != v {
			t.Errorf("%s = %q, want %q", k, values[k], v)
		}
	}
	for k := range values {
		if _, ok := want[k]; !ok {
			t.Errorf("unexpected feature %s", k)
		}
	}
}

func TestBaseTenantFeatures(t *testing.T) {
	assertFeatures(t, BaseTenantFeatures(), map[string]string{
		"crm.enabled": "true", "crm.pipeline": "true", "crm.lead_form": "true", "crm.max_contacts": "100",
		"landing.enabled": "true", "landing.max_sections_per_page": "12", "landing.max_pages": "3",
		"domain.enabled": "true", "users.invite_user": "true", "users.max_users": "2", "storage.max_bytes": "524288000",
		"receivable.enabled": "true", "receivable.online_payment": "true", "whatsapp.enabled": "true",
	})
}

func TestBaseCustomerFeatures(t *testing.T) {
	assertFeatures(t, BaseCustomerFeatures(), map[string]string{
		"crm.enabled": "true", "crm.pipeline": "true", "crm.lead_form": "true", "crm.max_contacts": "50",
		"crm.max_leads": "25", "crm.max_companies": "25", "crm.max_deals": "10", "crm.max_pipelines": "1",
		"crm.max_quotations_per_month": "5", "crm.max_sales_orders_per_month": "5",
		"landing.enabled": "true", "landing.max_sections_per_page": "12", "landing.max_pages": "1",
		"domain.enabled": "true", "domain.max_domains": "1", "users.max_users": "1", "storage.max_bytes": "104857600",
	})
}

// Set dasar hanya boleh memakai key yang benar-benar ada di registry, dengan tipe yang cocok.
func TestBaseFeaturesExistInRegistry(t *testing.T) {
	registry := registryFromMigrations(t)
	for _, f := range append(BaseTenantFeatures(), BaseCustomerFeatures()...) {
		want := "integer"
		if string(f.Value) == "true" || string(f.Value) == "false" {
			want = "boolean"
		}
		if registry[f.FeatureKey] != want {
			t.Errorf("%s: registry type %q, want %q", f.FeatureKey, registry[f.FeatureKey], want)
		}
	}
}
