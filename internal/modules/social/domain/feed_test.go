package domain

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNormalizePostBody(t *testing.T) {
	tests := []struct {
		name   string
		body   string
		photos int
		want   string
		err    error
	}{
		{"blank no photo", "  ", 0, "", ErrPostEmpty},
		{"empty with photo", "", 1, "", nil},
		{"trimmed", "  halo \n", 0, "halo", nil},
		{"2000 runes ok", strings.Repeat("é", 2000), 0, strings.Repeat("é", 2000), nil},
		{"2001 runes", strings.Repeat("é", 2001), 0, "", ErrPostBodyTooLong},
		{"5 photos", "x", 5, "", ErrTooManyPhotos},
		{"4 photos", "x", 4, "x", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizePostBody(tc.body, tc.photos)
			if !errors.Is(err, tc.err) || got != tc.want {
				t.Fatalf("got (%q,%v) want (%q,%v)", got, err, tc.want, tc.err)
			}
		})
	}
}

func TestNormalizeCommentBody(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
		err  error
	}{
		{"empty", "", "", ErrCommentInvalid},
		{"blank", "   ", "", ErrCommentInvalid},
		{"ok", " hi ", "hi", nil},
		{"1000", strings.Repeat("é", 1000), strings.Repeat("é", 1000), nil},
		{"1001", strings.Repeat("é", 1001), "", ErrCommentInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeCommentBody(tc.body)
			if !errors.Is(err, tc.err) || got != tc.want {
				t.Fatalf("got (%q,%v) want (%q,%v)", got, err, tc.want, tc.err)
			}
		})
	}
}

func TestPhotoExtension(t *testing.T) {
	tests := []struct {
		ct   string
		size int64
		want string
		err  error
	}{
		{"image/jpeg", 1, "jpg", nil},
		{"image/png", 10 << 20, "png", nil},
		{"image/webp", 5, "webp", nil},
		{"image/gif", 1, "", ErrUnsupportedMediaType},
		{"image/jpeg", 10<<20 + 1, "", ErrMediaTooLarge},
		{"image/jpeg", 0, "", ErrMediaTooLarge},
	}
	for _, tc := range tests {
		got, err := PhotoExtension(tc.ct, tc.size)
		if !errors.Is(err, tc.err) || got != tc.want {
			t.Errorf("%s/%d: got (%q,%v) want (%q,%v)", tc.ct, tc.size, got, err, tc.want, tc.err)
		}
	}
}

func TestCursor(t *testing.T) {
	id := "3f2b8c1e-0a4d-4c55-9b7e-1d2e3f405162"
	c := Cursor{At: time.Date(2026, 11, 30, 10, 11, 12, 123456789, time.UTC), ID: id}
	got, err := DecodeCursor(c.Encode())
	if err != nil || !got.At.Equal(c.At) || got.ID != id {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for _, bad := range []string{"", "!!", enc("nopipe"), enc("not-a-time|" + id), enc("2026-11-30T10:00:00Z|not-uuid"), enc("2026-11-30T10:00:00Z|" + id + "|x")} {
		if _, err := DecodeCursor(bad); !errors.Is(err, ErrCursorInvalid) {
			t.Errorf("DecodeCursor(%q) err=%v", bad, err)
		}
	}
}

func TestMediaKeys(t *testing.T) {
	at := time.Date(2026, 11, 30, 23, 30, 0, 0, time.FixedZone("WIB", 7*3600)) // 16:30 UTC
	src, large, thumb := MediaKeys("3fab", at, "jpg")
	if src != "upload/2026/11/3fab.jpg" || large != "photo/2026/11/3fab_1080.webp" || thumb != "photo/2026/11/3fab_320.webp" {
		t.Fatalf("%s %s %s", src, large, thumb)
	}
	// UTC month, not local: 2026-12-01 03:00 WIB == 2026-11-30 20:00 UTC.
	src, _, _ = MediaKeys("a", time.Date(2026, 12, 1, 3, 0, 0, 0, time.FixedZone("WIB", 7*3600)), "png")
	if src != "upload/2026/11/a.png" {
		t.Fatalf("utc month: %s", src)
	}
}

func TestSniffImage(t *testing.T) {
	tests := []struct {
		name string
		head []byte
		ct   string
		ok   bool
	}{
		{"jpeg", []byte{0xFF, 0xD8, 0xFF, 0xE0}, "image/jpeg", true},
		{"png", []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0}, "image/png", true},
		{"webp", []byte("RIFF\x01\x02\x03\x04WEBPVP8 "), "image/webp", true},
		{"riff wav", []byte("RIFF\x01\x02\x03\x04WAVEfmt "), "", false},
		{"html", []byte("<html>"), "", false},
		{"short", []byte{0xFF}, "", false},
		{"nil", nil, "", false},
	}
	for _, tc := range tests {
		ct, ok := SniffImage(tc.head)
		if ct != tc.ct || ok != tc.ok {
			t.Errorf("%s: got (%q,%v)", tc.name, ct, ok)
		}
	}
}

func TestRetryDelay(t *testing.T) {
	tests := []struct {
		attempt int
		d       time.Duration
		ok      bool
	}{
		{0, 0, false}, {1, 30 * time.Second, true}, {2, 2 * time.Minute, true},
		{3, 10 * time.Minute, true}, {4, 0, false}, {9, 0, false},
	}
	for _, tc := range tests {
		d, ok := RetryDelay(tc.attempt)
		if d != tc.d || ok != tc.ok {
			t.Errorf("attempt %d: got (%v,%v)", tc.attempt, d, ok)
		}
	}
}

func TestEditAllowed(t *testing.T) {
	published := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		now    time.Time
		window int
		want   bool
	}{
		{"window disabled, long after", published.Add(400 * 24 * time.Hour), 0, true},
		{"inside window", published.Add(14 * time.Minute), 15, true},
		{"exactly at window end", published.Add(15 * time.Minute), 15, true},
		{"after window", published.Add(15*time.Minute + time.Second), 15, false},
		{"negative window treated as disabled", published.Add(time.Hour), -1, true},
	}
	for _, c := range cases {
		if got := EditAllowed(&published, c.now, c.window); got != c.want {
			t.Errorf("%s: EditAllowed = %v, want %v", c.name, got, c.want)
		}
	}
	if EditAllowed(nil, published, 15) {
		t.Error("unpublished post must not be editable inside a window")
	}
}
