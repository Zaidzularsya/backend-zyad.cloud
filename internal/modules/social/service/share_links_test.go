package service

import (
	"context"
	"errors"
	"testing"
)

type fakeCoder struct {
	code  string
	err   error
	calls int
}

func (f *fakeCoder) EnsureCode(context.Context, string) (string, error) {
	f.calls++
	return f.code, f.err
}

func TestShareLinksURLs(t *testing.T) {
	s := NewShareLinks("https://zyad.online/", &fakeCoder{}, nil)
	if got := s.PostURL("p1", "ABCD2345"); got != "https://zyad.online/p/p1?ref=ABCD2345" {
		t.Fatalf("PostURL = %q", got)
	}
	if got := s.PostURL("p1", ""); got != "https://zyad.online/p/p1" {
		t.Fatalf("PostURL no ref = %q", got)
	}
	if got := s.ProfileURL("budi", "X"); got != "https://zyad.online/u/budi?ref=X" {
		t.Fatalf("ProfileURL = %q", got)
	}
	if got := s.ProfileURL("", "X"); got != "" {
		t.Fatalf("ProfileURL empty username = %q", got)
	}
	if got := s.PageURL("toko-a", ""); got != "https://zyad.online/t/toko-a" {
		t.Fatalf("PageURL = %q", got)
	}
}

func TestShareLinksRef(t *testing.T) {
	ok := NewShareLinks("https://zyad.online", &fakeCoder{code: "ABCD2345"}, nil)
	if got := ok.Ref(context.Background(), "u1"); got != "ABCD2345" {
		t.Fatalf("Ref = %q", got)
	}
	bad := NewShareLinks("https://zyad.online", &fakeCoder{err: errors.New("db down")}, nil)
	if got := bad.Ref(context.Background(), "u1"); got != "" {
		t.Fatalf("Ref on error = %q", got)
	}
	var nilLinks *ShareLinks
	if got := nilLinks.Ref(context.Background(), "u1"); got != "" {
		t.Fatalf("nil Ref = %q", got)
	}
}
