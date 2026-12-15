package sharepage

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncate(t *testing.T) {
	if got := Truncate("halo", 100); got != "halo" {
		t.Fatalf("got %q", got)
	}
	long := strings.Repeat("😀", 150)
	got := Truncate(long, 100)
	if !utf8.ValidString(got) {
		t.Fatal("invalid utf-8")
	}
	if utf8.RuneCountInString(got) != 101 || !strings.HasSuffix(got, "…") {
		t.Fatalf("rune count %d", utf8.RuneCountInString(got))
	}
	if Truncate(strings.Repeat("a", 100), 100) != strings.Repeat("a", 100) {
		t.Fatal("exact length must not be truncated")
	}
}

func TestNormalizeChannel(t *testing.T) {
	cases := map[string]string{"WA": "wa", " ig ": "ig", "fb": "fb", "x": "x", "copy": "copy", "tiktok": "other", "": "", "   ": ""}
	for in, want := range cases {
		if got := NormalizeChannel(in); got != want {
			t.Errorf("NormalizeChannel(%q)=%q want %q", in, got, want)
		}
	}
}
