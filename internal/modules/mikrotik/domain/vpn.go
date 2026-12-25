package domain

import (
	"net/netip"
	"time"
)

// VPNProtocol is the tunnel protocol a VPN-attached router uses to reach the hub.
type VPNProtocol string

const (
	VPNOpenVPN   VPNProtocol = "openvpn"
	VPNWireGuard VPNProtocol = "wireguard"
)

// RouterVPN describes the tunnel of a router without a public IP. Address is
// the only host the platform may dial for that router.
type RouterVPN struct {
	RouterID       string
	OrganizationID string
	Protocol       VPNProtocol
	Address        netip.Addr
	PeerName       string
	// Connected already accounts for the 60 second freshness window.
	Connected       bool
	LastSeenAt      *time.Time
	LastConnectedAt *time.Time
}
