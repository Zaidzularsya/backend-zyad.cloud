package handler

import (
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

// Page timestamps must leave the API in UTC like post timestamps, whatever the server zone is.
func TestPageObjectTimestampsAreUTC(t *testing.T) {
	shanghai := time.FixedZone("CST", 8*3600)
	at := time.Date(2026, 12, 2, 17, 21, 32, 0, shanghai)
	obj := toPageObject(domain.Page{OrganizationID: "o", Status: "active", ActivatedAt: at, RefreshedAt: at})
	if obj.ActivatedAt.Location() != time.UTC || obj.RefreshedAt.Location() != time.UTC || !obj.ActivatedAt.Equal(at) {
		t.Fatalf("activated_at=%v refreshed_at=%v", obj.ActivatedAt, obj.RefreshedAt)
	}
}
