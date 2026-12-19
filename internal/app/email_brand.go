package app

import (
	"strings"

	"zyad.cloud/internal/config"
	notificationtemplate "zyad.cloud/internal/core/notification/template"
)

// EmailBrandFromConfig builds the brand shown in system email layouts.
// Without FrontendURL the logo and privacy link are omitted, since they
// must be absolute URLs.
func EmailBrandFromConfig(cfg config.Config) notificationtemplate.EmailBrand {
	brand := notificationtemplate.EmailBrand{
		AppName:     strings.TrimSpace(cfg.App.Name),
		CompanyName: "PT Zyad Technovation Indonesia",
	}
	if brand.AppName == "" {
		brand.AppName = "Zyad Cloud"
	}
	if base := strings.TrimRight(strings.TrimSpace(cfg.App.FrontendURL), "/"); base != "" {
		brand.LogoURL = base + "/branding/zyad-logo-email.png"
		brand.PrivacyURL = base + "/legal/privacy"
	}
	return brand
}
