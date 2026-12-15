package app

import "testing"

func TestAbsoluteLogoURL(t *testing.T) {
	cases := []struct{ in, want string }{
		{"/assets/x.png", "https://app.example.test/assets/x.png"},
		{"https://cdn.example.test/l.png", "https://cdn.example.test/l.png"},
		{"  ", ""},
		{"", ""},
		{"javascript:alert(1)", ""},
		{"data:image/png;base64,AAAA", ""},
		{"//evil.test/x.png", ""},
		{`https://cdn.example.test/a"onerror="x`, ""},
		{"https://cdn.example.test/a b.png", ""},
		{"/assets/a\x00b.png", ""},
	}
	for _, c := range cases {
		got := absoluteLogoURL(c.in, "https://app.example.test/")
		switch {
		case c.want == "" && got != nil:
			t.Fatalf("%q = %q, want nil", c.in, *got)
		case c.want != "" && (got == nil || *got != c.want):
			t.Fatalf("%q = %v, want %q", c.in, got, c.want)
		}
	}
}
