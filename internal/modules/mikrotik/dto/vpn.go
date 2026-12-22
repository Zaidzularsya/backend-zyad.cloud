package dto

import (
	"time"

	"zyad.cloud/internal/modules/mikrotik/domain"
)

// VPNStatusResponse tells the frontend whether VPN onboarding is available.
type VPNStatusResponse struct {
	Enabled bool `json:"enabled"`
}

// CreateVPNRouterRequest creates a router that has no public IP. Protocol and
// Port are optional: the protocol defaults per version, Port is the router API
// port (default 8728).
type CreateVPNRouterRequest struct {
	Name     string `json:"name" binding:"required,max=100"`
	Version  string `json:"version" binding:"required,oneof=v6 v7"`
	Protocol string `json:"protocol" binding:"omitempty,oneof=openvpn wireguard"`
	Port     int    `json:"port" binding:"omitempty,min=1,max=65535"`
}

// RotateVPNScriptRequest asks for a new script (and credentials) for a router.
type RotateVPNScriptRequest struct {
	Version  string `json:"version" binding:"required,oneof=v6 v7"`
	Protocol string `json:"protocol" binding:"omitempty,oneof=openvpn wireguard"`
	Port     int    `json:"port" binding:"omitempty,min=1,max=65535"`
}

// VPNScriptResponse carries the only copy of the onboarding script. It holds
// secrets: responses are sent with Cache-Control: no-store.
type VPNScriptResponse struct {
	Router RouterResponse `json:"router"`
	Script string         `json:"script"`
}

// VPNCleanupScriptResponse carries the secret-free script that removes what
// the onboarding script created.
type VPNCleanupScriptResponse struct {
	Script string `json:"script"`
}

// RouterVPNResponse is the tunnel state of a router. It never names the peer
// or carries a credential.
type RouterVPNResponse struct {
	Protocol        string     `json:"protocol"`
	Connected       bool       `json:"connected"`
	LastSeenAt      *time.Time `json:"last_seen_at,omitempty"`
	LastConnectedAt *time.Time `json:"last_connected_at,omitempty"`
}

func routerVPNFromDomain(v *domain.RouterVPN) *RouterVPNResponse {
	if v == nil {
		return nil
	}
	return &RouterVPNResponse{
		Protocol: string(v.Protocol), Connected: v.Connected, LastSeenAt: v.LastSeenAt, LastConnectedAt: v.LastConnectedAt,
	}
}

// VPNHubPeersResponse is what the hub agent reads; both lists are always arrays.
type VPNHubPeersResponse struct {
	OpenVPN   []VPNHubOpenVPNPeer   `json:"openvpn"`
	WireGuard []VPNHubWireGuardPeer `json:"wireguard"`
}

type VPNHubOpenVPNPeer struct {
	Name           string `json:"name"`
	PasswordSHA256 string `json:"password_sha256"`
	Address        string `json:"address"`
}

type VPNHubWireGuardPeer struct {
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
	Address   string `json:"address"`
}

// VPNHubStatusRequest is the agent report. last_seen_at is optional.
type VPNHubStatusRequest struct {
	Peers []VPNHubPeerStatus `json:"peers"`
}

type VPNHubPeerStatus struct {
	Name       string     `json:"name"`
	Connected  bool       `json:"connected"`
	LastSeenAt *time.Time `json:"last_seen_at"`
}
