package service

import (
	"context"
	"testing"
	"time"

	coretenant "zyad.cloud/internal/core/tenant"
	catalogdomain "zyad.cloud/internal/modules/catalog/domain"
	"zyad.cloud/internal/modules/organization/dto"
	organizationmodel "zyad.cloud/internal/modules/organization/model"
)

const serviceAreasKey = "social.max_service_areas"

// An expired or inactive grant is filtered out by FindEffective, so it reaches the
// enforcer as "absent" (pgx.ErrNoRows) and the default applies again.
func TestServiceAreaLimitDefaultsToTenWhenAbsent(t *testing.T) {
	if d, ok := DefaultLimitWhenAbsent(serviceAreasKey); !ok || d != 10 {
		t.Fatalf("DefaultLimitWhenAbsent = %d, %v; want 10, true", d, ok)
	}
	e := customerEnforcer(serviceAreasKey, fakePresence{absent: true}, stubEntitlementEvaluator{err: notEntitledErr}, 0)
	limit, err := e.Limit(context.Background(), "org-1", serviceAreasKey)
	if err != nil || limit == nil || *limit != 10 {
		t.Fatalf("Limit = %v, %v; want 10", limit, err)
	}

	// RequireRoom agrees with Limit for this key.
	if err := customerEnforcer(serviceAreasKey, fakePresence{absent: true}, stubEntitlementEvaluator{err: notEntitledErr}, 9).
		RequireRoom(context.Background(), "org-1", serviceAreasKey); err != nil {
		t.Fatalf("RequireRoom at 9/10: %v", err)
	}
	assertAppErrorCode(t, customerEnforcer(serviceAreasKey, fakePresence{absent: true}, stubEntitlementEvaluator{err: notEntitledErr}, 10).
		RequireRoom(context.Background(), "org-1", serviceAreasKey), "QUOTA_EXCEEDED")
}

func TestServiceAreaLimitUsesOverrideRow(t *testing.T) {
	row := organizationmodel.Entitlement{FeatureKey: serviceAreasKey, Limits: map[string]any{"limit": int64(25)}}
	e := customerEnforcer(serviceAreasKey, fakePresence{ent: row}, stubEntitlementEvaluator{entitlement: row}, 0)
	limit, err := e.Limit(context.Background(), "org-1", serviceAreasKey)
	if err != nil || limit == nil || *limit != 25 {
		t.Fatalf("Limit = %v, %v; want 25", limit, err)
	}

	// A JSON-decoded row (float64) is read the same way.
	jsonRow := organizationmodel.Entitlement{FeatureKey: serviceAreasKey, Limits: map[string]any{"limit": float64(3)}}
	limit, err = customerEnforcer(serviceAreasKey, fakePresence{ent: jsonRow}, stubEntitlementEvaluator{entitlement: jsonRow}, 0).
		Limit(context.Background(), "org-1", serviceAreasKey)
	if err != nil || limit == nil || *limit != 3 {
		t.Fatalf("Limit(float row) = %v, %v; want 3", limit, err)
	}

	disabled := organizationmodel.Entitlement{FeatureKey: serviceAreasKey, Limits: map[string]any{"value": false, "enabled": false}}
	_, err = customerEnforcer(serviceAreasKey, fakePresence{ent: disabled}, stubEntitlementEvaluator{err: notEntitledErr}, 0).
		Limit(context.Background(), "org-1", serviceAreasKey)
	assertAppErrorCode(t, err, "FEATURE_NOT_ENABLED")
}

func TestServiceAreaLimitPlatformUnlimited(t *testing.T) {
	calls := 0
	e := NewQuotaEnforcer(platformGuard(), fakePresence{absent: true, calls: &calls}, fakeFeatureDefs{}, NewQuotaMeterRegistry(), time.Now)
	limit, err := e.Limit(context.Background(), "org-1", serviceAreasKey)
	if err != nil || limit != nil {
		t.Fatalf("Limit = %v, %v; want nil (unlimited)", limit, err)
	}
	if calls != 0 {
		t.Fatalf("presence lookup called %d times for a platform org", calls)
	}
}

