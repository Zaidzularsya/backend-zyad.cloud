package config

import (
	"fmt"
	"strings"
)

const minVPNHubTokenLength = 32

// MikrotikVPNConfig configures the hub that lets routers without a public IP
// reach the platform through a tunnel.
type MikrotikVPNConfig struct {
	Enabled         bool   // MIKROTIK_VPN_ENABLED
	Endpoint        string // MIKROTIK_VPN_ENDPOINT
	OpenVPNPort     int    // MIKROTIK_VPN_OPENVPN_PORT, default 1194
	OpenVPNCAFile   string // MIKROTIK_VPN_OPENVPN_CA_FILE
	WireGuardPort   int    // MIKROTIK_VPN_WIREGUARD_PORT, default 51820
	WireGuardPubKey string // MIKROTIK_VPN_WIREGUARD_PUBLIC_KEY
	HubToken        string // MIKROTIK_VPN_HUB_TOKEN, at least 32 characters
}

// Validate returns nil when the feature is disabled. Errors name the env
// variables only; the token value is never included.
func (c MikrotikVPNConfig) Validate() error {
	if !c.Enabled {
		return nil
	}
	var problems []string
	if c.Endpoint == "" {
		problems = append(problems, "MIKROTIK_VPN_ENDPOINT is required")
	}
	if c.OpenVPNCAFile == "" {
		problems = append(problems, "MIKROTIK_VPN_OPENVPN_CA_FILE is required")
	}
	if c.WireGuardPubKey == "" {
		problems = append(problems, "MIKROTIK_VPN_WIREGUARD_PUBLIC_KEY is required")
	}
	if c.HubToken == "" {
		problems = append(problems, "MIKROTIK_VPN_HUB_TOKEN is required")
	} else if len(c.HubToken) < minVPNHubTokenLength {
		problems = append(problems, fmt.Sprintf("MIKROTIK_VPN_HUB_TOKEN must be at least %d characters", minVPNHubTokenLength))
	}
	if len(problems) > 0 {
		return fmt.Errorf("mikrotik vpn config: %s", strings.Join(problems, "; "))
	}
	return nil
}
