package cloudflaredns

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHTTPClientEnsureZoneAndUpsertARecord(t *testing.T) {
	createdZone := false
	createdRecord := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones":
			_, _ = w.Write([]byte(`{"success":true,"result":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/zones":
			createdZone = true
			_, _ = w.Write([]byte(`{"success":true,"result":{"id":"z-123","name":"contoh.id","name_servers":["ada.ns.cloudflare.com","bob.ns.cloudflare.com"]}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/zones/z-123/dns_records":
			_, _ = w.Write([]byte(`{"success":true,"result":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/zones/z-123/dns_records":
			createdRecord = true
			_, _ = w.Write([]byte(`{"success":true,"result":{"id":"rec-1"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewHTTPClient(Config{BaseURL: srv.URL, APIToken: "tok", AccountID: "acc-1"})
	z, err := client.EnsureZone(context.Background(), "contoh.id")
	if err != nil {
		t.Fatalf("EnsureZone error: %v", err)
	}
	if !createdZone || z.ID != "z-123" || len(z.Nameservers) != 2 {
		t.Fatalf("unexpected zone: %+v", z)
	}
	if err := client.UpsertARecord(context.Background(), z.ID, "contoh.id", "203.0.113.10"); err != nil {
		t.Fatalf("UpsertARecord error: %v", err)
	}
	if !createdRecord {
		t.Fatalf("expected DNS record creation")
	}
}

func TestMockClient(t *testing.T) {
	m := NewMockClient()
	z, err := m.EnsureZone(context.Background(), "toko.id")
	if err != nil || len(z.Nameservers) != 2 {
		t.Fatalf("unexpected mock zone: %+v, err=%v", z, err)
	}
	if err := m.UpsertARecord(context.Background(), z.ID, "toko.id", "127.0.0.1"); err != nil {
		t.Fatalf("upsert error: %v", err)
	}
	recs := m.Records(z.ID)
	if recs["toko.id"] != "127.0.0.1" {
		t.Fatalf("unexpected records: %+v", recs)
	}
}
