package service

// uncappedWhenAbsentQuotaKeys are the quota keys introduced by migrations
// 000158/000159. Products and contracts sold before those migrations never
// carried them, so an organization with NO entitlement row for one of these
// keys is treated as uncapped (RequireRoom allows, the summary reports
// `unlimited`). A row with explicit enabled=false is still "not enabled", and a
// row with a limit is enforced. Older keys (crm.max_contacts, landing.max_pages,
// users.max_users, storage.max_bytes, ...) keep their original semantics.
var uncappedWhenAbsentQuotaKeys = []string{
	"crm.max_leads", "crm.max_companies", "crm.max_deals", "crm.max_pipelines",
	"crm.max_quotations_per_month", "crm.max_sales_orders_per_month",
	"receivable.max_invoices_per_month", "domain.max_domains",
	"mikrotik.max_routers",
}

// UncappedWhenAbsentQuotaKeys returns a copy of the quota keys that are
// uncapped for an organization holding no entitlement row for them.
func UncappedWhenAbsentQuotaKeys() []string {
	return append([]string(nil), uncappedWhenAbsentQuotaKeys...)
}

// IsUncappedWhenAbsent reports whether a missing entitlement row for featureKey
// means "no cap" rather than "not enabled".
func IsUncappedWhenAbsent(featureKey string) bool {
	for _, k := range uncappedWhenAbsentQuotaKeys {
		if k == featureKey {
			return true
		}
	}
	return false
}

// defaultLimitWhenAbsent holds quota keys where an organization with NO
// effective entitlement row gets a fixed default cap instead of "not enabled".
// An expired or inactive row is not effective, so it also falls back to the
// default, and so does an enabled row without a numeric "limit" (a grant re-run
// without --limit must not lift the cap). A row with a limit overrides the
// default; enabled=false still means "not enabled".
var defaultLimitWhenAbsent = map[string]int64{
	"social.max_service_areas": 10,
}

// DefaultLimitWhenAbsent returns the cap applied when the organization holds no
// effective entitlement row for featureKey, and whether such a default exists.
func DefaultLimitWhenAbsent(featureKey string) (int64, bool) {
	limit, ok := defaultLimitWhenAbsent[featureKey]
	return limit, ok
}

// rowLimit reads the "limit" of an enabled entitlement row. For keys in
// defaultLimitWhenAbsent a row without a limit gets the default; for any other
// key it stays nil (unlimited).
func rowLimit(featureKey string, limits map[string]any) (*int64, error) {
	limit, err := guardLimit(limits, "limit")
	if err != nil || limit != nil {
		return limit, err
	}
	if d, ok := DefaultLimitWhenAbsent(featureKey); ok {
		return &d, nil
	}
	return nil, nil
}
