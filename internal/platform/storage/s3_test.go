package storage

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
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

func TestS3ProviderCopy(t *testing.T) {
	var gotPath, gotSource string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotSource = r.URL.Path, r.Header.Get("X-Amz-Copy-Source")
		if strings.Contains(r.URL.Path, "missing") {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`<?xml version="1.0"?><Error><Code>NoSuchKey</Code><Message>x</Message></Error>`))
			return
		}
		_, _ = w.Write([]byte(`<?xml version="1.0"?><CopyObjectResult><ETag>"abc"</ETag></CopyObjectResult>`))
	}))
	defer srv.Close()
	provider, err := NewS3Provider(S3Config{Endpoint: srv.URL, Bucket: "b", AccessKey: "k", SecretKey: "s", UsePathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := provider.Copy(ctx, "photo/2026/11/a_1080.webp", "quarantine/photo/2026/11/a_1080.webp"); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if gotPath != "/b/quarantine/photo/2026/11/a_1080.webp" || gotSource != "b/photo/2026/11/a_1080.webp" {
		t.Fatalf("path=%q copy-source=%q", gotPath, gotSource)
	}
	if err := provider.Copy(ctx, "photo/missing.webp", "quarantine/photo/missing.webp"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("Copy missing = %v, want ErrObjectNotFound", err)
	}
	if err := provider.Copy(ctx, "../x", "y"); !errors.Is(err, ErrInvalidTenantObject) {
		t.Fatalf("Copy unsafe = %v", err)
	}
}

func TestContentDisposition(t *testing.T) {
	cases := []struct {
		name     string
		inline   bool
		filename string
		want     string
	}{
		{"attachment unicode+quotes", false, `laporan "Q3"; final é.pdf`,
			`attachment; filename="laporan _Q3__ final _.pdf"; filename*=UTF-8''laporan%20%22Q3%22%3B%20final%20%C3%A9.pdf`},
		{"inline plain", true, "a-b_c.txt", `inline; filename="a-b_c.txt"; filename*=UTF-8''a-b_c.txt`},
		{"backslash", false, `a\b.txt`, `attachment; filename="a_b.txt"; filename*=UTF-8''a%5Cb.txt`},
		{"crlf injection", false, "a\r\nX-Evil: 1.txt",
			`attachment; filename="a__X-Evil: 1.txt"; filename*=UTF-8''a%0D%0AX-Evil%3A%201.txt`},
	}
	for _, c := range cases {
		got := contentDisposition(c.inline, c.filename)
		if strings.ContainsAny(got, "\r\n") {
			t.Errorf("%s: header injection survived: %q", c.name, got)
		}
		if got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

func TestPresignGetAs_ContentDisposition(t *testing.T) {
	provider, err := NewS3Provider(S3Config{
		Endpoint: "https://s3.example.test", Bucket: "b", AccessKey: "key", SecretKey: "secret", UsePathStyle: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var _ NamedPresigner = provider
	name := `laporan "Q3"; final é.pdf`
	for _, inline := range []bool{false, true} {
		res, err := provider.PresignGetAs(context.Background(), "organizations/o/private/x.pdf", name, inline)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(res.URL)
		if err != nil {
			t.Fatal(err)
		}
		cd := u.Query().Get("response-content-disposition")
		prefix := "attachment"
		if inline {
			prefix = "inline"
		}
		if !strings.HasPrefix(cd, prefix+";") ||
			!strings.Contains(cd, `filename="laporan _Q3__ final _.pdf"`) ||
			!strings.Contains(cd, `filename*=UTF-8''laporan%20%22Q3%22%3B%20final%20%C3%A9.pdf`) {
			t.Fatalf("inline=%v content-disposition = %q", inline, cd)
		}
	}
	if _, err := provider.PresignGetAs(context.Background(), "../x", "a.pdf", false); !errors.Is(err, ErrInvalidTenantObject) {
		t.Fatalf("unsafe key err = %v", err)
	}
}

func TestContentDisposition_CapsLongFilename(t *testing.T) {
	name := strings.Repeat("文", 255-len(".pdf")) + ".pdf"
	got := contentDisposition(false, name)
	if !strings.Contains(got, ".pdf\"") || !strings.HasSuffix(got, ".pdf") {
		t.Fatalf("extension lost: %q", got)
	}
	if !strings.Contains(got, "filename*=UTF-8''") {
		t.Fatalf("filename* missing: %q", got)
	}
	if len(got) > 600 {
		t.Fatalf("header too long: %d", len(got))
	}
	if capped := capFilename(name, 150); len(capped) > 150 || !utf8.ValidString(capped) {
		t.Fatalf("capFilename = %q (%d bytes)", capped, len(capped))
	}

	provider, err := NewS3Provider(S3Config{
		Endpoint: "https://s3.example.test", Bucket: "b", AccessKey: "key", SecretKey: "secret", UsePathStyle: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := provider.PresignGetAs(context.Background(), "organizations/o/private/x.pdf", name, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.URL) >= 2048 {
		t.Fatalf("presigned URL too long: %d", len(res.URL))
	}
}

func TestCapFilename_ShortAndNoExtension(t *testing.T) {
	if got := capFilename("a.pdf", 150); got != "a.pdf" {
		t.Fatalf("short = %q", got)
	}
	long := strings.Repeat("é", 200)
	got := capFilename(long, 150)
	if len(got) > 150 || !utf8.ValidString(got) {
		t.Fatalf("no-ext = %d bytes valid=%v", len(got), utf8.ValidString(got))
	}
}
