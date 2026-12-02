package storage

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"
)

func TestNewS3ProviderRequiresConfig(t *testing.T) {
	cases := []S3Config{
		{},
		{Endpoint: "http://localhost:9000"},
		{Endpoint: "http://localhost:9000", Bucket: "b"},
		{Endpoint: "http://localhost:9000", Bucket: "b", AccessKey: "k"},
	}
	for i, cfg := range cases {
		if _, err := NewS3Provider(cfg); err == nil {
			t.Errorf("case %d: NewS3Provider should fail for incomplete config %+v", i, cfg)
		}
	}

	if _, err := NewS3Provider(S3Config{
		Endpoint:  "http://localhost:9000",
		Bucket:    "zyad-platform",
		AccessKey: "key",
		SecretKey: "secret",
	}); err != nil {
		t.Fatalf("NewS3Provider with full config: %v", err)
	}
}

// TestS3ProviderRejectsUnsafeKeys memastikan guard object key berjalan sebelum
// ada panggilan jaringan ke S3.
func TestS3ProviderRejectsUnsafeKeys(t *testing.T) {
	provider, err := NewS3Provider(S3Config{
		Endpoint:  "http://127.0.0.1:9000",
		Bucket:    "zyad-platform",
		AccessKey: "key",
		SecretKey: "secret",
	})
	if err != nil {
		t.Fatalf("NewS3Provider: %v", err)
	}
	ctx := context.Background()

	invalidKeys := []string{"", "../etc/passwd", "/organizations/org/public/x.png"}
	for _, key := range invalidKeys {
		if err := provider.Put(ctx, key, strings.NewReader("x"), "text/plain", 1); !errors.Is(err, ErrInvalidTenantObject) {
			t.Errorf("Put(%q) = %v, want ErrInvalidTenantObject", key, err)
		}
		if err := provider.Delete(ctx, key); !errors.Is(err, ErrInvalidTenantObject) {
			t.Errorf("Delete(%q) = %v, want ErrInvalidTenantObject", key, err)
		}
		if _, err := provider.PresignGet(ctx, key); !errors.Is(err, ErrInvalidTenantObject) {
			t.Errorf("PresignGet(%q) = %v, want ErrInvalidTenantObject", key, err)
		}
	}

	// Object key valid tapi bukan kelas public harus ditolak OpenPublic tanpa
	// menyentuh jaringan.
	nonPublic := []string{
		"organizations/11111111-1111-1111-1111-111111111111/private/landing-media/secret.pdf",
		"organizations/11111111-1111-1111-1111-111111111111/temp/landing-media/x.png",
	}
	for _, key := range nonPublic {
		if _, _, err := provider.OpenPublic(ctx, key); !errors.Is(err, ErrInvalidTenantObject) {
			t.Errorf("OpenPublic(%q) = %v, want ErrInvalidTenantObject", key, err)
		}
	}
}

// TestS3ProviderImplementsInterfaces adalah guard kompilasi tambahan.
func TestS3ProviderImplementsInterfaces(t *testing.T) {
	var _ MediaStorage = (*S3Provider)(nil)
	var _ PresignedStorage = (*S3Provider)(nil)
}

func TestPresignPutSignsContentLength(t *testing.T) {
	for _, sign := range []bool{true, false} {
		provider, err := NewS3Provider(S3Config{
			Endpoint: "https://s3.example.test", Bucket: "b", AccessKey: "key", SecretKey: "secret",
			UsePathStyle: true, SignContentLength: sign,
		})
		if err != nil {
			t.Fatal(err)
		}
		res, err := provider.PresignPut(context.Background(), "upload/2026/11/x.jpg", "image/jpeg", 1234)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(res.URL)
		if err != nil {
			t.Fatal(err)
		}
		signed := strings.Split(u.Query().Get("X-Amz-SignedHeaders"), ";")
		t.Logf("sign=%v X-Amz-SignedHeaders=%s headers=%v", sign, u.Query().Get("X-Amz-SignedHeaders"), res.Headers)
		hasCL := slices.Contains(signed, "content-length")
		cl, hasHeader := res.Headers["Content-Length"]
		if sign && (!hasCL || cl != "1234") {
			t.Fatalf("sign=true: signed headers %v, Content-Length header %q", signed, cl)
		}
		if !sign && (hasCL || hasHeader) {
			t.Fatalf("sign=false: signed headers %v, headers %v", signed, res.Headers)
		}
		if !slices.Contains(signed, "content-type") || res.Headers["Content-Type"] != "image/jpeg" {
			t.Fatalf("sign=%v: content-type must stay signed: %v %v", sign, signed, res.Headers)
		}
	}
}
