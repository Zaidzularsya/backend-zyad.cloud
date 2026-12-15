package firsttouch

import (
	"encoding/base64"
	"regexp"
	"testing"
	"time"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	in := Value{
		Code:        "ABC123",
		Channel:     "wa",
		PostID:      "0b1e7f0e-3a53-4a53-9d5e-0d3c2c1a9f11",
		FirstSeenAt: time.Date(2026, 12, 3, 7, 5, 9, 0, time.UTC),
	}
	got, ok := Decode(Encode(in))
	if !ok {
		t.Fatal("Decode returned ok=false")
	}
	if got.Code != in.Code || got.Channel != in.Channel || got.PostID != in.PostID || !got.FirstSeenAt.Equal(in.FirstSeenAt) {
		t.Fatalf("round trip mismatch: %+v vs %+v", got, in)
	}
}

func TestEncodeNormalizesToUTCSeconds(t *testing.T) {
	wib := time.FixedZone("WIB", 7*3600)
	in := Value{Code: "X", FirstSeenAt: time.Date(2026, 12, 3, 14, 5, 9, 123456789, wib)}
	got, ok := Decode(Encode(in))
	if !ok {
		t.Fatal("ok=false")
	}
	want := time.Date(2026, 12, 3, 7, 5, 9, 0, time.UTC)
	if !got.FirstSeenAt.Equal(want) {
		t.Fatalf("got %v want %v", got.FirstSeenAt, want)
	}
}

func TestDecodeRejectsBadInput(t *testing.T) {
	cases := map[string]string{
		"garbage":    "%%%",
		"empty":      "",
		"empty json": base64.RawURLEncoding.EncodeToString([]byte("{}")),
		"not json":   base64.RawURLEncoding.EncodeToString([]byte("hello")),
		"empty code": base64.RawURLEncoding.EncodeToString([]byte(`{"code":"","channel":"wa"}`)),
		"padded b64": base64.StdEncoding.EncodeToString([]byte(`{"code":"a"}`)) + "=",
	}
	for name, in := range cases {
		if _, ok := Decode(in); ok {
			t.Errorf("%s: expected ok=false", name)
		}
	}
}

func TestEncodeAlphabet(t *testing.T) {
	re := regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	s := Encode(Value{Code: "kode???>>>", Channel: "other", PostID: "p", FirstSeenAt: time.Now()})
	if !re.MatchString(s) {
		t.Fatalf("unexpected characters: %q", s)
	}
}

// Fixed literal shared with the frontend codec test (Task 6): the JS decoder
// must read this string back into the same values.
func TestEncodeFixture(t *testing.T) {
	v := Value{
		Code:        "BUDI42",
		Channel:     "wa",
		PostID:      "0b1e7f0e-3a53-4a53-9d5e-0d3c2c1a9f11",
		FirstSeenAt: time.Date(2026, 12, 3, 7, 5, 9, 0, time.UTC),
	}
	const want = "eyJjb2RlIjoiQlVESTQyIiwiY2hhbm5lbCI6IndhIiwicG9zdF9pZCI6IjBiMWU3ZjBlLTNhNTMtNGE1My05ZDVlLTBkM2MyYzFhOWYxMSIsImZpcnN0X3NlZW5fYXQiOiIyMDI2LTEyLTAzVDA3OjA1OjA5WiJ9"
	if got := Encode(v); got != want {
		t.Fatalf("Encode = %q", got)
	}
	if got, ok := Decode(want); !ok || got.Code != "BUDI42" {
		t.Fatalf("Decode fixture failed: %+v %v", got, ok)
	}
}
