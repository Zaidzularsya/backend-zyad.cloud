package domain

import "testing"

func TestCalculateSellPrice(t *testing.T) {
	flat := TLDConfig{MarkupType: MarkupTypeFlat, MarkupValue: 25000, RoundingUnit: 1000}
	markup, sell := flat.CalculateSellPrice(222000)
	if sell != 247000 || markup != 25000 {
		t.Fatalf("flat exact: got markup=%d sell=%d", markup, sell)
	}

	// Non-multiple of 1000 rounds up
	markup, sell = flat.CalculateSellPrice(222350)
	if sell != 248000 || markup != 25650 {
		t.Fatalf("flat rounded: got markup=%d sell=%d", markup, sell)
	}

	// Percent (15% = 1500 bps)
	pct := TLDConfig{MarkupType: MarkupTypePercent, MarkupValue: 1500, RoundingUnit: 1000}
	markup, sell = pct.CalculateSellPrice(200000)
	if sell != 230000 || markup != 30000 {
		t.Fatalf("percent: got markup=%d sell=%d", markup, sell)
	}
}

func TestParseDomainName(t *testing.T) {
	tlds := []string{".com", ".id", ".my.id", ".co.id"}
	name, sld, tld, err := ParseDomainName("  TokoKita.MY.ID. ", tlds)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if name != "tokokita.my.id" || sld != "tokokita" || tld != ".my.id" {
		t.Fatalf("got name=%s sld=%s tld=%s", name, sld, tld)
	}

	if _, _, _, err := ParseDomainName("sub.tokokita.com", tlds); err == nil {
		t.Fatalf("expected subdomain rejection")
	}
}
