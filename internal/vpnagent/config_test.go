package vpnagent

import (
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := LoadConfig(env(map[string]string{
		"VPN_API_URL": "https://api.example.test/api/v1/", "VPN_HUB_TOKEN_FILE": "/etc/vpnagent/token",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		APIURL: "https://api.example.test/api/v1/", TokenFile: "/etc/vpnagent/token", StateDir: "/var/lib/zyad-vpn",
		OpenVPNSocket: "/run/zyad-vpn/ovpn.sock", WGInterface: "wg-routers", Interval: 5 * time.Second,
	}
	if cfg != want {
		t.Fatalf("config = %+v, want %+v", cfg, want)
	}
}

func TestLoadConfigRejects(t *testing.T) {
	for name, override := range map[string][2]string{
		"no url":            {"VPN_API_URL", ""},
		"no token file":     {"VPN_HUB_TOKEN_FILE", ""},
		"relative state":    {"VPN_STATE_DIR", "state"},
		"relative socket":   {"VPN_OPENVPN_SOCKET", "ovpn.sock"},
		"interface as flag": {"VPN_WG_INTERFACE", "-x"},
		"interface path":    {"VPN_WG_INTERFACE", "a/b"},
		"interval text":     {"VPN_INTERVAL", "soon"},
		"interval too low":  {"VPN_INTERVAL", "10ms"},
		"interval too high": {"VPN_INTERVAL", "1m"},
	} {
		t.Run(name, func(t *testing.T) {
			m := map[string]string{"VPN_API_URL": "https://api.example.test", "VPN_HUB_TOKEN_FILE": "/t"}
			m[override[0]] = override[1]
			if _, err := LoadConfig(env(m)); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}
