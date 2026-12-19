package app

import (
	"testing"

	"zyad.cloud/internal/config"
)

func TestEmailBrandFromConfig(t *testing.T) {
	cfg := config.Config{App: config.AppConfig{Name: "Zyad Test", FrontendURL: "https://app.example.test/"}}
	b := EmailBrandFromConfig(cfg)
	if b.AppName != "Zyad Test" || b.CompanyName != "PT Zyad Technovation Indonesia" {
		t.Fatalf("brand = %+v", b)
	}
	if b.LogoURL != "https://app.example.test/branding/zyad-logo-email.png" {
		t.Fatalf("LogoURL = %q", b.LogoURL)
	}
	if b.PrivacyURL != "https://app.example.test/legal/privacy" {
		t.Fatalf("PrivacyURL = %q", b.PrivacyURL)
	}

	b = EmailBrandFromConfig(config.Config{})
	if b.AppName != "Zyad Cloud" || b.LogoURL != "" || b.PrivacyURL != "" {
		t.Fatalf("empty brand = %+v", b)
	}
}