func TestOtherKeysUnchangedByDefaultRule(t *testing.T) {
	for _, key := range append(UncappedWhenAbsentQuotaKeys(), "crm.max_contacts", "landing.max_pages", "users.max_users", "storage.max_bytes") {
		if _, ok := DefaultLimitWhenAbsent(key); ok {
			t.Fatalf("%s must not have a default limit", key)
		}
	}
	if IsUncappedWhenAbsent(serviceAreasKey) {
		t.Fatal("social.max_service_areas must not be uncapped when absent")
	}

	leads := customerEnforcer("crm.max_leads", fakePresence{absent: true}, stubEntitlementEvaluator{err: notEntitledErr}, 1_000_000)
	if err := leads.RequireRoom(context.Background(), "org-1", "crm.max_leads"); err != nil {
		t.Fatalf("crm.max_leads absent RequireRoom = %v, want uncapped", err)
	}
	if limit, err := leads.Limit(context.Background(), "org-1", "crm.max_leads"); err != nil || limit != nil {
		t.Fatalf("crm.max_leads absent Limit = %v, %v; want nil (uncapped)", limit, err)
	}

	contacts := customerEnforcer("crm.max_contacts", fakePresence{absent: true}, stubEntitlementEvaluator{err: notEntitledErr}, 0)
	assertAppErrorCode(t, contacts.RequireRoom(context.Background(), "org-1", "crm.max_contacts"), "FEATURE_NOT_ENABLED")
	_, err := contacts.Limit(context.Background(), "org-1", "crm.max_contacts")
	assertAppErrorCode(t, err, "FEATURE_NOT_ENABLED")

	// Summary: absent legacy key hidden, absent new key unlimited (unchanged).
	contactsDef := catalogdomain.FeatureDef{Key: "crm.max_contacts", Module: "crm", ValueType: "integer", ResetStrategy: "never", IsActive: true}
	for _, it := range summaryFor(t, false, []catalogdomain.FeatureDef{contactsDef, dealsDef}, nil, 0) {
		want := map[string]string{"crm.max_contacts": "hidden", "crm.max_deals": "unlimited"}[it.FeatureKey]
		if it.State != want || it.Limit != nil {
			t.Fatalf("%s: item = %+v, want state %s", it.FeatureKey, it, want)
		}
	}
}

func TestSummaryShowsDefaultLimitForServiceAreas(t *testing.T) {
	def := catalogdomain.FeatureDef{Key: serviceAreasKey, Module: "social", Name: "Area Layanan", ValueType: "integer", Unit: "district", ResetStrategy: "never", IsActive: true}
	summary := func(platform bool, ents []organizationmodel.Entitlement, used int64) dto.EntitlementSummaryItem {
		typ := coretenant.OrganizationTypeCustomer
		if platform {
			typ = coretenant.OrganizationTypePlatform
		}
		meters := NewQuotaMeterRegistry()
		meters.Register(serviceAreasKey, fakeMeter{used: used})
		items, err := NewEntitlementSummaryService(fakeEntitlementLister{items: ents}, fakeFeatureDefLister{defs: []catalogdomain.FeatureDef{def}},
			meters, stubOrganizationTypeResolver{organization: organizationmodel.Organization{Type: typ}}, time.Now).
			Summary(context.Background(), "org-1")
		if err != nil || len(items) != 1 {
			t.Fatalf("Summary = %+v, %v", items, err)
		}
		return items[0]
	}

	it := summary(false, nil, 12)
	if it.State != "quota" || it.Limit == nil || *it.Limit != 10 || it.Used == nil || *it.Used != 12 ||
		it.Remaining == nil || *it.Remaining != 0 || !it.AtLimit {
		t.Fatalf("absent item = %+v, want quota 12/10", it)
	}
	it = summary(false, []organizationmodel.Entitlement{ent(serviceAreasKey, map[string]any{"limit": int64(25)})}, 4)
	if it.State != "quota" || *it.Limit != 25 || *it.Remaining != 21 || it.AtLimit {
		t.Fatalf("override item = %+v", it)
	}
	if it = summary(true, nil, 50); it.State != "unlimited" || it.Limit != nil {
		t.Fatalf("platform item = %+v", it)
	}
}

