package mail

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
)

// ErrHostNotAllowed is returned when an SMTP host resolves to a non-public
// address.
var ErrHostNotAllowed = errors.New("mail: host not allowed")

// Mail server hosts can come from users (platform sender transports), so
// connecting to them is an SSRF vector. Only well-known SMTP ports are
// accepted, and the address is checked at connect time so a DNS answer
// cannot point the connection at a private network.
var allowedSMTPPorts = map[int]bool{25: true, 465: true, 587: true, 2525: true}

// AllowedSMTPPort reports whether port is a well-known SMTP port.
func AllowedSMTPPort(port int) bool {
	return allowedSMTPPorts[port]
}

// Ranges that IsGlobalUnicast/IsPrivate do not exclude but are never a valid
// public mail server: CGNAT, "this network", IETF protocol assignments,
// benchmarking, reserved/broadcast, and IPv6 translation prefixes that can wrap
// an IPv4 target (NAT64, 6to4).
var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("2002::/16"),
}

func isPublicAddress(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() {
		return false
	}
	for _, p := range nonPublicPrefixes {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}

// PublicDialControl rejects connections to non-public addresses unless
// allowPrivate is set (local development against a mail catcher).
func PublicDialControl(allowPrivate bool) func(network, address string, conn syscall.RawConn) error {
	return func(_ string, address string, _ syscall.RawConn) error {
		if allowPrivate {
			return nil
		}
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		addr, err := netip.ParseAddr(host)
		if err != nil {
			return fmt.Errorf("%w: %s", ErrHostNotAllowed, host)
		}
		if !isPublicAddress(addr) {
			return ErrHostNotAllowed
		}
		return nil
	}
}
