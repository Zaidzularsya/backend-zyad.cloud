package service

import (
	"errors"
	"fmt"
	"os"
)

// LoadVPNCA reads the OpenVPN CA certificate the onboarding script embeds and
// checks that it is exactly one PEM certificate. Errors name the env variable,
// never the file content.
func LoadVPNCA(path string) (string, error) {
	const env = "MIKROTIK_VPN_OPENVPN_CA_FILE"
	if path == "" {
		return "", fmt.Errorf("%s is required", env)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("%s: cannot read the file", env)
	}
	if _, err := escapeVPNCA(string(data)); err != nil {
		return "", errors.New(env + ": the file must hold exactly one PEM certificate")
	}
	return string(data), nil
}
