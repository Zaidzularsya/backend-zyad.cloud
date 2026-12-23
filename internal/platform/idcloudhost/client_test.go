package idcloudhost

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHTTPClientCheckAndRegister(t *testing.T) {
	var gotAuth, gotIdem string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotIdem = r.Header.Get("Idempotency-Key")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/domains/check":
			_, _ = w.Write([]byte(`{"data":{"results":[{"name":"contoh.id","available":true,"registry":"PANDI","pricing":{"retail":250000,"effective":200000,"tax":22000,"grand_total":222000,"tax_pct":11,"tax_label":"PPN","source":"default","currency":"IDR"}}]}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/domains":
			_, _ = w.Write([]byte(`{"data":{"order_id":"ORD-1001","domain":"contoh.id","status":"active","expires_at":"2027-12-23T00:00:00Z","charged":222000,"balance_after":778000}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/account/balance":
			_, _ = w.Write([]byte(`{"data":{"balance":1000000,"available":1000000,"held":0}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewHTTPClient(Config{BaseURL: srv.URL + "/v1", APIKey: "rsl_live_testkey"})
	ctx := context.Background()

	res, err := client.CheckAvailability(ctx, []string{"contoh.id"})
	if err != nil {
		t.Fatalf("CheckAvailability error: %v", err)
	}
	if gotAuth != "Bearer rsl_live_testkey" {
		t.Fatalf("expected bearer token, got %q", gotAuth)
	}
	if len(res) != 1 || !res[0].Available || res[0].Pricing == nil || res[0].Pricing.GrandTotal != 222000 {
		t.Fatalf("unexpected availability result: %+v", res)
	}

	reg, err := client.RegisterDomain(ctx, "order-idem-1", RegisterDomainRequest{
		Name:               "contoh.id",
		PeriodYears:        1,
		Nameservers:        []string{"ns1.mock.cloudflare.com", "ns2.mock.cloudflare.com"},
		RegistrantHandleID: "h-1",
	})
	if err != nil {
		t.Fatalf("RegisterDomain error: %v", err)
	}
	if gotIdem != "order-idem-1" {
		t.Fatalf("expected Idempotency-Key header, got %q", gotIdem)
	}
	if reg.OrderID != "ORD-1001" || reg.Charged != 222000 {
		t.Fatalf("unexpected register response: %+v", reg)
	}

	bal, err := client.GetBalance(ctx)
	if err != nil || bal.Available != 1000000 {
		t.Fatalf("unexpected balance: %+v, err=%v", bal, err)
	}
}

func TestHTTPClientInsufficientBalanceError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusPaymentRequired)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]string{
				"code":    "insufficient_balance",
				"message": "Saldo deposit kurang",
			},
		})
	}))
	defer srv.Close()

	client := NewHTTPClient(Config{BaseURL: srv.URL, APIKey: "k"})
	_, err := client.RegisterDomain(context.Background(), "idem", RegisterDomainRequest{Name: "a.com"})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !apiErr.IsInsufficientBalance() {
		t.Fatalf("expected insufficient_balance APIError, got %v", err)
	}
}

func TestVerifyWebhookSignature(t *testing.T) {
	secret := "whsec_test_123"
	body := []byte(`{"order_id":"ORD-1","domain":"contoh.id"}`)
	now := time.Unix(1766470000, 0).UTC()

	sigMac := hmac.New(sha256.New, []byte(secret))
	sigMac.Write(body)
	xSig := "sha256=" + hex.EncodeToString(sigMac.Sum(nil))

	ts := fmt.Sprintf("%d", now.Unix())
	webMac := hmac.New(sha256.New, []byte(secret))
	webMac.Write([]byte(ts + "."))
	webMac.Write(body)
	xWebSig := fmt.Sprintf("t=%s,v1=%s", ts, hex.EncodeToString(webMac.Sum(nil)))

	if err := VerifyWebhookSignature(secret, body, xSig, xWebSig, now); err != nil {
		t.Fatalf("expected valid signature, got %v", err)
	}
	if err := VerifyWebhookSignature(secret, []byte(`{"tampered":true}`), xSig, xWebSig, now); !errors.Is(err, ErrInvalidWebhookSignature) {
		t.Fatalf("expected ErrInvalidWebhookSignature for tampered body, got %v", err)
	}
	if err := VerifyWebhookSignature(secret, body, xSig, xWebSig, now.Add(6*time.Minute)); !errors.Is(err, ErrExpiredWebhookTimestamp) {
		t.Fatalf("expected ErrExpiredWebhookTimestamp, got %v", err)
	}
}

func TestMockClientEndToEnd(t *testing.T) {
	ctx := context.Background()
	m := NewMockClient(500000)

	check, err := m.CheckAvailability(ctx, []string{"usaha.id", "ai.id", "taken123.com"})
	if err != nil {
		t.Fatalf("check error: %v", err)
	}
	if !check[0].Available || check[0].IsPremium {
		t.Fatalf("expected usaha.id available non-premium, got %+v", check[0])
	}
	if !check[1].IsPremium || !check[1].IsLengthBased {
		t.Fatalf("expected ai.id length-based premium, got %+v", check[1])
	}
	if check[2].Available {
		t.Fatalf("expected taken123.com unavailable")
	}

	// Register with idempotency
	req := RegisterDomainRequest{
		Name:               "usaha.id",
		PeriodYears:        1,
		Nameservers:        []string{"ns1.mock.cloudflare.com", "ns2.mock.cloudflare.com"},
		RegistrantHandleID: "h-1",
	}
	r1, err := m.RegisterDomain(ctx, "idem-1", req)
	if err != nil {
		t.Fatalf("register error: %v", err)
	}
	r2, err := m.RegisterDomain(ctx, "idem-1", req)
	if err != nil || r2.OrderID != r1.OrderID || r2.BalanceAfter != r1.BalanceAfter {
		t.Fatalf("expected idempotent register response, got %+v vs %+v", r1, r2)
	}

	// Simulate low balance
	m.SetBalance(1000)
	_, err = m.RegisterDomain(ctx, "idem-2", RegisterDomainRequest{
		Name:               "usaha2.id",
		PeriodYears:        1,
		Nameservers:        []string{"ns1.mock.cloudflare.com", "ns2.mock.cloudflare.com"},
		RegistrantHandleID: "h-1",
	})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !apiErr.IsInsufficientBalance() {
		t.Fatalf("expected insufficient balance error, got %v", err)
	}
}
