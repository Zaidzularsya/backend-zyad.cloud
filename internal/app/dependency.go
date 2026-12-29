package app

import (
	"log/slog"

	"zyad.cloud/internal/config"
	"zyad.cloud/internal/core/middleware"
	notificationhandler "zyad.cloud/internal/core/notification/handler"
	"zyad.cloud/internal/core/notification/mailsender"
	permissionhandler "zyad.cloud/internal/core/permission/handler"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	assethandler "zyad.cloud/internal/modules/asset/handler"
	cataloghandler "zyad.cloud/internal/modules/catalog/handler"
	crmhandler "zyad.cloud/internal/modules/crm/handler"
	domainregistrarhandler "zyad.cloud/internal/modules/domainregistrar/handler"
	financehandler "zyad.cloud/internal/modules/finance/handler"
	"zyad.cloud/internal/modules/inbox"
	landinghandler "zyad.cloud/internal/modules/landing/handler"
	mailboxhandler "zyad.cloud/internal/modules/mailbox/handler"
	"zyad.cloud/internal/modules/messaging"
	mikrotikhandler "zyad.cloud/internal/modules/mikrotik/handler"
	organizationhandler "zyad.cloud/internal/modules/organization/handler"
	producthandler "zyad.cloud/internal/modules/product/handler"
	receivablehandler "zyad.cloud/internal/modules/receivable/handler"
	"zyad.cloud/internal/modules/region"
	"zyad.cloud/internal/modules/social"
	talenthandler "zyad.cloud/internal/modules/talent/handler"
	userhandler "zyad.cloud/internal/modules/user/handler"
	whatsapphandler "zyad.cloud/internal/modules/whatsapp/handler"
	pgdatabase "zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/redis"
	"zyad.cloud/internal/platform/storage"
)

