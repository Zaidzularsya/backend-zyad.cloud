package storage

import (
	"crypto/md5"
	"encoding/base64"
	"testing"
	"time"
)

func TestSecureLinkSignerVector(t *testing.T) {
	s := NewSecureLinkSigner("https://media.example.test/v/dev", "testsecret")
	got := s.SignURL("photo/a.webp", time.Unix(1999998600, 0))

	sum := md5.Sum([]byte("2000005200/v/dev/photo/a.webp testsecret"))
	sig := base64.RawURLEncoding.EncodeToString(sum[:])
	want := "https://media.example.test/v/dev/photo/a.webp?e=2000005200&s=" + sig
	if got != want {
		t.Fatalf("SignURL = %q, want %q", got, want)
	}
}

// Literal dari `openssl md5 -binary | base64` supaya backend = nginx secure_link = infra/media/lib.sh.
func TestSecureLinkInfraVector(t *testing.T) {
	const want = "Wm9BM6EisoXeyqyRwbZ-0g"
	if got := NewSecureLinkSigner("https://media.example.test/v/dev", "testsecret").signature("/v/dev/photo/a.webp", 2000000000); got != want {
		t.Fatalf("signature = %q, want %q", got, want)
	}
}

func TestSecureLinkStablePerHour(t *testing.T) {
	s := NewSecureLinkSigner("https://media.example.test/v/dev", "testsecret")
	a := s.SignURL("photo/a.webp", time.Unix(1999998000, 0))
	b := s.SignURL("photo/a.webp", time.Unix(1999998000+3599, 0))
	if a != b {
		t.Fatalf("URL berubah dalam jam yang sama: %q vs %q", a, b)
	}
	c := s.SignURL("photo/a.webp", time.Unix(1999998000+3600, 0))
	if a == c {
		t.Fatal("URL harus berubah di jam berikutnya")
	}
}

func TestSecureLinkRejectsUnsafeKey(t *testing.T) {
	s := NewSecureLinkSigner("https://media.example.test/v/dev", "testsecret")
	for _, key := range []string{"", "photo/a b.webp", "photo/a?x=1.webp", "photo/é.webp", "a#b"} {
		if got := s.SignURL(key, time.Unix(1999998600, 0)); got != "" {
			t.Errorf("SignURL(%q) = %q, want empty", key, got)
		}
	}
}
