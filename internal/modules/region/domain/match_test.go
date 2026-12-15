package domain

import "testing"

func TestEditDistance(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"cikarang utara", "cikarang utra", 1},
		{"", "abc", 3},
		{"abc", "", 3},
		{"same", "same", 0},
		{"kitten", "sitting", 3},
		{"çikarang", "cikarang", 1},
		{"日本語", "日本", 1},
	}
	for _, c := range cases {
		if got := EditDistance(c.a, c.b); got != c.want {
			t.Errorf("EditDistance(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}