type Dependencies struct {
	Config                           config.Config
	Logger                           *slog.Logger
	DB                               *pgdatabase.Pool
	Redis                            *redis.Client
	NotificationHandler              *notificationhandler.NotificationHandler
	NotificationLogHandler           *notificationhandler.LogHandler
	NotificationPreferenceHandler    *notificationhandler.PreferenceHandler
	NotificationTemplateHandler      *notificationhandler.TemplateHandler
	NotificationVariableHandler      *notificationhandler.VariableHandler
	PermissionHandler                *permissionhandler.Handler
	PlatformProductHandler           *producthandler.PlatformProductHandler
	DokuWebhookHandler               *receivablehandler.DokuWebhookHandler
	DomainRegistrarHandler           *domainregistrarhandler.Handler
	TalentHandler                    *talenthandler.Handler
	OrganizationDomainHandler        *organizationhandler.DomainHandler
	OrganizationDomainTLSHandler     *organizationhandler.DomainTLSHandler
	OrganizationEntitlementHandler   *organizationhandler.EntitlementHandler
	OrganizationImpersonationHandler *organizationhandler.ImpersonationHandler
	OrganizationOnboardingHandler    *organizationhandler.OnboardingHandler
	OrganizationPlatformHandler      *organizationhandler.PlatformHandler
	OrganizationSelfHandler          *organizationhandler.SelfHandler
	OrganizationSwitchHandler        *organizationhandler.SwitchHandler
	UserAuthHandler                  *userhandler.AuthHandler
	UserHandler                      *userhandler.UserHandler
	LandingAdminPageHandler          *landinghandler.AdminPageHandler
	LandingActivationHandler         *landinghandler.ActivationHandler
	LandingActivationInvoicesHandler *landinghandler.ActivationInvoicesHandler
	LandingAdminSectionHandler       *landinghandler.AdminSectionHandler
	LandingAdminDocumentHandler      *landinghandler.AdminDocumentHandler
	LandingAdminPageTemplateHandler  *landinghandler.AdminPageTemplateHandler
	LandingAdminBrandingHandler      *landinghandler.AdminBrandingHandler
	LandingAdminDomainHandler        *landinghandler.AdminDomainHandler
	LandingAdminFormHandler          *landinghandler.AdminFormHandler
	LandingAdminSubmissionHandler    *landinghandler.AdminSubmissionHandler
	PublicLandingHandler             *landinghandler.PublicLandingHandler
	PublicSEOHandler                 *landinghandler.PublicSEOHandler
	LandingAdminCTAHandler           *landinghandler.AdminCTAHandler
	LandingAdminTemplateHandler      *landinghandler.AdminTemplateHandler
	LandingAdminMediaHandler         *landinghandler.AdminMediaHandler
	LandingAdminNavigationHandler    *landinghandler.AdminNavigationHandler
	LandingAdminPricingHandler       *landinghandler.AdminPricingHandler
	LandingAdminRevisionHandler      *landinghandler.AdminRevisionHandler
	LandingAdminScheduleHandler      *landinghandler.AdminScheduleHandler
	LandingAdminIntegrationHandler   *landinghandler.AdminIntegrationHandler
	CRMEntitlementChecker            middleware.EntitlementChecker
	CRMCompanyHandler                *crmhandler.CompanyHandler
	CRMContactHandler                *crmhandler.ContactHandler
	CRMLeadHandler                   *crmhandler.LeadHandler
	CRMLeadAttachmentHandler         *crmhandler.LeadAttachmentHandler
	CRMContactAttachmentHandler      *crmhandler.ContactAttachmentHandler
	MailboxHandler                   *mailboxhandler.Handler
	CatalogProductHandler            *cataloghandler.ProductHandler
	CatalogPackageHandler            *cataloghandler.PackageHandler
	CatalogCategoryHandler           *cataloghandler.CategoryHandler
	CatalogFeatureHandler            *cataloghandler.FeatureHandler
	CatalogPublicListingHandler      *cataloghandler.PublicListingHandler
	CRMLeadDashboardHandler          *crmhandler.LeadDashboardHandler
	CRMSettingsHandler               *crmhandler.CRMSettingsHandler
	CRMMemberHandler                 *crmhandler.MemberHandler
	CRMPipelineHandler               *crmhandler.PipelineHandler
	CRMDealHandler                   *crmhandler.DealHandler
	CRMActivityHandler               *crmhandler.ActivityHandler
	CRMQuotationHandler              *crmhandler.QuotationHandler
	CRMPublicQuotationHandler        *crmhandler.PublicQuotationHandler
	CRMSelfServeHandler              *crmhandler.SelfServeHandler
	CRMTenantCheckoutHandler         *crmhandler.TenantCheckoutHandler
	CRMSalesOrderHandler             *crmhandler.SalesOrderHandler
	CRMDealOrdersHandler             *crmhandler.DealOrdersHandler
	ReceivableContractHandler        *receivablehandler.ContractHandler
	ReceivableArrearsHandler         *receivablehandler.ArrearsHandler
	ReceivableOverviewHandler        *receivablehandler.OverviewHandler
	ReceivableSettlementHandler      *receivablehandler.SettlementHandler
	ReceivablePayoutHandler          *receivablehandler.PayoutAccountHandler
	ReceivableAccountHandler         *receivablehandler.AccountHandler
	MikrotikRouterHandler            *mikrotikhandler.RouterHandler
	// MikrotikVPNHandler: tenant VPN onboarding; MikrotikVPNHubHandler: hub agent
	// (nil when MIKROTIK_VPN_ENABLED is off, so its routes are not registered).
	MikrotikVPNHandler              *mikrotikhandler.VPNHandler
	MikrotikVPNHubHandler           *mikrotikhandler.VPNHubHandler
	MikrotikSetupHandler            *mikrotikhandler.SetupHandler
	MikrotikSecretHandler           *mikrotikhandler.SecretHandler
	MikrotikSecretOnboardingHandler *mikrotikhandler.SecretOnboardingHandler
	MikrotikPolicyHandler           *mikrotikhandler.PolicyHandler
	MikrotikTaskHandler             *mikrotikhandler.TaskHandler
	MikrotikOnboardingHandler       *mikrotikhandler.OnboardingHandler
	MikrotikControlHandler          *mikrotikhandler.ControlHandler
	MikrotikPreviewHandler          *mikrotikhandler.PreviewHandler
	MikrotikActivityHandler         *mikrotikhandler.ActivityHandler
	// MikrotikPublicHandler serves /public/isolir/*, mounted on the host-resolved public group.
	MikrotikPublicHandler *mikrotikhandler.IsolirPublicHandler
	// MikrotikRateCounter backs the per-organization limit on router-contacting
	// mikrotik routes; nil disables it (fail open).
	MikrotikRateCounter              middleware.RateCounter
	ReceivableInvoiceHandler         *receivablehandler.InvoiceHandler
	ReceivablePaymentHandler         *receivablehandler.PaymentHandler
	ReceivableSettingsHandler        *receivablehandler.SettingsHandler
	ReceivablePublicInvoiceHandler   *receivablehandler.PublicInvoiceHandler
	CRMIntegrationHandler            *crmhandler.IntegrationHandler
	WhatsAppEntitlementChecker       middleware.EntitlementChecker
	WhatsAppSessionHandler           *whatsapphandler.SessionHandler
	WhatsAppWebhookHandler           *whatsapphandler.WebhookHandler
	WhatsAppConversationHandler      *whatsapphandler.ConversationHandler
	AdminAssetHandler                *assethandler.AdminAssetHandler
	PlatformAssetHandler             *assethandler.PlatformAssetHandler
	PlatformFinanceCoAHandler        *financehandler.PlatformCoAHandler
	PlatformFinanceJournalHandler    *financehandler.PlatformJournalHandler
	PlatformFinanceReportHandler     *financehandler.PlatformReportHandler
	PlatformFinanceCashBankHandler   *financehandler.PlatformCashBankHandler
	PlatformMailHandler              *mailsender.Handler
	PlatformFinanceARAPHandler       *financehandler.PlatformARAPHandler
	PlatformFinanceFixedAssetHandler *financehandler.PlatformFixedAssetHandler
	PlatformFinanceTaxHandler        *financehandler.PlatformTaxHandler
	MediaStorage                     storage.MediaStorage
	PermissionChecker                permissionmiddleware.CombinedPermissionChecker
	Authenticator                    middleware.AccessTokenAuthenticator
	OrganizationResolver             middleware.AuthenticatedOrganizationResolver
	PublicHostResolver               middleware.PublicHostResolver
	// SocialHandlers: /public/referrals, /public/attribution/visits and /social/me/*.
	SocialHandlers social.Handlers
	// MessagingHandlers: /me/conversations/* and /me/dm/media/* (absent when the feed is off).
	MessagingHandlers messaging.Handlers
	// InboxHandlers: /me/notifications/* (absent when the feed is off).
	InboxHandlers inbox.Handlers
	// RegionHandlers: /public/regions (browse, search, resolve), /app/service-areas and
	// /platform/organizations/:id/service-areas.
	RegionHandlers region.Handlers
}