// A grant re-run without a limit (CLI without --limit, or a super-admin override
// carrying only {"enabled":true}) must not lift the default cap.
func TestServiceAreaRowWithoutLimitFallsBackToDefault(t *testing.T) {
	def := catalogdomain.FeatureDef{Key: serviceAreasKey, Module: "social", Name: "Area Layanan", ValueType: "integer", Unit: "district", ResetStrategy: "never", IsActive: true}
	for name, limits := range map[string]map[string]any{
		"empty":        {},
		"enabled-only": {"enabled": true},
	} {
		t.Run(name, func(t *testing.T) {
			row := organizationmodel.Entitlement{FeatureKey: serviceAreasKey, Limits: limits}
			eval := stubEntitlementEvaluator{entitlement: row}

			limit, err := customerEnforcer(serviceAreasKey, fakePresence{ent: row}, eval, 0).
				Limit(context.Background(), "org-1", serviceAreasKey)
			if err != nil || limit == nil || *limit != 10 {
				t.Fatalf("Limit = %v, %v; want 10", limit, err)
			}

			if err := customerEnforcer(serviceAreasKey, fakePresence{ent: row}, eval, 9).
				RequireRoom(context.Background(), "org-1", serviceAreasKey); err != nil {
				t.Fatalf("RequireRoom at 9/10: %v", err)
			}
			assertAppErrorCode(t, customerEnforcer(serviceAreasKey, fakePresence{ent: row}, eval, 10).
				RequireRoom(context.Background(), "org-1", serviceAreasKey), "QUOTA_EXCEEDED")

			meters := NewQuotaMeterRegistry()
			meters.Register(serviceAreasKey, fakeMeter{used: 4})
			items, err := NewEntitlementSummaryService(fakeEntitlementLister{items: []organizationmodel.Entitlement{row}},
				fakeFeatureDefLister{defs: []catalogdomain.FeatureDef{def}}, meters,
				stubOrganizationTypeResolver{organization: organizationmodel.Organization{Type: coretenant.OrganizationTypeCustomer}}, time.Now).
				Summary(context.Background(), "org-1")
			if err != nil || len(items) != 1 {
				t.Fatalf("Summary = %+v, %v", items, err)
			}
			if it := items[0]; it.State != "quota" || it.Limit == nil || *it.Limit != 10 || it.Remaining == nil || *it.Remaining != 6 {
				t.Fatalf("summary item = %+v, want quota 4/10", it)
			}
		})
	}
}

// Keys without a default keep "row without limit = unlimited".
func TestRowWithoutLimitUnchangedForOtherKeys(t *testing.T) {
	for _, key := range []string{"crm.max_contacts", "crm.max_leads"} {
		row := organizationmodel.Entitlement{FeatureKey: key, Limits: map[string]any{}}
		eval := stubEntitlementEvaluator{entitlement: row}
		e := customerEnforcer(key, fakePresence{ent: row}, eval, 1_000_000)
		if limit, err := e.Limit(context.Background(), "org-1", key); err != nil || limit != nil {
			t.Fatalf("%s Limit = %v, %v; want nil (unlimited)", key, limit, err)
		}
		if err := e.RequireRoom(context.Background(), "org-1", key); err != nil {
			t.Fatalf("%s RequireRoom = %v; want nil (unlimited)", key, err)
		}
	}
	contactsDef := catalogdomain.FeatureDef{Key: "crm.max_contacts", Module: "crm", ValueType: "integer", ResetStrategy: "never", IsActive: true}
	items := summaryFor(t, false, []catalogdomain.FeatureDef{contactsDef}, []organizationmodel.Entitlement{ent("crm.max_contacts", map[string]any{})}, 0)
	if len(items) != 1 || items[0].State != "unlimited" || items[0].Limit != nil {
		t.Fatalf("crm.max_contacts {} summary = %+v, want unlimited", items)
	}
}
