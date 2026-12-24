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

func TestHTTPClientListPublicTLDsAndDocTypes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/public/tlds":
			_, _ = w.Write([]byte(`{"data":[{"tld":".com","registry":"Verisign","category":"gTLD","register_price":240000,"renew_price":240000,"currency":"IDR","min_period_years":1,"max_period_years":10},{"tld":".co.id","registry":"PANDI","category":"ccTLD","register_price":300000,"renew_price":300000,"currency":"IDR","min_period_years":1,"max_period_years":5}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/doc-types":
			_, _ = w.Write([]byte(`{"data":[{"code":"NIB_CO_ID","label":"NIB","category":"legal","applies_to":"registrant","required_for":[".co.id"],"max_size_mb":10}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewHTTPClient(Config{BaseURL: srv.URL + "/v1", APIKey: "k"})
	ctx := context.Background()

	tlds, err := client.ListPublicTLDs(ctx)
	if err != nil {
		t.Fatalf("ListPublicTLDs error: %v", err)
	}
	if len(tlds) != 2 || tlds[0].TLD != ".com" || tlds[1].TLD != ".co.id" {
		t.Fatalf("unexpected public TLDs: %+v", tlds)
	}

	docs, err := client.ListDocTypes(ctx)
	if err != nil {
		t.Fatalf("ListDocTypes error: %v", err)
	}
	if len(docs) != 1 || docs[0].Code != "NIB_CO_ID" || len(docs[0].RequiredFor) != 1 || docs[0].RequiredFor[0] != ".co.id" {
		t.Fatalf("unexpected doc types: %+v", docs)
	}
}

func TestHTTPClientKYCDocumentUploadFlow(t *testing.T) {
	var s3GotAuth string
	var s3GotBody []byte
	s3Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		s3GotAuth = r.Header.Get("Authorization")
		buf := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(buf)
		s3GotBody = buf
		w.WriteHeader(http.StatusOK)
	}))
	defer s3Srv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/documents/upload-url":
			_, _ = fmt.Fprintf(w, `{"data":{"key":"RSL-8901/nib.pdf","upload_url":%q,"headers":{"Content-Type":"application/pdf"}}}`, s3Srv.URL+"/upload/nib.pdf")
		case r.Method == http.MethodPost && r.URL.Path == "/v1/documents":
			_, _ = w.Write([]byte(`{"data":{"id":"doc-101","doc_type":"NIB_CO_ID","filename":"nib.pdf","domain_name":"contoh.co.id","status":"pending_verification"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/documents":
			_, _ = w.Write([]byte(`{"data":[{"id":"doc-101","doc_type":"NIB_CO_ID","filename":"nib.pdf","domain_name":"contoh.co.id","status":"approved"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer apiSrv.Close()

	client := NewHTTPClient(Config{BaseURL: apiSrv.URL + "/v1", APIKey: "rsl_secret_key"})
	ctx := context.Background()

	ticket, err := client.RequestDocumentUploadURL(ctx, DocumentUploadURLRequest{
		DocType:     "NIB_CO_ID",
		Filename:    "nib.pdf",
		ContentType: "application/pdf",
		SizeBytes:   9,
	})
	if err != nil || ticket.Key != "RSL-8901/nib.pdf" {
		t.Fatalf("RequestDocumentUploadURL failed: %+v err=%v", ticket, err)
	}

	payload := []byte("%PDF-1.4\n")
	if err := client.UploadDocumentToPresignedURL(ctx, ticket.UploadURL, ticket.Headers, "application/pdf", payload); err != nil {
		t.Fatalf("UploadDocumentToPresignedURL failed: %v", err)
	}
	if s3GotAuth != "" {
		t.Fatalf("expected no Authorization header on presigned S3 PUT, got %q", s3GotAuth)
	}
	if string(s3GotBody) != string(payload) {
		t.Fatalf("unexpected S3 uploaded bytes: %q", string(s3GotBody))
	}

	confirmed, err := client.ConfirmDocumentUpload(ctx, ConfirmDocumentRequest{
		Key:         ticket.Key,
		DocType:     "NIB_CO_ID",
		Filename:    "nib.pdf",
		SizeBytes:   int64(len(payload)),
		ContentType: "application/pdf",
		DomainName:  "contoh.co.id",
	})
	if err != nil || confirmed.ID != "doc-101" || confirmed.Status != "pending_verification" {
		t.Fatalf("ConfirmDocumentUpload failed: %+v err=%v", confirmed, err)
	}

	listed, err := client.ListDocuments(ctx, "contoh.co.id")
	if err != nil || len(listed) != 1 || listed[0].Status != "approved" {
		t.Fatalf("ListDocuments failed: %+v err=%v", listed, err)
	}
}
