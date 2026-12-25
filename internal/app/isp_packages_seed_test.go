package app

import (
	"encoding/json"
	"math/big"
	"testing"

	catalogdomain "zyad.cloud/internal/modules/catalog/domain"
)

func TestISPPackageCatalogFeaturesExistAndMatchRegistryTypes(t *testing.T) {
	registry := registryFromMigrations(t)
	base := BaseTenantFeatures()

	catalog := ISPPackageCatalog()
	if len(catalog) != 4 {
		t.Fatalf("expected 4 ISP packages (Free, Starter, Bisnis, Skala), got %d", len(catalog))
	}

	seenCodes := map[string]bool{}
	for _, spec := range catalog {
		if seenCodes[spec.Code] {
			t.Fatalf("duplicate listing code %q", spec.Code)
		}
		seenCodes[spec.Code] = true

		completed := spec.Features
		if !spec.IsFree {
			completed = catalogdomain.CompletePackage(spec.Features, base)
		}
		if err := catalogdomain.CheckPackage(completed, base); err != nil {
			t.Fatalf("package %s failed CheckPackage: %v", spec.Name, err)
		}

		for _, f := range completed {
			valType, ok := registry[f.FeatureKey]
			if !ok {
				t.Errorf("package %s: feature %s is not in registry migrations", spec.Name, f.FeatureKey)
				continue
			}
			var v any
			if err := json.Unmarshal(f.Value, &v); err != nil {
				t.Errorf("package %s: feature %s invalid json %s", spec.Name, f.FeatureKey, f.Value)
				continue
			}
			switch valType {
			case "boolean":
				if _, ok := v.(bool); !ok {
					t.Errorf("package %s: %s want boolean, got %s", spec.Name, f.FeatureKey, f.Value)
				}
			case "integer":
				n, ok := v.(float64)
				if !ok || n != float64(int64(n)) || n < 1 {
					t.Errorf("package %s: %s want integer >= 1, got %s", spec.Name, f.FeatureKey, f.Value)
				}
			}
		}
	}
}

func TestISPPackageCatalogPricesAndTiersAreMonotonic(t *testing.T) {
	catalog := ISPPackageCatalog()
	base := featureIntMap(BaseTenantFeatures())

	var prevPrice *big.Rat
	for i, spec := range catalog {
		price, ok := new(big.Rat).SetString(spec.MonthlyPrice)
		if !ok {
			t.Fatalf("%s: invalid monthly price %q", spec.Name, spec.MonthlyPrice)
		}
		if prevPrice != nil && price.Cmp(prevPrice) <= 0 {
			t.Fatalf("%s monthly price %s must be strictly greater than previous %s", spec.Name, spec.MonthlyPrice, prevPrice.FloatString(0))
		}
		prevPrice = price

		if spec.AnnualPrice != nil {
			annual, ok := new(big.Rat).SetString(*spec.AnnualPrice)
			if !ok {
				t.Fatalf("%s: invalid annual price %q", spec.Name, *spec.AnnualPrice)
			}
			twelveMonths := new(big.Rat).Mul(price, big.NewRat(12, 1))
			if annual.Cmp(twelveMonths) >= 0 {
				t.Fatalf("%s annual price %s should be cheaper than 12x monthly", spec.Name, *spec.AnnualPrice)
			}
		}

		if i == 0 {
			continue
		}
		prev := catalog[i-1]
		// Every paid tier strictly increases router & contact & user & storage limits.
		for _, key := range []string{"users.max_users", "crm.max_contacts", "landing.max_pages", "storage.max_bytes"} {
			curVal := effectiveInt(spec.Features, base, key)
			prevVal := effectiveInt(prev.Features, base, key)
			if curVal < prevVal {
				t.Errorf("%s (%s=%d) must not be smaller than %s (%d)", spec.Name, key, curVal, prev.Name, prevVal)
			}
		}
		// Pro themes must be OFF on Free & Starter, ON on Bisnis & Skala.
		hasProTheme := hasBoolTrue(spec.Features, "landing.pro_themes")
		if spec.Code == "starter-isp" && hasProTheme {
			t.Errorf("Starter RT/RW Net should keep Tema Pro Non-Editor gated for Bisnis+")
		}
		if (spec.Code == "bisnis-isp" || spec.Code == "skala-isp") && !hasProTheme {
			t.Errorf("%s must enable landing.pro_themes", spec.Name)
		}
	}
}

func featureIntMap(list []catalogdomain.ProductFeature) map[string]int64 {
	out := map[string]int64{}
	for _, f := range list {
		var n int64
		if json.Unmarshal(f.Value, &n) == nil {
			out[f.FeatureKey] = n
		}
	}
	return out
}

func effectiveInt(own []catalogdomain.ProductFeature, base map[string]int64, key string) int64 {
	if v, ok := featureIntMap(own)[key]; ok {
		return v
	}
	return base[key]
}

func hasBoolTrue(list []catalogdomain.ProductFeature, key string) bool {
	for _, f := range list {
		if f.FeatureKey == key {
			var v bool
			if json.Unmarshal(f.Value, &v) == nil && v {
				return true
			}
		}
	}
	return false
}
