// Package vpnagent keeps the VPN hub (OpenVPN and WireGuard) equal to the peer
// list served by the API, and reports which peers are connected. The API
// database is the source of truth; the agent only holds what it last applied.
package vpnagent

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	defaultStateDir      = "/var/lib/zyad-vpn"
	defaultOpenVPNSocket = "/run/zyad-vpn/ovpn.sock"
	defaultWGInterface   = "wg-routers"
	defaultInterval      = 5 * time.Second

	// The API treats a report older than 60 s as disconnected, so the interval
	// must leave room for a few missed cycles.
	minInterval = time.Second
	maxInterval = 20 * time.Second
)

var interfacePattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,14}$`)

// Config is the environment of `vpnagent run`.
type Config struct {
	APIURL        string // API base including its prefix, e.g. https://api.example.test/api/v1
	TokenFile     string
	StateDir      string
	OpenVPNSocket string
	WGInterface   string
	Interval      time.Duration
}

func LoadConfig(getenv func(string) string) (Config, error) {
	get := func(key, fallback string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return fallback
	}
	cfg := Config{
		APIURL:        get("VPN_API_URL", ""),
		TokenFile:     get("VPN_HUB_TOKEN_FILE", ""),
		StateDir:      StateDir(getenv),
		OpenVPNSocket: get("VPN_OPENVPN_SOCKET", defaultOpenVPNSocket),
		WGInterface:   get("VPN_WG_INTERFACE", defaultWGInterface),
	}
	if cfg.APIURL == "" {
		return Config{}, errors.New("VPN_API_URL is required")
	}
	if cfg.TokenFile == "" {
		return Config{}, errors.New("VPN_HUB_TOKEN_FILE is required")
	}
	if !filepath.IsAbs(cfg.StateDir) || !filepath.IsAbs(cfg.OpenVPNSocket) {
		return Config{}, errors.New("VPN_STATE_DIR and VPN_OPENVPN_SOCKET must be absolute paths")
	}
	if !interfacePattern.MatchString(cfg.WGInterface) {
		return Config{}, errors.New("VPN_WG_INTERFACE is not a valid interface name")
	}
	interval, err := time.ParseDuration(get("VPN_INTERVAL", defaultInterval.String()))
	if err != nil || interval < minInterval || interval > maxInterval {
		return Config{}, fmt.Errorf("VPN_INTERVAL must be a duration from %s to %s", minInterval, maxInterval)
	}
	cfg.Interval = interval
	return cfg, nil
}

// StateDir is the only setting `vpnagent auth` needs.
func StateDir(getenv func(string) string) string {
	if v := strings.TrimSpace(getenv("VPN_STATE_DIR")); v != "" {
		return v
	}
	return defaultStateDir
}
