package mail

import (
	"errors"
	"net/netip"
	"testing"
)

func TestPublicDialControlRejectsPrivate(t *testing.T) {
	for _, addr := range []string{"10.0.0.1:465", "127.0.0.1:465", "100.64.0.1:465"} {
		if err := PublicDialControl(false)("tcp", addr, nil); !errors.Is(err, ErrHostNotAllowed) {
			t.Fatalf("%s: err = %v, want ErrHostNotAllowed", addr, err)
		}
		if err := PublicDialControl(true)("tcp", addr, nil); err != nil {
			t.Fatalf("%s allowPrivate: err = %v", addr, err)
		}
	}
	if err := PublicDialControl(false)("tcp", "8.8.8.8:465", nil); err != nil {
		t.Fatalf("public rejected: %v", err)
	}
}

func TestAllowedSMTPPort(t *testing.T) {
	for _, p := range []int{25, 465, 587, 2525} {
		if !AllowedSMTPPort(p) {
			t.Fatalf("port %d should be allowed", p)
		}
	}
	for _, p := range []int{0, 22, 143, 3306} {
		if AllowedSMTPPort(p) {
			t.Fatalf("port %d should be rejected", p)
		}
	}
}

func TestIsPublicAddressDeniesSpecialRanges(t *testing.T) {
	for _, s := range []string{
		"0.0.0.0", "0.1.2.3", "192.0.0.5", "198.18.0.1", "198.19.255.255",
		"240.0.0.1", "255.255.255.255", "64:ff9b::808:808", "2002:808:808::1",
	} {
		if isPublicAddress(netip.MustParseAddr(s)) {
			t.Errorf("%s must not be public", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"} {
		if !isPublicAddress(netip.MustParseAddr(s)) {
			t.Errorf("%s must be public", s)
		}
	}
}
