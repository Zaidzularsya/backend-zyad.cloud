package app

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/inbox"
	"zyad.cloud/internal/modules/messaging"
	"zyad.cloud/internal/modules/region"
	"zyad.cloud/internal/modules/social"
	"zyad.cloud/internal/platform/storage"

	"github.com/gin-gonic/gin"
)

func newRouter(deps Dependencies) (*gin.Engine, error) {
	if deps.Config.App.Env == "production" {
		gin.SetMode(gin.ReleaseMode)
	}

	router := gin.New()
	if err := router.SetTrustedProxies(deps.Config.MultiTenant.TrustedProxyCIDRs); err != nil {
		return nil, err
	}
	router.Use(
		middleware.CORSWithOptions(middleware.CORSOptions{
			PlatformPrimaryDomain: deps.Config.MultiTenant.PlatformPrimaryDomain,
			FrontendURL:           deps.Config.App.FrontendURL,
			AllowLocalhost:        deps.Config.App.Env != "production",
		}),
		middleware.RequestID(),
		middleware.Recovery(deps.Logger),
		middleware.AccessLogger(),
	)

	router.GET("/healthz", func(c *gin.Context) {
		payload := gin.H{
			"status":    "ok",
			"service":   deps.Config.App.Name,
			"version":   deps.Config.App.Version,
			"timestamp": time.Now().UTC().Format(time.RFC3339),
		}

		if deps.DB != nil {
			if err := deps.DB.Ping(c.Request.Context()); err == nil {
				payload["database"] = "up"
			} else {
				payload["database"] = "down"
			}
		}

		if deps.Redis != nil {
			if err := deps.Redis.Ping(c.Request.Context()).Err(); err == nil {
				payload["redis"] = "up"
			} else {
				payload["redis"] = "down"
			}
		}

		corehttp.OK(c, "healthy", payload)
	})

	router.GET("/readyz", func(c *gin.Context) {
		corehttp.OK(c, "ready", gin.H{"ready": true})
	})

	// Media publik (logo/gambar landing) dilayani tanpa auth; provider hanya
	// me-resolve object berkelas public dan menolak path traversal.
	if deps.MediaStorage != nil {
		router.GET("/public/media/*objectKey", func(c *gin.Context) {
			objectKey := strings.TrimPrefix(c.Param("objectKey"), "/")
			body, contentType, err := deps.MediaStorage.OpenPublic(c.Request.Context(), objectKey)
			if err != nil {
				if !errors.Is(err, storage.ErrObjectNotFound) &&
					!errors.Is(err, storage.ErrInvalidTenantObject) {
					deps.Logger.Error("serve public media failed", "object_key", objectKey, "error", err)
				}
				c.Status(http.StatusNotFound)
				return
			}
			defer body.Close()
			c.Header("Cache-Control", "public, max-age=3600")
			// Upload tenant bisa berisi tipe apa saja; cegah browser menebak tipe (MIME sniffing).
			c.Header("X-Content-Type-Options", "nosniff")
			if contentType != "" {
				c.Header("Content-Type", contentType)
			}
			c.Status(http.StatusOK)
			if _, err := io.Copy(c.Writer, body); err != nil {
				deps.Logger.Error("stream public media failed", "object_key", objectKey, "error", err)
			}
		})
	}

	api := router.Group("/api/v1")
	api.GET("/meta", func(c *gin.Context) {
		corehttp.OK(c, "meta", gin.H{
			"name":    deps.Config.App.Name,
			"version": deps.Config.App.Version,
			"env":     deps.Config.App.Env,
		})
	})

	if deps.UserAuthHandler != nil {
		deps.UserAuthHandler.RegisterRoutes(api)
	}
	if deps.CatalogPublicListingHandler != nil {
		deps.CatalogPublicListingHandler.RegisterRoutes(api)
	}
	if deps.TalentHandler != nil {
		deps.TalentHandler.RegisterPublicRoutes(api)
	}
	// DOKU payment notifications authenticate via HMAC signature headers, so
	// the route lives outside both the JWT-protected and tenant-resolved
	// groups.
	if deps.DokuWebhookHandler != nil {
		deps.DokuWebhookHandler.RegisterRoutes(api)
	}
	if deps.DomainRegistrarHandler != nil {
		deps.DomainRegistrarHandler.RegisterWebhookRoutes(api)
	}
	// WAHA webhooks authenticate via X-Webhook-Hmac; same placement as DOKU.
	if deps.WhatsAppWebhookHandler != nil {
		deps.WhatsAppWebhookHandler.RegisterRoutes(api)
	}

	// The VPN hub agent authenticates with a shared token (not JWT/tenant host).
	if deps.MikrotikVPNHubHandler != nil {
		deps.MikrotikVPNHubHandler.RegisterRoutes(api)
	}

	// Internal Caddy On-Demand TLS ask endpoint (loopback-only + optional token).
	if deps.OrganizationDomainTLSHandler != nil {
		deps.OrganizationDomainTLSHandler.RegisterRoutes(api)
	}

	// Link penawaran publik: akses lewat token (bukan JWT/tenant host), dengan
	// rate limit per IP dan per token. Detail di handler.
	if deps.CRMPublicQuotationHandler != nil {
		deps.CRMPublicQuotationHandler.RegisterRoutes(api)
	}
	if deps.ReceivablePublicInvoiceHandler != nil {
		deps.ReceivablePublicInvoiceHandler.RegisterRoutes(api)
	}

	protected := api.Group("")
	protected.Use(
		middleware.Authenticate(deps.Authenticator),
		middleware.ResolveAuthenticatedOrganization(deps.OrganizationResolver),
	)
	if deps.UserAuthHandler != nil {
		deps.UserAuthHandler.RegisterProtectedRoutes(protected)
	}
	if deps.UserHandler != nil {
		deps.UserHandler.RegisterRoutes(protected)
	}
	if deps.OrganizationSwitchHandler != nil {
		deps.OrganizationSwitchHandler.RegisterRoutes(protected)
	}
	if deps.OrganizationOnboardingHandler != nil {
		deps.OrganizationOnboardingHandler.RegisterRoutes(protected)
	}
	if deps.OrganizationPlatformHandler != nil {
		deps.OrganizationPlatformHandler.RegisterRoutes(protected)
	}
	if deps.OrganizationDomainHandler != nil {
		deps.OrganizationDomainHandler.RegisterRoutes(protected)
	}
	if deps.DomainRegistrarHandler != nil {
		deps.DomainRegistrarHandler.RegisterTenantRoutes(protected)
		deps.DomainRegistrarHandler.RegisterPlatformRoutes(protected)
	}
	if deps.TalentHandler != nil {
		deps.TalentHandler.RegisterMeRoutes(protected)
		deps.TalentHandler.RegisterPlatformRoutes(protected)
	}
	if deps.OrganizationEntitlementHandler != nil {
		deps.OrganizationEntitlementHandler.RegisterRoutes(protected)
	}
	if deps.OrganizationImpersonationHandler != nil {
		deps.OrganizationImpersonationHandler.RegisterRoutes(protected)
	}
	if deps.OrganizationSelfHandler != nil {
		deps.OrganizationSelfHandler.RegisterRoutes(protected)
	}
	if deps.PermissionHandler != nil {
		deps.PermissionHandler.RegisterRoutes(protected)
	}
	if deps.PlatformProductHandler != nil {
		deps.PlatformProductHandler.RegisterRoutes(protected)
	}
	if deps.CRMSelfServeHandler != nil {
		deps.CRMSelfServeHandler.RegisterRoutes(protected)
	}
	// Social: public referral endpoints on the plain api group (no auth, no tenant host);
	// /social/me/* on protected without tenant middleware (data is keyed by user).
	social.RegisterRoutes(api, protected, deps.SocialHandlers)
	// Direct messages: keyed by user like /social/me/*, no tenant middleware.
	messaging.RegisterRoutes(protected, deps.MessagingHandlers)
	// Notification inbox: keyed by user, no tenant middleware.
	inbox.RegisterRoutes(protected, deps.InboxHandlers)
	// Share pages: server-rendered /p /u /t /r on the engine root (path exactly as
	// in the browser), no auth, no tenant host. Nil when SOCIAL_FEED_ENABLED=false.
	if h := deps.SocialHandlers.SharePage; h != nil {
		h.RegisterRoutes(router)
	}
	// Moderation: super admin, no tenant context, global platform.social.moderate gate.
	if deps.SocialHandlers.Moderation != nil {
		deps.SocialHandlers.Moderation.RegisterRoutes(protected, deps.PermissionChecker)
	}
	// Regions: public reference data (browse/search/resolve) on the plain api group.
	region.RegisterRoutes(api, deps.RegionHandlers)
	if deps.NotificationTemplateHandler != nil {
		deps.NotificationTemplateHandler.RegisterRoutes(protected)
	}
	if deps.NotificationVariableHandler != nil {
		deps.NotificationVariableHandler.RegisterRoutes(protected)
	}
	if deps.NotificationLogHandler != nil {
		deps.NotificationLogHandler.RegisterRoutes(protected)
	}
	if deps.NotificationPreferenceHandler != nil {
		deps.NotificationPreferenceHandler.RegisterRoutes(protected)
	}
	if deps.NotificationHandler != nil {
		deps.NotificationHandler.RegisterInternalRoutes(protected)
	}
	// Landing Page API (Admin)
	// Routes are registered directly here per-handler rather than through a
	// module.go/routes.go indirection — the landing module intentionally has
	// no such wrapper; don't recreate one.
	if deps.LandingAdminPageHandler != nil {
		deps.LandingAdminPageHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	// POST /app/landing/pages/:id/activation-invoice (reseller). Entitlements
	// landing.enabled + landing.page_activation are enforced by the service.
	if deps.LandingActivationHandler != nil {
		deps.LandingActivationHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	// GET /app/landing/activations + POST /app/landing/activations/:id/renew (dashboard invoice reseller).
	if deps.LandingActivationInvoicesHandler != nil {
		deps.LandingActivationInvoicesHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.LandingAdminSectionHandler != nil {
		deps.LandingAdminSectionHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.LandingAdminDocumentHandler != nil {
		deps.LandingAdminDocumentHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.LandingAdminPageTemplateHandler != nil {
		deps.LandingAdminPageTemplateHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.LandingAdminBrandingHandler != nil {
		deps.LandingAdminBrandingHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.LandingAdminDomainHandler != nil {
		deps.LandingAdminDomainHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.LandingAdminFormHandler != nil {
		deps.LandingAdminFormHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.LandingAdminSubmissionHandler != nil {
		deps.LandingAdminSubmissionHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.LandingAdminCTAHandler != nil {
		deps.LandingAdminCTAHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.LandingAdminTemplateHandler != nil {
		deps.LandingAdminTemplateHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.LandingAdminMediaHandler != nil {
		deps.LandingAdminMediaHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.LandingAdminNavigationHandler != nil {
		deps.LandingAdminNavigationHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.LandingAdminPricingHandler != nil {
		deps.LandingAdminPricingHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.LandingAdminRevisionHandler != nil {
		deps.LandingAdminRevisionHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.LandingAdminScheduleHandler != nil {
		deps.LandingAdminScheduleHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.AdminAssetHandler != nil {
		deps.AdminAssetHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	// Ledger penyelesaian: permukaan platform (settlement.manage) dan baca-saja org sendiri
	// (settlement.read); middleware tenant/izin dipasang di dalam RegisterXRoutes.
	if deps.ReceivableSettlementHandler != nil {
		deps.ReceivableSettlementHandler.RegisterPlatformRoutes(protected, deps.PermissionChecker)
		deps.ReceivableSettlementHandler.RegisterOwnRoutes(protected, deps.PermissionChecker)
	}
	// Rekening pencairan (owner mengajukan, super admin memverifikasi) berbagi prefix dengan ledger di atas.
	if deps.ReceivablePayoutHandler != nil {
		deps.ReceivablePayoutHandler.RegisterPlatformRoutes(protected, deps.PermissionChecker)
		deps.ReceivablePayoutHandler.RegisterOwnRoutes(protected, deps.PermissionChecker)
	}
	if deps.PlatformAssetHandler != nil {
		deps.PlatformAssetHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.LandingAdminIntegrationHandler != nil {
		deps.LandingAdminIntegrationHandler.RegisterRoutes(protected, deps.PermissionChecker)
	}
	if deps.PlatformFinanceCoAHandler != nil {
		deps.PlatformFinanceCoAHandler.RegisterRoutes(protected)
	}
	if deps.PlatformFinanceJournalHandler != nil {
		deps.PlatformFinanceJournalHandler.RegisterRoutes(protected)
	}
	if deps.PlatformFinanceReportHandler != nil {
		deps.PlatformFinanceReportHandler.RegisterRoutes(protected)
	}
	if deps.PlatformFinanceCashBankHandler != nil {
		deps.PlatformFinanceCashBankHandler.RegisterRoutes(protected)
	}
	if deps.PlatformFinanceARAPHandler != nil {
		deps.PlatformFinanceARAPHandler.RegisterRoutes(protected)
	}
	if deps.PlatformFinanceFixedAssetHandler != nil {
		deps.PlatformFinanceFixedAssetHandler.RegisterRoutes(protected)
	}
	if deps.PlatformMailHandler != nil {
		deps.PlatformMailHandler.RegisterRoutes(protected)
	}
	if deps.PlatformFinanceTaxHandler != nil {
		deps.PlatformFinanceTaxHandler.RegisterRoutes(protected)
	}

	// CRM API. Gated behind a single root group carrying
	// RequireCustomerOrPlatformTenant (both tenant orgs and the platform's
	// own organization are allowed in — the platform uses the same CRM to
	// track its own sales/leads to prospective tenants) and
	// RequireEntitlement("crm.enabled") (bypassed entirely for the platform
	// organization, see EntitlementGuard.RequireFeature — platform
	// never subscribes to a plan). Access within CRM is differentiated by
	// permission grants, not organization type — see migration
	// 000119_seed_crm_super_admin_permissions and
	// docs/reference-crm.md "Tenant Boundary" and "Security Baseline".
	crmGroup := protected.Group("/app/crm")
	crmGroup.Use(
		middleware.RequireActiveTenant(),
		middleware.RequireCustomerOrPlatformTenant(),
		middleware.RequireEntitlement(deps.CRMEntitlementChecker, "crm.enabled"),
	)
	if deps.CRMCompanyHandler != nil {
		deps.CRMCompanyHandler.RegisterRoutes(crmGroup, deps.PermissionChecker)
	}
	if deps.CRMContactHandler != nil {
		deps.CRMContactHandler.RegisterRoutes(crmGroup, deps.PermissionChecker)
	}
	if deps.CRMLeadHandler != nil {
		deps.CRMLeadHandler.RegisterRoutes(crmGroup, deps.PermissionChecker)
	}
	if deps.CRMLeadAttachmentHandler != nil {
		deps.CRMLeadAttachmentHandler.RegisterRoutes(crmGroup, deps.PermissionChecker)
	}
	if deps.CRMContactAttachmentHandler != nil {
		deps.CRMContactAttachmentHandler.RegisterRoutes(crmGroup, deps.PermissionChecker)
	}
	if deps.CRMSettingsHandler != nil {
		deps.CRMSettingsHandler.RegisterRoutes(crmGroup, deps.PermissionChecker)
	}
	if deps.CRMLeadDashboardHandler != nil {
		deps.CRMLeadDashboardHandler.RegisterRoutes(crmGroup, deps.PermissionChecker)
	}
	if deps.CRMMemberHandler != nil {
		deps.CRMMemberHandler.RegisterRoutes(crmGroup, deps.PermissionChecker)
	}
	if deps.CRMPipelineHandler != nil {
		deps.CRMPipelineHandler.RegisterRoutes(crmGroup, deps.PermissionChecker)
	}
	if deps.CRMDealHandler != nil {
		deps.CRMDealHandler.RegisterRoutes(crmGroup, deps.PermissionChecker)
	}
	if deps.CRMActivityHandler != nil {
		deps.CRMActivityHandler.RegisterRoutes(crmGroup, deps.PermissionChecker)
	}
	if deps.CRMQuotationHandler != nil {
		deps.CRMQuotationHandler.RegisterRoutes(crmGroup, deps.PermissionChecker)
	}
	if deps.CRMSalesOrderHandler != nil {
		deps.CRMSalesOrderHandler.RegisterRoutes(crmGroup, deps.PermissionChecker)
	}
	if deps.CRMDealOrdersHandler != nil {
		deps.CRMDealOrdersHandler.RegisterRoutes(crmGroup, deps.PermissionChecker)
	}
	if deps.CRMIntegrationHandler != nil {
		deps.CRMIntegrationHandler.RegisterRoutes(crmGroup, deps.PermissionChecker)
	}

	// Receivable: penagihan tenant ke pelanggannya. Aturan tenant sama dengan CRM (tenant customer atau
	// organisasi platform), digerbang receivable.enabled (organisasi platform bypass lewat checker).
	if deps.ReceivableInvoiceHandler != nil {
		receivableGroup := protected.Group("/app/receivable")
		receivableGroup.Use(
			middleware.RequireActiveTenant(),
			middleware.RequireCustomerOrPlatformTenant(),
			middleware.RequireEntitlement(deps.CRMEntitlementChecker, "receivable.enabled"),
		)
		deps.ReceivableAccountHandler.RegisterRoutes(receivableGroup, deps.PermissionChecker)
		deps.ReceivableInvoiceHandler.RegisterRoutes(receivableGroup, deps.PermissionChecker)
		deps.ReceivablePaymentHandler.RegisterRoutes(receivableGroup, deps.PermissionChecker)
		deps.ReceivableSettingsHandler.RegisterRoutes(receivableGroup, deps.PermissionChecker)
		if deps.ReceivableContractHandler != nil {
			deps.ReceivableContractHandler.RegisterRoutes(receivableGroup, deps.PermissionChecker)
		}
		if deps.ReceivableOverviewHandler != nil {
			deps.ReceivableOverviewHandler.RegisterRoutes(receivableGroup, deps.PermissionChecker)
		}
		if deps.ReceivableArrearsHandler != nil {
			deps.ReceivableArrearsHandler.RegisterRoutes(receivableGroup, deps.PermissionChecker)
		}
	}

	// Social tenant settings: same tenant rules as CRM, no entitlement (the
	// opt-out must stay reachable for every tenant whose contacts can be claimed).
	if deps.SocialHandlers.Tenant != nil {
		socialGroup := protected.Group("/app/social")
		socialGroup.Use(
			middleware.RequireActiveTenant(),
			middleware.RequireCustomerOrPlatformTenant(),
		)
		deps.SocialHandlers.Tenant.RegisterRoutes(socialGroup, deps.PermissionChecker)
		if deps.SocialHandlers.PageTenant != nil {
			deps.SocialHandlers.PageTenant.RegisterRoutes(socialGroup, deps.PermissionChecker)
		}
		if deps.SocialHandlers.PageComment != nil {
			deps.SocialHandlers.PageComment.RegisterRoutes(socialGroup, deps.PermissionChecker)
		}
		if deps.SocialHandlers.PagePost != nil {
			deps.SocialHandlers.PagePost.RegisterRoutes(socialGroup, deps.PermissionChecker)
		}
	}

	// Service areas (Area Layanan): same tenant rules as social settings, no entitlement gate
	// (the cap is enforced by the service). Reading is open to every tenant member.
	if deps.RegionHandlers.Tenant != nil {
		serviceAreaGroup := protected.Group("/app/service-areas")
		serviceAreaGroup.Use(
			middleware.RequireActiveTenant(),
			middleware.RequireCustomerOrPlatformTenant(),
		)
		deps.RegionHandlers.Tenant.RegisterRoutes(serviceAreaGroup, deps.PermissionChecker)
	}
	if deps.RegionHandlers.Platform != nil {
		deps.RegionHandlers.Platform.RegisterRoutes(protected, deps.PermissionChecker)
	}

	registerMikrotikRoutes(protected, deps)

	// Katalog produk tenant (dipakai quotation CRM dan invoice receivable). Aturan tenant sama
	// dengan CRM; entitlement cukup salah satu dari crm.enabled / receivable.enabled.
	if deps.CatalogProductHandler != nil {
		catalogGroup := protected.Group("/app/catalog")
		catalogGroup.Use(
			middleware.RequireActiveTenant(),
			middleware.RequireCustomerOrPlatformTenant(),
			middleware.RequireAnyEntitlement(deps.CRMEntitlementChecker, "crm.enabled", "receivable.enabled"),
		)
		deps.CatalogProductHandler.RegisterRoutes(catalogGroup, deps.PermissionChecker)
		deps.CatalogCategoryHandler.RegisterRoutes(catalogGroup, deps.PermissionChecker)
		deps.CatalogFeatureHandler.RegisterRoutes(catalogGroup, deps.PermissionChecker)
		if deps.CatalogPackageHandler != nil {
			deps.CatalogPackageHandler.RegisterRoutes(catalogGroup, deps.PermissionChecker)
		}
		if deps.CatalogPublicListingHandler != nil {
			deps.CatalogPublicListingHandler.RegisterAppRoutes(catalogGroup, deps.PermissionChecker)
		}
	}

	// Email: each user's own mailboxes (CRM and receivable). Same tenant rules as CRM.
	if deps.MailboxHandler != nil {
		emailMiddleware := []gin.HandlerFunc{
			middleware.RequireActiveTenant(),
			middleware.RequireCustomerOrPlatformTenant(),
			middleware.RequireAnyEntitlement(deps.CRMEntitlementChecker, "crm.enabled", "receivable.enabled"),
		}
		mailboxGroup := protected.Group("/app/mailboxes", emailMiddleware...)
		emailGroup := protected.Group("/app/emails", emailMiddleware...)
		deps.MailboxHandler.RegisterRoutes(mailboxGroup, emailGroup, deps.PermissionChecker)
	}

	// WhatsApp channel (WAHA). Same tenant rules as CRM: customer or platform
	// organizations, gated by whatsapp.enabled (platform bypasses entitlement).
	// The WAHA webhook receiver is public and registered separately.
	whatsappGroup := protected.Group("/app/whatsapp")
	whatsappGroup.Use(
		middleware.RequireActiveTenant(),
		middleware.RequireCustomerOrPlatformTenant(),
		middleware.RequireEntitlement(deps.WhatsAppEntitlementChecker, "whatsapp.enabled"),
	)
	if deps.WhatsAppSessionHandler != nil {
		deps.WhatsAppSessionHandler.RegisterRoutes(whatsappGroup, deps.PermissionChecker)
	}
	if deps.WhatsAppConversationHandler != nil {
		deps.WhatsAppConversationHandler.RegisterRoutes(whatsappGroup, deps.PermissionChecker)
	}

	publicTenantMiddleware, err := middleware.ResolvePublicOrganization(
		deps.PublicHostResolver,
		middleware.PublicHostOptions{
			TrustForwardedHost: deps.Config.MultiTenant.TrustForwardedHost,
			TrustedProxyCIDRs:  deps.Config.MultiTenant.TrustedProxyCIDRs,
		},
	)
	if err != nil {
		return nil, err
	}
	publicModules := api.Group("")
	publicModules.Use(
		publicTenantMiddleware,
		middleware.RequireActiveTenant(),
	)
	if deps.PublicLandingHandler != nil {
		deps.PublicLandingHandler.RegisterRoutes(publicModules)
	}
	if deps.PublicSEOHandler != nil {
		seoRoot := router.Group("")
		seoRoot.Use(
			publicTenantMiddleware,
			middleware.RequireActiveTenant(),
		)
		deps.PublicSEOHandler.RegisterRoutes(seoRoot)
	}
	if deps.CatalogPublicListingHandler != nil {
		// Listing produk tenant: tenant dari host (sama dengan /public/landing/*).
		deps.CatalogPublicListingHandler.RegisterTenantRoutes(publicModules)
	}
	if deps.CRMTenantCheckoutHandler != nil {
		// Checkout publik tenant: tenant dari host (organization_id klien diabaikan), rate limit per IP & tenant.
		deps.CRMTenantCheckoutHandler.RegisterRoutes(publicModules)
	}
	if deps.MikrotikPublicHandler != nil {
		// Halaman isolir publik: tenant dari host, rate limit per IP/query/tenant.
		deps.MikrotikPublicHandler.RegisterRoutes(publicModules)
	}
	registerModuleRoutes(publicModules)
	return router, nil
}
