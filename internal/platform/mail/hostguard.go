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

var carrierGradeNAT = netip.MustParsePrefix("100.64.0.0/10")

func isPublicAddress(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsGlobalUnicast() &&
		!addr.IsPrivate() &&
		!addr.IsLoopback() &&
		!addr.IsLinkLocalUnicast() &&
		!carrierGradeNAT.Contains(addr)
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
