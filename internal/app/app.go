package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"zyad.cloud/internal/config"
	coreauth "zyad.cloud/internal/core/auth"
	"zyad.cloud/internal/core/middleware"
	notificationdispatcher "zyad.cloud/internal/core/notification/dispatcher"
	"zyad.cloud/internal/core/notification/domain"
	notificationhandler "zyad.cloud/internal/core/notification/handler"
	"zyad.cloud/internal/core/notification/mailsender"
	notificationpublisher "zyad.cloud/internal/core/notification/publisher"
	notificationrepo "zyad.cloud/internal/core/notification/repository"
	notificationservice "zyad.cloud/internal/core/notification/service"
	notificationtemplate "zyad.cloud/internal/core/notification/template"
	permissionhandler "zyad.cloud/internal/core/permission/handler"
	permissionrepo "zyad.cloud/internal/core/permission/repository"
	permissionservice "zyad.cloud/internal/core/permission/service"
	corevalidation "zyad.cloud/internal/core/validation"
	assethandler "zyad.cloud/internal/modules/asset/handler"
	assetrepo "zyad.cloud/internal/modules/asset/repository"
	assetservice "zyad.cloud/internal/modules/asset/service"
	cataloghandler "zyad.cloud/internal/modules/catalog/handler"
	catalogrepo "zyad.cloud/internal/modules/catalog/repository"
	catalogservice "zyad.cloud/internal/modules/catalog/service"
	crmhandler "zyad.cloud/internal/modules/crm/handler"
	crmquotationpdf "zyad.cloud/internal/modules/crm/quotationpdf"
	crmrepo "zyad.cloud/internal/modules/crm/repository"
	crmservice "zyad.cloud/internal/modules/crm/service"
	financehandler "zyad.cloud/internal/modules/finance/handler"
	financerepo "zyad.cloud/internal/modules/finance/repository"
	financeservice "zyad.cloud/internal/modules/finance/service"
	inboxservice "zyad.cloud/internal/modules/inbox/service"
	landinghandler "zyad.cloud/internal/modules/landing/handler"
	landingrepo "zyad.cloud/internal/modules/landing/repository"
	landingservice "zyad.cloud/internal/modules/landing/service"
	landingtemplates "zyad.cloud/internal/modules/landing/templates"
	mailboxhandler "zyad.cloud/internal/modules/mailbox/handler"
	mailboxrepo "zyad.cloud/internal/modules/mailbox/repository"
	mailboxservice "zyad.cloud/internal/modules/mailbox/service"
	organizationhandler "zyad.cloud/internal/modules/organization/handler"
	organizationrepo "zyad.cloud/internal/modules/organization/repository"
	organizationservice "zyad.cloud/internal/modules/organization/service"
	producthandler "zyad.cloud/internal/modules/product/handler"
	productrepo "zyad.cloud/internal/modules/product/repository"
	productservice "zyad.cloud/internal/modules/product/service"
	receivablehandler "zyad.cloud/internal/modules/receivable/handler"
	regionrepo "zyad.cloud/internal/modules/region/repository"
	regionservice "zyad.cloud/internal/modules/region/service"
	userhandler "zyad.cloud/internal/modules/user/handler"
	userrepo "zyad.cloud/internal/modules/user/repository"
	userservice "zyad.cloud/internal/modules/user/service"
	whatsapphandler "zyad.cloud/internal/modules/whatsapp/handler"
	whatsapprepo "zyad.cloud/internal/modules/whatsapp/repository"
	whatsappservice "zyad.cloud/internal/modules/whatsapp/service"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/doku"
	"zyad.cloud/internal/platform/logger"
	"zyad.cloud/internal/platform/mail"
	redisplatform "zyad.cloud/internal/platform/redis"
	"zyad.cloud/internal/platform/storage"
	"zyad.cloud/internal/shared/publiclink"
)

type App struct {
	config config.Config
	logger *slog.Logger
	db     *database.Pool
	redis  *redisplatform.Client
	router http.Handler
	server *http.Server
}

func New(ctx context.Context) (*App, error) {
	cfg := config.Load()
	if err := cfg.ValidateForApp(); err != nil {
		return nil, err
	}
	if err := cfg.Social.Feed.Validate(); err != nil {
		return nil, fmt.Errorf("social feed config: %w", err)
	}
	if err := cfg.Social.Validate(); err != nil {
		return nil, fmt.Errorf("social config: %w", err)
	}

	log := logger.New(cfg.App.Env)
	corevalidation.RegisterGinValidators()

	var db *database.Pool
	var redisClient *redisplatform.Client
	var err error

	if db, err = database.Connect(ctx, cfg.Database, log); err != nil {
		return nil, fmt.Errorf("connect database: %w", err)
	}

	if redisClient, err = redisplatform.Connect(ctx, cfg.Redis, log); err != nil {
		return nil, fmt.Errorf("connect redis: %w", err)
	}

	permRepo := permissionrepo.New(db)
	permService := permissionservice.New(permRepo)
	permHandler := permissionhandler.New(permService)

	productFeatureRepo := productrepo.NewFeatureRepository(db)
	productFeatureService := productservice.NewFeatureService(productFeatureRepo)
	dokuClient := doku.NewClientFromConfig(doku.Config{
		BaseURL:     cfg.Doku.BaseURL,
		ClientID:    cfg.Doku.ClientID,
		SecretKey:   cfg.Doku.SecretKey,
		FrontendURL: cfg.App.FrontendURL,
	})
	dokuNotificationURL := ""
	if baseURL := strings.TrimRight(strings.TrimSpace(cfg.App.URL), "/"); baseURL != "" {
		dokuNotificationURL = baseURL + "/api/v1/webhooks/doku"
	}
	platformProductHandler := producthandler.NewPlatformProductHandler(
		productFeatureService,
		permService,
	)

	templateRepo := notificationrepo.NewTemplateRepository(db)
	templateRegistry := notificationtemplate.NewVariableRegistry()
	templateValidator := notificationtemplate.NewValidator(templateRegistry)
	templateRenderer := notificationtemplate.NewRenderer(templateRegistry)
	variableHandler := notificationhandler.NewVariableHandler(templateRegistry, permService)
	logRepo := notificationrepo.NewNotificationLogRepository(db)
	preferenceRepo := notificationrepo.NewPreferenceRepository(db)
	outboxRepo := notificationrepo.NewOutboxRepository(db)
	preferenceService := notificationservice.NewPreferenceService(preferenceRepo)
	mailsenderRepo := mailsender.NewRepository(db.Pool)
	mailsenderResolver := mailsender.NewResolver(mailsenderRepo, mail.NewMailerFromConfig(cfg.Mail), cfg.App.Secret, cfg.Mail.MailboxAllowPrivateHosts)
	// Resolver yang sama dipakai dispatcher dan service agar simpan pengaturan meng-invalidasi cache proses ini.
	mailsenderService := mailsender.NewService(
		mailsenderRepo,
		mailsenderResolver,
		cfg.App.Secret,
		cfg.Mail.MailboxAllowPrivateHosts,
		mailsender.WithDefaultFrom(cfg.Mail.From),
	)
	emailLayout, err := notificationtemplate.NewEmailLayout(EmailBrandFromConfig(cfg))
	if err != nil {
		return nil, fmt.Errorf("build email layout: %w", err)
	}
	templateService := notificationservice.NewTemplateService(
		templateRepo,
		templateValidator,
		templateRenderer,
		notificationservice.WithTemplateEmailPreview(emailLayout, func(ctx context.Context, category string) string {
			c := mailsender.Category(category)
			if !c.Valid() {
				c = mailsender.CategorySupport
			}
			return mailsenderResolver.Resolve(ctx, c).ReplyTo
		}),
	)
	templateHandler := notificationhandler.NewTemplateHandler(templateService, permService)
	notificationService := notificationservice.NewNotificationService(
		templateRepo,
		logRepo,
		preferenceRepo,
		templateRenderer,
		notificationdispatcher.NewEmailDispatcher(
			mail.NewMailerFromConfig(cfg.Mail),
			notificationdispatcher.WithSenderResolver(mailsenderResolver),
			notificationdispatcher.WithEmailLayout(emailLayout),
		),
		notificationdispatcher.NewWhatsAppDispatcher(NewWhatsAppNotificationClient(cfg, db, log)),
		notificationdispatcher.NewNoopDispatcher(domain.ChannelInApp),
		notificationdispatcher.NewNoopDispatcher(domain.ChannelDiscord),
	)
	notificationHandler := notificationhandler.NewNotificationHandler(notificationService)
	logHandler := notificationhandler.NewLogHandler(notificationService, permService)
	preferenceHandler := notificationhandler.NewPreferenceHandler(preferenceService, permService)

	authRepo := userrepo.NewAuthRepository(db)
	authService, err := userservice.NewAuthService(authRepo, cfg)
	if err != nil {
		return nil, fmt.Errorf("create auth service: %w", err)
	}
	if cfg.Auth.Google.Enabled {
		authService.SetGoogleTokenVerifier(coreauth.NewGoogleIDTokenVerifier(cfg.Auth.Google.ClientIDs))
	}
	authService.SetNotificationPublisher(notificationpublisher.NewOutboxPublisher(outboxRepo, cfg.Notification.MaxAttempts))
	authHandler := userhandler.NewAuthHandler(authService, redisClient, cfg.App.FrontendURL)
	// Social: referral attribution is fed by sign-ups through SignupHooks (best-effort).
	inboxSink := &lateNotifySink{}
	socialMod, err := buildSocial(db, redisClient, socialConfig{
		Notifications: inboxSink,
		ShareURLBase:  cfg.Social.ShareURLBase,
		ClaimURLBase:  cfg.Social.ClaimURLBase,
		IPHashSecret:  cfg.Social.IPHashSecret,
		AppName:       cfg.App.Name,
		Locale:        cfg.Notification.DefaultLocale,
		MaxAttempts:   cfg.Notification.MaxAttempts,
		Publisher:     notificationpublisher.NewOutboxPublisher(outboxRepo, cfg.Notification.MaxAttempts),
		Verifier:      socialEmailVerifier{users: authRepo},
		Feed:          cfg.Social.Feed,
		Regions:       socialRegionNamer{svc: regionservice.NewRegionService(regionrepo.NewRegionRepository(db))},
		FrontendURL:   cfg.App.FrontendURL,

		AppAndroidURL: cfg.Social.AppAndroidURL,
		AppIOSURL:     cfg.Social.AppIOSURL,
	})
	if err != nil {
		return nil, fmt.Errorf("build social module: %w", err)
	}
	authService.SetSignupHooks(socialSignupHooks{attribution: socialMod.Attribution, log: log})
	userRepo := userrepo.NewUserRepository(db)
	userService := userservice.NewUserService(userRepo)
	if err := userService.Configure(cfg); err != nil {
		return nil, fmt.Errorf("configure user service: %w", err)
	}
	userService.SetNotificationPublisher(notificationpublisher.NewOutboxPublisher(outboxRepo, cfg.Notification.MaxAttempts))
	userHandler := userhandler.NewUserHandler(userService, authService, permService)
	userHandler.SetStaffGuard(userservice.NewPlatformStaffGuard(userRepo))
	organizationResolverRepo := organizationrepo.NewAuthenticatedResolverRepository(db)
	organizationResolver := organizationservice.NewAuthenticatedResolver(organizationResolverRepo)
	publicHostResolverRepo := organizationrepo.NewPublicHostResolverRepository(db)
	publicHostResolver := organizationservice.NewPublicHostResolver(
		publicHostResolverRepo,
		cfg.MultiTenant.PlatformOrganizationID,
		cfg.MultiTenant.PlatformPrimaryDomain,
	)
	organizationSwitchService := organizationservice.NewSwitchService(
		organizationrepo.NewSwitchRepository(db),
	)
	currentOrganizationProvider := userCurrentOrganizationProvider{organizations: organizationSwitchService}
	authService.SetCurrentOrganizationProvider(currentOrganizationProvider)
	userService.SetCurrentOrganizationProvider(currentOrganizationProvider)
	organizationSwitchHandler := organizationhandler.NewSwitchHandler(
		organizationSwitchService,
	)
	organizationOnboardingService := organizationservice.NewOnboardingService(
		organizationrepo.NewOnboardingRepository(db),
	)
	authService.SetGoogleWorkspaceProvisioner(
		googleWorkspaceProvisioner{onboarding: organizationOnboardingService},
	)
	organizationOnboardingHandler := organizationhandler.NewOnboardingHandler(
		organizationOnboardingService,
	)
	organizationLifecycleService := organizationservice.NewLifecycleService(
		organizationrepo.NewLifecycleRepository(db),
	)
	organizationLifecycleService.SetNotificationPublisher(
		notificationpublisher.NewOutboxPublisher(outboxRepo, cfg.Notification.MaxAttempts),
	)
	organizationPlatformService := organizationservice.NewPlatformService(
		organizationrepo.NewOrganizationRepository(db),
		organizationLifecycleService,
	)
	organizationPlatformHandler := organizationhandler.NewPlatformHandler(
		organizationPlatformService,
		permService,
	)
	organizationMembershipRepository := organizationrepo.NewMembershipServiceRepository(db)
	organizationEntitlementRepository := organizationrepo.NewEntitlementRepository(db)
	organizationEntitlementRuntimeService := organizationservice.NewEntitlementService(
		organizationEntitlementRepository,
	)
	organizationEntitlementService := organizationservice.NewEntitlementAPIService(
		organizationEntitlementRepository,
		organizationEntitlementRuntimeService,
	)
	organizationEntitlementHandler := organizationhandler.NewEntitlementHandler(
		entitlementAPIFacade{
			EntitlementAPIService: organizationEntitlementService,
			EntitlementSummaryService: organizationservice.NewEntitlementSummaryService(
				organizationEntitlementRepository,
				catalogFeatureRegistry{features: productrepo.NewFeatureRepository(db)},
				newQuotaMeterRegistry(db),
				organizationrepo.NewOrganizationRepository(db),
				time.Now,
			),
		},
		permService,
		permService,
	)
	entitlementGuard := organizationservice.NewEntitlementGuard(
		organizationEntitlementRuntimeService,
		organizationservice.WithOrganizationTypeResolver(organizationrepo.NewOrganizationRepository(db)),
	)
	// Region: the service-area cap comes from the same QuotaEnforcer as other quotas.
	regionMod := buildRegion(db, redisClient, newCRMQuotaEnforcer(entitlementGuard, db))
	userService.SetRegionValidator(userRegionValidator{svc: regionMod.Service})
	userHandler.SetRateCounter(redisClient)
	organizationSelfService := organizationservice.NewSelfService(
		organizationrepo.NewSelfRepository(db),
		organizationservice.NewMembershipService(
			organizationMembershipRepository,
			organizationservice.WithMembershipBillingGuard(entitlementGuard),
		),
		organizationMembershipRepository,
	)
	organizationSelfHandler := organizationhandler.NewSelfHandler(
		organizationSelfService,
		permService,
	)
	organizationDomainRepo := organizationrepo.NewDomainRepository(db)
	organizationDomainService := organizationservice.NewDomainService(
		organizationDomainRepo,
		organizationservice.NewDNSDomainVerifier(nil),
		cfg.MultiTenant.PlatformPrimaryDomain,
		organizationservice.WithDomainBillingGuard(entitlementGuard),
		organizationservice.WithDomainQuotaEnforcer(newCRMQuotaEnforcer(entitlementGuard, db)),
		organizationservice.WithDomainSSLUpdater(organizationDomainRepo),
		organizationservice.WithDomainDNSTargets(
			cfg.MultiTenant.CustomDomainCNAME,
			cfg.MultiTenant.CustomDomainPublicIP,
			cfg.MultiTenant.CustomDomainTLSEnabled,
		),
	)
	organizationDomainHandler := organizationhandler.NewDomainHandler(
		organizationDomainService,
		permService,
	)
	var organizationDomainTLSHandler *organizationhandler.DomainTLSHandler
	if cfg.MultiTenant.CustomDomainTLSEnabled {
		organizationDomainTLSHandler = organizationhandler.NewDomainTLSHandler(
			organizationDomainRepo,
			cfg.MultiTenant.PlatformPrimaryDomain,
			cfg.MultiTenant.CustomDomainAskToken,
		)
	}
	organizationImpersonationHandler := organizationhandler.NewImpersonationHandler(
		organizationservice.NewImpersonationService(
			organizationrepo.NewImpersonationRepository(db),
		),
		permService,
	)

	landingPageRepo := landingrepo.NewPageRepository(db)
	landingActivationRepo := landingrepo.NewActivationRepository(db)
	landingSectionRepo := landingrepo.NewSectionRepository(db)
	landingRevisionRepo := landingrepo.NewRevisionRepository(db)
	landingFormRepo := landingrepo.NewFormRepository(db)
	landingBrandingRepo := landingrepo.NewBrandingRepository(db)
	landingVersionRepo := landingrepo.NewVersionRepository(db)
	// Social pages: snapshot inputs come from landing branding and region service areas.
	socialPages := socialPageSource{
		db: db, branding: landingBrandingRepo, areas: regionMod.Areas, frontendURL: cfg.App.FrontendURL,
	}
	socialMod.Handlers.PageTenant = buildSocialPageTenant(db, cfg.Social.Feed.Enabled, socialPages)
	socialMod.Handlers.PagePost = buildSocialPagePost(db, socialMod.FeedCore, socialPages).WithShareLinks(socialMod.ShareLinks)
	messagingMod, err := buildMessaging(db, redisClient, cfg.Social.Feed, socialMod.FeedCore,
		wsOriginPatterns(cfg.App.FrontendURL, cfg.MultiTenant.PlatformPrimaryDomain), log)
	if err != nil {
		return nil, fmt.Errorf("build messaging module: %w", err)
	}
	inboxSink.Bind(messagingMod.Inbox)
	var leadNotifier inboxservice.Sink
	if messagingMod.Inbox != nil {
		leadNotifier = messagingMod.Inbox
	}
	landingDocumentRepo := landingrepo.NewDocumentRepository(db)
	landingPageTemplateRepo := landingrepo.NewPageTemplateRepository(db)
	landingPlatformRepo := landingrepo.NewPlatformPageRepository(db)

	landingVisibilitySvc, err := landingservice.NewVisibilityService(landingPageRepo, landingPlatformRepo, redisClient, cfg)
	if err != nil {
		return nil, fmt.Errorf("create landing visibility service: %w", err)
	}
	landingRevisionSvc := landingservice.NewRevisionService(landingRevisionRepo, landingPageRepo)
	landingPublishSvc := landingservice.NewPublishService(db, landingPageRepo, landingSectionRepo, landingFormRepo, landingBrandingRepo, landingVersionRepo, landingDocumentRepo, cfg.App.Secret)
	landingPageSvc := landingservice.NewPageService(
		landingPageRepo,
		landingSectionRepo,
		landingservice.WithLandingPageQuotaGuard(entitlementGuard),
		landingservice.WithLandingPageFeatureGate(entitlementGuard),
		landingservice.WithLandingPageBrandingRepo(landingBrandingRepo),
		landingservice.WithLandingPageActivationGuard(landingActivationRepo),
	)
	landingSectionSvc := landingservice.NewSectionService(
		landingSectionRepo,
		landingservice.WithLandingSectionQuotaGuard(entitlementGuard),
	)
	landingDocumentSvc := landingservice.NewDocumentService(landingDocumentRepo, landingPageRepo)
	landingPageTemplateSvc := landingservice.NewPageTemplateService(landingPageTemplateRepo, landingDocumentRepo, landingPageRepo)
	// Seeder galeri template: kegagalan hanya dicatat, tidak menghentikan API.
	if seeds, seedErr := landingtemplates.LoadSeeds(); seedErr != nil {
		log.Error("load page template seeds", "error", seedErr)
	} else if seedErr := landingservice.SeedPageTemplates(ctx, landingPageTemplateRepo, seeds, log); seedErr != nil {
		log.Error("seed page templates", "error", seedErr)
	}

	landingDomainRepo := landingrepo.NewDomainRepository(db)
	landingDomainSvc := landingservice.NewDomainService(
		landingDomainRepo,
		landingPageRepo,
		db,
		landingservice.WithLandingDomainFeatureGate(entitlementGuard),
	)
	landingBrandingSvc := landingservice.NewBrandingService(landingBrandingRepo)
	landingFormSvc := landingservice.NewFormService(landingFormRepo)
	landingSubmissionRepo := landingrepo.NewSubmissionRepository(db)
	// landingSubmissionSvc is built after the CRM services (it needs the lead sink).

	landingReusableRepo := landingrepo.NewReusableRepository(db)
	landingMediaRepo := landingrepo.NewMediaRepository(db)
	landingIntegrationRepo := landingrepo.NewIntegrationRepository(db)

	landingCTASvc := landingservice.NewCTAService(landingReusableRepo)
	landingTemplateSvc := landingservice.NewTemplateService(
		landingReusableRepo,
		landingSectionRepo,
		landingservice.WithTemplateSectionQuotaGuard(entitlementGuard),
	)
	mediaStorage, err := buildMediaStorage(cfg.Storage)
	if err != nil {
		return nil, fmt.Errorf("init media storage: %w", err)
	}
	userService.SetAvatarStorage(mediaStorage, cfg.MultiTenant.PlatformOrganizationID, cfg.App.URL)
	landingMediaSvc := landingservice.NewMediaService(
		landingMediaRepo,
		landingservice.WithMediaObjectStorage(mediaStorage),
		landingservice.WithMediaPublicBaseURL(cfg.App.URL),
	)
	landingNavigationSvc := landingservice.NewNavigationService(landingReusableRepo, landingPageRepo)
	landingPricingSvc := landingservice.NewPricingService(landingReusableRepo)
	landingDeliverySvc := landingservice.NewDeliveryService(landingIntegrationRepo, landingSubmissionRepo)

	assetRepository := assetrepo.NewAssetRepository(db)
	assetSvc := assetservice.NewAssetService(
		assetRepository,
		landingMediaRepo,
		assetservice.WithAssetObjectStorage(mediaStorage),
		assetservice.WithAssetEntitlementFinder(organizationEntitlementRepository),
		assetservice.WithAssetLogger(log),
		assetservice.WithAssetPublicBaseURL(cfg.App.URL),
	)
	adminAssetHandler := assethandler.NewAdminAssetHandler(assetSvc)
	platformAssetHandler := assethandler.NewPlatformAssetHandler(assetSvc)

	financeAccountRepo := financerepo.NewAccountRepository(db)
	financeFiscalRepo := financerepo.NewFiscalRepository(db)
	financeJournalRepo := financerepo.NewJournalRepository(db)
	financeLedgerRepo := financerepo.NewLedgerRepository(db)
	financeCashBankRepo := financerepo.NewCashBankRepository(db)
	financeARAPRepo := financerepo.NewARAPRepository(db)
	financeFixedAssetRepo := financerepo.NewFixedAssetRepository(db)
	financeTaxRepo := financerepo.NewTaxRepository(db)
	financeAccountSvc := financeservice.NewAccountService(financeAccountRepo)
	financeFiscalSvc := financeservice.NewFiscalService(financeFiscalRepo)
	financeJournalSvc := financeservice.NewJournalService(financeJournalRepo)
	financeLedgerSvc := financeservice.NewLedgerService(financeLedgerRepo, financeAccountRepo)
	financeReportSvc := financeservice.NewReportService(financeLedgerRepo)
	financeCashBankSvc := financeservice.NewCashBankService(financeCashBankRepo, financeJournalRepo, financeLedgerRepo)
	financeARAPSvc := financeservice.NewARAPService(financeARAPRepo, financeJournalRepo)
	financeFixedAssetSvc := financeservice.NewFixedAssetService(financeFixedAssetRepo, financeJournalRepo)
	financeTaxSvc := financeservice.NewTaxService(financeTaxRepo, financeJournalRepo)
	platformFinanceCoAHandler := financehandler.NewPlatformCoAHandler(financeAccountSvc, financeFiscalSvc, permService)
	platformFinanceJournalHandler := financehandler.NewPlatformJournalHandler(financeJournalSvc, permService)
	platformFinanceReportHandler := financehandler.NewPlatformReportHandler(financeLedgerSvc, financeReportSvc, permService)
	var mailsenderCounter middleware.RateCounter
	if redisClient != nil {
		mailsenderCounter = redisClient
	}
	platformMailHandler := mailsender.NewHandler(mailsenderService, permService, mailsenderCounter)
	platformFinanceCashBankHandler := financehandler.NewPlatformCashBankHandler(financeCashBankSvc, permService)
	platformFinanceARAPHandler := financehandler.NewPlatformARAPHandler(financeARAPSvc, permService)
	platformFinanceFixedAssetHandler := financehandler.NewPlatformFixedAssetHandler(financeFixedAssetSvc, permService)
	platformFinanceTaxHandler := financehandler.NewPlatformTaxHandler(financeTaxSvc, permService)

	landingAdminPageHandler := landinghandler.NewAdminPageHandler(landingPageSvc, landingVisibilitySvc, landingRevisionSvc, landingPublishSvc).
		WithActivations(landingservice.NewActivationReader(landingActivationRepo))
	landingAdminSectionHandler := landinghandler.NewAdminSectionHandler(landingSectionSvc, landingRevisionSvc)
	landingAdminDocumentHandler := landinghandler.NewAdminDocumentHandler(landingDocumentSvc)
	landingAdminPageTemplateHandler := landinghandler.NewAdminPageTemplateHandler(landingPageTemplateSvc)
	landingAdminBrandingHandler := landinghandler.NewAdminBrandingHandler(landingBrandingSvc)
	landingAdminDomainHandler := landinghandler.NewAdminDomainHandler(landingDomainSvc)
	landingAdminFormHandler := landinghandler.NewAdminFormHandler(landingFormSvc)
	landingAdminCTAHandler := landinghandler.NewAdminCTAHandler(landingCTASvc)
	landingAdminTemplateHandler := landinghandler.NewAdminTemplateHandler(landingTemplateSvc)
	landingAdminMediaHandler := landinghandler.NewAdminMediaHandler(landingMediaSvc)
	landingAdminNavigationHandler := landinghandler.NewAdminNavigationHandler(landingNavigationSvc)
	landingAdminPricingHandler := landinghandler.NewAdminPricingHandler(landingPricingSvc)
	landingAdminRevisionHandler := landinghandler.NewAdminRevisionHandler(landingRevisionSvc)
	landingAdminScheduleHandler := landinghandler.NewAdminScheduleHandler(landingRevisionSvc)
	landingAdminIntegrationHandler := landinghandler.NewAdminIntegrationHandler(landingDeliverySvc)

	landingResolverRepo := landingrepo.NewResolverRepository(db)
	landingResolverSvc := landingservice.NewResolverService(db, landingResolverRepo, landingVersionRepo, landingPageRepo, landingSectionRepo, landingFormRepo, landingBrandingRepo, landingReusableRepo, landingDocumentRepo, landingPublishSvc,
		landingservice.WithResolverActivations(landingActivationRepo))
	landingAnalyticsRepo := landingrepo.NewAnalyticsRepository(db)
	landingAnalyticsSvc := landingservice.NewAnalyticsService(landingAnalyticsRepo, landingPageRepo, db)

	crmEntitlementChecker := entitlementChecker{guard: entitlementGuard}
	// One enforcer for every "total" CRM quota (leads, companies, deals,
	// pipelines); contacts keep their own guard.
	crmQuotaEnforcer := newCRMQuotaEnforcer(entitlementGuard, db)
	crmCompanyRepo := crmrepo.NewCompanyRepository(db)
	crmContactRepo := crmrepo.NewContactRepository(db)
	crmLeadRepo := crmrepo.NewLeadRepository(db)
	crmContactSvc := crmservice.NewContactService(
		crmContactRepo,
		crmservice.WithContactQuotaGuard(entitlementGuard),
	)
	crmMemberRepo := crmrepo.NewMemberRepository(db)
	crmPipelineRepo := crmrepo.NewPipelineRepository(db)
	crmLeadSvc := crmservice.NewLeadService(
		crmLeadRepo,
		crmContactRepo,
		crmCompanyRepo,
		crmservice.WithLeadContactQuotaGuard(entitlementGuard),
		crmservice.WithLeadQuotaEnforcer(crmQuotaEnforcer),
		crmservice.WithLeadOwnerValidator(crmMemberRepo),
		crmservice.WithLeadDealPipelines(crmPipelineRepo),
		crmservice.WithLeadNotifications(leadNotifier, orgNameLookup{db: db}),
		crmservice.WithLeadConvertedHook(whatsappservice.NewLeadConversionRelinker(whatsapprepo.NewConversationRepository(db))),
	)
	crmMemberSvc := crmservice.NewMemberService(crmMemberRepo)
	crmLeadAttachmentSvc := crmservice.NewLeadAttachmentService(
		crmrepo.NewLeadAttachmentRepository(db),
		crmLeadRepo,
		assetSvc,
	)
	crmContactAttachmentSvc := crmservice.NewContactAttachmentService(
		crmrepo.NewContactAttachmentRepository(db),
		crmContactRepo,
		assetSvc,
	)
	crmDealRepo := crmrepo.NewDealRepository(db)
	crmPipelineSvc := crmservice.NewPipelineService(
		crmPipelineRepo,
		crmservice.WithPipelineFeatureGate(entitlementGuard),
		crmservice.WithPipelineQuotaEnforcer(crmQuotaEnforcer),
	)
	crmDealSvc := crmservice.NewDealService(
		crmDealRepo,
		crmPipelineRepo,
		crmservice.WithDealContactSync(crmContactRepo),
		crmservice.WithDealSourceLeads(crmLeadRepo),
		crmservice.WithDealQuotaEnforcer(crmQuotaEnforcer),
	)
	crmActivityRepo := crmrepo.NewActivityRepository(db)
	crmActivitySvc := crmservice.NewActivityService(crmActivityRepo, crmLeadRepo, crmContactRepo, crmCompanyRepo, crmDealRepo)

	// Landing forms create CRM leads through crm's FormLeadIntake; tenants need
	// the crm.lead_form feature, platform organizations are exempt.
	landingSubmissionSvc := landingservice.NewSubmissionService(
		landingSubmissionRepo, landingFormRepo, landingPageRepo,
		landingLeadSink{intake: crmservice.NewFormLeadIntake(crmLeadRepo, crmLeadSvc, crmActivitySvc)},
		crmEntitlementChecker,
	)
	landingAdminSubmissionHandler := landinghandler.NewAdminSubmissionHandler(landingSubmissionSvc)
	publicLandingHandler := landinghandler.NewPublicLandingHandler(landingResolverSvc, landingVisibilitySvc, landingSubmissionSvc, landingAnalyticsSvc, redisClient)
	publicSEOHandler := landinghandler.NewPublicSEOHandler(landingrepo.NewSitemapRepository(db))
	crmQuotationRepo := crmrepo.NewQuotationRepository(db)
	crmDocumentCounterRepo := crmrepo.NewDocumentCounterRepository(db)
	crmIntegrationRepo := crmrepo.NewIntegrationRepository(db)
	crmIntegrationSvc := crmservice.NewIntegrationService(crmIntegrationRepo, cfg.App.Secret)
	crmContactHandler := crmhandler.NewContactHandler(crmContactSvc)
	crmLeadHandler := crmhandler.NewLeadHandler(crmLeadSvc)
	crmLeadAttachmentHandler := crmhandler.NewLeadAttachmentHandler(crmLeadAttachmentSvc)
	crmContactAttachmentHandler := crmhandler.NewContactAttachmentHandler(crmContactAttachmentSvc)
	catalogProductService := catalogservice.NewProductService(
		catalogrepo.NewProductRepository(db),
		catalogFeatureRegistry{features: productrepo.NewFeatureRepository(db)},
		catalogservice.WithFreeSKU(cfg.SelfServe.FreeProductSKU),
	)
	// Paket gratis workspace = fitur produk FREE di katalog platform (R4-S3); tidak lagi customer_subscriptions.
	defaultAccess := defaultAccessProvisioner{
		scopes: newPlatformScopeResolver(organizationrepo.NewOrganizationRepository(db)), products: catalogProductService,
		features: catalogFeatureRegistry{features: productrepo.NewFeatureRepository(db)},
		writer:   organizationservice.NewContractEntitlementService(organizationrepo.NewEntitlementRepository(db)),
		kinds:    organizationKinds{db: db},
		sku:      cfg.SelfServe.FreeProductSKU,
	}
	organizationOnboardingService.SetDefaultAccessProvisioner(defaultAccess)
	organizationLifecycleService.SetDefaultAccessProvisioner(defaultAccess)
	catalogProductHandler := cataloghandler.NewProductHandler(catalogProductService)
	catalogFeatureHandler := cataloghandler.NewFeatureHandler(catalogProductService)
	catalogBase := catalogBaseAccess{baseAccessSyncer{store: dbBaseAccessStore{db: db}, provisioner: defaultAccess}}
	catalogPackageHandler := cataloghandler.NewPackageHandler(catalogservice.NewPackageService(
		catalogrepo.NewPackageRepository(db), catalogProductService,
		catalogFeatureRegistry{features: productrepo.NewFeatureRepository(db)}, catalogBase, cfg.SelfServe.FreeProductSKU,
	))
	catalogPublicListingHandler := cataloghandler.NewPublicListingHandler(catalogservice.NewPublicListingService(
		catalogrepo.NewProductRepository(db),
		catalogFeatureRegistry{features: productrepo.NewFeatureRepository(db)},
		newPlatformScopeResolver(organizationrepo.NewOrganizationRepository(db)),
	).WithEntitlements(crmEntitlementChecker).WithBaseAccess(catalogBase))
	catalogCategoryHandler := cataloghandler.NewCategoryHandler(catalogservice.NewCategoryService(catalogrepo.NewCategoryRepository(db)))
	mailboxRepo := mailboxrepo.NewMailboxRepository(db)
	mailMessageRepo := mailboxrepo.NewMessageRepository(db)
	mailboxSvc := mailboxservice.NewMailboxService(mailboxRepo, mailMessageRepo, assetSvc, mailboxservice.MailboxServiceOptions{
		SecretKey:         cfg.App.Secret,
		AllowPrivateHosts: cfg.Mail.MailboxAllowPrivateHosts,
		MicrosoftOAuth:    NewMicrosoftMailOAuth(cfg),
	})
	mailMessageSvc := mailboxservice.NewMessageService(
		mailboxRepo, mailMessageRepo, assetSvc,
		mailboxservice.NewCRMGateway(crmLeadRepo, crmContactRepo, crmActivityRepo),
		mailboxservice.MessageServiceOptions{
			SecretKey:         cfg.App.Secret,
			AllowPrivateHosts: cfg.Mail.MailboxAllowPrivateHosts,
			MicrosoftOAuth:    NewMicrosoftMailOAuth(cfg),
			Log:               log,
		},
	)
	mailboxHandler := mailboxhandler.NewHandler(
		mailboxSvc,
		mailMessageSvc,
		// "Sync now" from the API, independent of the worker's own interval
		// (cmd/worker runs the same service on a timer).
		NewMailSyncServiceWithStorage(cfg, db, assetSvc, log),
	)
	crmLeadDashboardHandler := crmhandler.NewLeadDashboardHandler(crmservice.NewLeadDashboardService(crmrepo.NewLeadDashboardRepository(db)))
	crmSettingsHandler := crmhandler.NewCRMSettingsHandler(crmservice.NewCRMSettingsService(crmrepo.NewCRMSettingsRepository(db)))
	crmMemberHandler := crmhandler.NewMemberHandler(crmMemberSvc)
	crmPipelineHandler := crmhandler.NewPipelineHandler(crmPipelineSvc)
	crmDealHandler := crmhandler.NewDealHandler(crmDealSvc)
	crmActivityHandler := crmhandler.NewActivityHandler(crmActivitySvc)
	crmIntegrationHandler := crmhandler.NewIntegrationHandler(crmIntegrationSvc)

	whatsappSessionSvc := NewWhatsAppSessionService(cfg, db, entitlementGuard, log)
	whatsappSessionHandler := whatsapphandler.NewSessionHandler(whatsappSessionSvc)
	whatsappWebhookHandler := NewWhatsAppWebhookHandler(cfg, db, log)
	whatsappBus := NewWhatsAppRealtimeBus(redisClient, log)
	whatsappConversationSvc := NewWhatsAppConversationService(cfg, db, redisClient, whatsappBus, log)
	whatsappConversationHandler := whatsapphandler.NewConversationHandler(whatsappConversationSvc)
	if whatsappBus != nil {
		whatsappConversationHandler.WithStream(whatsappBus)
	}

	// Link publik dokumen (quotation sekarang, invoice di rilis berikutnya).
	publicLinkSvc := publiclink.NewService(publiclink.NewRepository(db), cfg.App.Secret)
	crmQuotationResponseRepo := crmrepo.NewQuotationResponseRepository(db)

	// Modul receivable (penagihan tenant). Hanya bergantung pada port; kanal kirim, link publik, dan
	// notifikasi dirakit di sini. Service-nya dibagikan ke modul lain (S4: sales order) lewat receivableModule.
	receivableModule := buildReceivable(receivableBuild{
		DB: db, Assets: assetSvc, Links: publicLinkSvc, Mailboxes: mailboxSvc, Messages: mailMessageSvc,
		WhatsApp: whatsappConversationSvc, Entitlements: crmEntitlementChecker, Permissions: permService,
		Publisher: notificationpublisher.NewOutboxPublisher(outboxRepo, cfg.Notification.MaxAttempts),
		Members:   crmMemberRepo, Issuers: crmrepo.NewQuotationIssuerRepository(db),
		AppName: cfg.App.Name, FrontendURL: cfg.App.FrontendURL, NotificationLocale: cfg.Notification.DefaultLocale,
		RateCounter: redisClient, Doku: dokuClient, DokuNotificationURL: dokuNotificationURL,
		InvoiceQuota:       crmQuotaEnforcer,
		ActivationInvoices: activationInvoiceChecker{activations: landingActivationRepo},
		ManualCreation:     cfg.App.ReceivableManualCreation,
		BillingSenders:     mailsenderResolver, Organizations: organizationrepo.NewOrganizationRepository(db),
	})
	// Aktivasi halaman (2C): reseller menagih klien lewat invoice receivable di organisasinya sendiri.
	landingActivationHandler := landinghandler.NewActivationHandler(landingservice.NewActivationService(landingservice.ActivationServiceDeps{
		Activations: landingActivationRepo, Pages: landingPageRepo, Features: crmEntitlementChecker,
		Billing: receivableActivationBilling{accounts: receivableModule.Accounts, invoices: receivableModule.Invoices},
		Links:   activationPreviewLinks{domains: organizationrepo.NewDomainRepository(db)},
	}))
	// Dashboard invoice reseller: daftar invoice aktivasi + perbarui link preview (token diputar).
	landingActivationInvoicesHandler := landinghandler.NewActivationInvoicesHandler(landingservice.NewActivationManager(landingservice.ActivationManagerDeps{
		Activations: landingActivationRepo, Features: crmEntitlementChecker,
		Links:    activationPreviewLinks{domains: organizationrepo.NewDomainRepository(db)},
		Payments: activationPaymentLinks{invoices: receivableModule.Invoices},
	}))
	// Lunas -> halaman terbit otomatis. Didaftarkan di proses API saja: InvoicePaid hanya dipicu oleh
	// webhook DOKU / pencatatan pembayaran manual (payment_service); worker billing run tidak memicunya.
	receivableModule.Listeners.Add(landingActivationReceivableListener{paid: landingservice.NewActivationPaidListener(
		landingActivationRepo,
		activationPaidNotifier{publisher: notificationpublisher.NewOutboxPublisher(outboxRepo, cfg.Notification.MaxAttempts), appName: cfg.App.Name, locale: cfg.Notification.DefaultLocale},
		activationPublicLinks{domains: organizationrepo.NewDomainRepository(db)}, nil).WithSnapshotter(landingPublishSvc.(landingservice.ActivationSnapshotter))})
	// Webhook DOKU (URL tetap /webhooks/doku) hanya melayani invoice receivable (RCV-).
	dokuWebhookHandler := receivablehandler.NewDokuWebhookHandler(
		receivableModule.OnlinePayment, cfg.Doku.ClientID, cfg.Doku.SecretKey, log,
	)
	domainRegistrarSvc, domainRegistrarHandler := buildDomainRegistrarHandler(cfg, db, receivableModule, permService, log)
	receivableModule.Listeners.Add(domainRegistrarReceivableListener{svc: domainRegistrarSvc, logger: log})
	talentHandler := buildTalentHandler(cfg, db, mailsenderResolver, permService, mediaStorage)

	// Sales order (S4): dirakit setelah receivable (penagihan) dan sebelum quotation service karena hook
	// approve menunjuk ke SalesOrderService.
	crmReceivableDocs := crmReceivableReader{invoices: receivableModule.Invoices, contracts: receivableModule.Contracts}
	crmSalesOrderRepo := crmrepo.NewSalesOrderRepository(db)
	crmWonEvaluator := crmservice.NewWonEvaluator(crmSalesOrderRepo, crmDealSvc, crmReceivableDocs, crmReceivableDocs, crmActivityRepo)
	crmSalesOrderSvc := crmservice.NewSalesOrderService(crmSalesOrderRepo, receivableModule.Billing, crmservice.SalesOrderDeps{
		Counters: crmDocumentCounterRepo, Contacts: crmContactRepo, Companies: crmCompanyRepo, Deals: crmDealRepo,
		Members: crmMemberRepo, Activities: crmActivityRepo, Invoices: crmReceivableDocs, Contracts: crmReceivableDocs,
		Canceller: crmReceivableDocs,
		Notifier:  notificationpublisher.NewOutboxPublisher(outboxRepo, cfg.Notification.MaxAttempts),
		AppName:   cfg.App.Name, FrontendURL: cfg.App.FrontendURL, Locale: cfg.Notification.DefaultLocale,
	}, crmWonEvaluator, time.Now, crmservice.WithSalesOrderQuotaEnforcer(crmQuotaEnforcer))
	crmTenantAccess := withBillingSuspend(newCRMTenantAccess(db, receivableModule.Invoices, receivableModule.Contracts, defaultAccess), cfg, db, receivableModule.Invoices)
	receivableModule.Listeners.Add(crmservice.NewReceivableListener(crmSalesOrderRepo, crmWonEvaluator, crmActivityRepo).
		WithTenantAccess(crmTenantAccess).WithReactivation(crmTenantAccess, cfg.SelfServe.GraceDays))
	// Tautan company ↔ workspace (R4-S3): mengubah tautan memindahkan entitlement contract.
	crmCompanySvc := crmservice.NewCompanyService(crmCompanyRepo,
		crmservice.WithWorkspaceLinking(workspaceDirectory{orgs: organizationrepo.NewOrganizationRepository(db)}, crmTenantAccess),
		crmservice.WithCompanyQuotaEnforcer(crmQuotaEnforcer))
	crmCompanyHandler := crmhandler.NewCompanyHandler(crmCompanySvc)
	crmSalesOrderHandler := crmhandler.NewSalesOrderHandler(crmSalesOrderSvc, crmhandler.SalesOrderRefs{Invoices: crmReceivableDocs, Contracts: crmReceivableDocs})
	crmDealOrdersHandler := crmhandler.NewDealOrdersHandler(crmSalesOrderHandler, crmWonEvaluator)

	// Quotation service dibuat setelah mailbox & WhatsApp karena memakai keduanya sebagai kanal kirim.
	crmQuotationSvc := crmservice.NewQuotationService(crmQuotationRepo, crmDocumentCounterRepo,
		crmservice.WithQuotationApprovedHook(crmSalesOrderSvc),
		crmservice.WithQuotationQuotaEnforcer(crmQuotaEnforcer),
		// Approving creates the sales order, so its room is checked before the state changes.
		crmservice.WithQuotationOrderRoom(crmSalesOrderSvc.(crmservice.SalesOrderRoomChecker)),
		crmservice.WithQuotationLinks(crmservice.QuotationLinkDeps{
			Links:       publicLinkSvc,
			FrontendURL: cfg.App.FrontendURL,
			Responses:   crmQuotationResponseRepo,
		}),
		crmservice.WithQuotationCatalog(catalogProductService),
		crmservice.WithQuotationDeals(crmDealRepo),
		crmservice.WithQuotationDocuments(crmservice.QuotationDocumentDeps{
			Issuers:    crmrepo.NewQuotationIssuerRepository(db),
			Contacts:   crmContactRepo,
			Companies:  crmCompanyRepo,
			Activities: crmActivityRepo,
			Files:      assetSvc,
			Renderer:   crmquotationpdf.NewRenderer(),
		}),
		// Kanal kirim: adapter di modul mailbox & whatsapp (CRM tidak mengimpor mereka).
		crmservice.WithQuotationChannels(crmservice.QuotationChannelDeps{
			Sends:    crmrepo.NewQuotationSendRepository(db),
			Email:    mailboxservice.NewQuotationMailer(mailboxSvc, mailMessageSvc),
			WhatsApp: whatsappservice.NewQuotationSender(whatsappConversationSvc, crmEntitlementChecker),
		}),
	)
	crmQuotationHandler := crmhandler.NewQuotationHandler(crmQuotationSvc)
	// Halaman publik penawaran: scope tenant dibangun dari baris link lewat
	// resolver worker (identitas public-document-link), lalu query CRM berjalan di bawah RLS.
	crmPublicQuotationSvc := crmservice.NewPublicQuotationService(
		publicLinkSvc,
		organizationservice.NewWorkerResolver(organizationrepo.NewOrganizationRepository(db), crmservice.PublicLinkIdentity),
		crmQuotationSvc,
		crmQuotationResponseRepo,
		crmrepo.NewQuotationIssuerRepository(db),
		crmActivityRepo,
		crmservice.NewQuotationNotifier(
			notificationpublisher.NewOutboxPublisher(outboxRepo, cfg.Notification.MaxAttempts),
			crmDealRepo, crmMemberRepo, cfg.App.Name, cfg.App.FrontendURL, cfg.Notification.DefaultLocale,
		),
		crmSalesOrderSvc, // QuotationApprovedHook: buat SO draft
		time.Now,
	)
	crmPublicQuotationHandler := crmhandler.NewPublicQuotationHandler(crmPublicQuotationSvc, redisClient)

	// Checkout self-serve (R4-S2): bot/pipeline di-resolve lazily saat request pertama sehingga seeder
	// boleh dijalankan setelah API hidup.
	selfServePlatformScopes := newPlatformScopeResolver(organizationrepo.NewOrganizationRepository(db))
	selfServeSvc := crmservice.NewSelfServeService(crmservice.SelfServeDeps{
		Leads: crmLeadSvc, Companies: crmCompanyRepo, Contacts: crmContactRepo,
		Deals:     selfServeDeals{repo: crmDealRepo, svc: crmDealSvc},
		Pipelines: crmPipelineRepo, Quotations: crmQuotationSvc, Orders: crmSalesOrderSvc,
		Invoices: receivableModule.Invoices, Products: catalogProductService,
		Buyers:        selfServeBuyers{users: userRepo, orgs: organizationrepo.NewOrganizationRepository(db)},
		Subscriptions: selfServeSubscriptions{orders: crmSalesOrderRepo, contracts: crmReceivableDocs, products: catalogProductService},
		Locker:        crmrepo.NewAdvisoryLocker(db),
	}, crmservice.NewScopedSelfServeResolver(
		selfServePlatformScopes,
		&selfServeResolver{
			db: db, cfg: selfServeRuntimeConfig{BotEmail: cfg.SelfServe.BotEmail, DealOwnerEmail: cfg.SelfServe.DealOwnerEmail},
			pipeline: crmPipelineRepo,
		},
		crmservice.NewTenantSelfServeResolver(workspaceOwnerRepo{db: db}, crmPipelineRepo),
	), time.Now)
	crmSelfServeHandler := crmhandler.NewSelfServeHandler(selfServeSvc, selfServePlatformScopes, permService).
		WithSubscription(withSubscriptionView(crmTenantAccess, cfg, db, receivableModule.Invoices, receivableModule.Contracts, catalogProductService), cfg.SelfServe.GraceDays).
		WithBills(crmTenantAccess, newBillSellers(db))

	// Checkout publik pelanggan tenant (Bagian 2B): tenant dari host, pembeli dari Google, workspace
	// per tenant-pembeli, rantai self-serve di scope tenant.
	crmTenantCheckoutHandler := crmhandler.NewTenantCheckoutHandler(crmservice.NewTenantCheckoutService(crmservice.TenantCheckoutDeps{
		Buyers:         googleBuyerAdapter{auth: authService},
		Workspaces:     tenantBuyerWorkspaces{db: db, onboarding: organizationOnboardingService},
		Products:       catalogProductService,
		ProductGate:    catalogProductService,
		Entitlements:   crmEntitlementChecker,
		Platforms:      selfServePlatformScopes,
		Chain:          selfServeSvc,
		Companies:      crmCompanyRepo,
		Links:          crmCompanySvc,
		WorkspaceLinks: crmCompanyRepo,
		Locker:         crmrepo.NewAdvisoryLocker(db),
	}), redisClient)

	mikrotikModule, err := buildMikrotik(cfg, db, mikrotikBuild{
		Accounts:    receivableModule.Accounts,
		Contacts:    crmContactSvc,
		Products:    catalogProductService,
		Listeners:   receivableModule.Listeners,
		PayLinks:    receivableModule.Invoices,
		Issuer:      receivableIssuer{repo: crmrepo.NewQuotationIssuerRepository(db)},
		Features:    crmEntitlementChecker,
		RateCounter: redisClient,
		OnboardCRM: mikrotikOnboardingCRM{
			contacts: crmContactSvc, duplicates: crmContactRepo, deals: crmDealSvc, pipelines: crmPipelineRepo,
			quotations: crmQuotationSvc, salesOrders: crmSalesOrderSvc, soFinder: crmSalesOrderRepo,
			accounts: receivableModule.Accounts, contracts: receivableModule.Contracts,
		},
		OnboardPermissions: mikrotikOnboardingPermissions{checker: permService},
		Quota:              crmQuotaEnforcer,
	})
	if err != nil {
		return nil, fmt.Errorf("build mikrotik: %w", err)
	}

	// Receivable must not import mikrotik: the public invoice page gets the
	// recovery stage through this port.
	receivableModule.PublicHandler.WithProvisioning(mikrotikModule.Provisioning)

	router, err := newRouter(Dependencies{
		Config:                           cfg,
		Logger:                           log,
		DB:                               db,
		Redis:                            redisClient,
		NotificationHandler:              notificationHandler,
		NotificationLogHandler:           logHandler,
		NotificationPreferenceHandler:    preferenceHandler,
		NotificationTemplateHandler:      templateHandler,
		NotificationVariableHandler:      variableHandler,
		PermissionHandler:                permHandler,
		PlatformProductHandler:           platformProductHandler,
		DokuWebhookHandler:               dokuWebhookHandler,
		DomainRegistrarHandler:           domainRegistrarHandler,
		TalentHandler:                    talentHandler,
		OrganizationDomainHandler:        organizationDomainHandler,
		OrganizationDomainTLSHandler:     organizationDomainTLSHandler,
		OrganizationEntitlementHandler:   organizationEntitlementHandler,
		OrganizationImpersonationHandler: organizationImpersonationHandler,
		OrganizationOnboardingHandler:    organizationOnboardingHandler,
		OrganizationPlatformHandler:      organizationPlatformHandler,
		OrganizationSelfHandler:          organizationSelfHandler,
		OrganizationSwitchHandler:        organizationSwitchHandler,
		UserAuthHandler:                  authHandler,
		UserHandler:                      userHandler,
		LandingAdminPageHandler:          landingAdminPageHandler,
		LandingActivationHandler:         landingActivationHandler,
		LandingActivationInvoicesHandler: landingActivationInvoicesHandler,
		LandingAdminSectionHandler:       landingAdminSectionHandler,
		LandingAdminDocumentHandler:      landingAdminDocumentHandler,
		LandingAdminPageTemplateHandler:  landingAdminPageTemplateHandler,
		LandingAdminBrandingHandler:      landingAdminBrandingHandler,
		LandingAdminDomainHandler:        landingAdminDomainHandler,
		LandingAdminFormHandler:          landingAdminFormHandler,
		LandingAdminSubmissionHandler:    landingAdminSubmissionHandler,
		PublicLandingHandler:             publicLandingHandler,
		PublicSEOHandler:                 publicSEOHandler,
		LandingAdminCTAHandler:           landingAdminCTAHandler,
		LandingAdminTemplateHandler:      landingAdminTemplateHandler,
		LandingAdminMediaHandler:         landingAdminMediaHandler,
		MediaStorage:                     mediaStorage,
		LandingAdminNavigationHandler:    landingAdminNavigationHandler,
		LandingAdminPricingHandler:       landingAdminPricingHandler,
		LandingAdminRevisionHandler:      landingAdminRevisionHandler,
		LandingAdminScheduleHandler:      landingAdminScheduleHandler,
		LandingAdminIntegrationHandler:   landingAdminIntegrationHandler,
		CRMEntitlementChecker:            crmEntitlementChecker,
		CRMCompanyHandler:                crmCompanyHandler,
		CRMContactHandler:                crmContactHandler,
		CRMLeadHandler:                   crmLeadHandler,
		CRMLeadAttachmentHandler:         crmLeadAttachmentHandler,
		CRMContactAttachmentHandler:      crmContactAttachmentHandler,
		MailboxHandler:                   mailboxHandler,
		CatalogProductHandler:            catalogProductHandler,
		CatalogCategoryHandler:           catalogCategoryHandler,
		CatalogFeatureHandler:            catalogFeatureHandler,
		CatalogPackageHandler:            catalogPackageHandler,
		CatalogPublicListingHandler:      catalogPublicListingHandler,
		CRMLeadDashboardHandler:          crmLeadDashboardHandler,
		CRMSettingsHandler:               crmSettingsHandler,
		CRMMemberHandler:                 crmMemberHandler,
		CRMPipelineHandler:               crmPipelineHandler,
		CRMDealHandler:                   crmDealHandler,
		CRMActivityHandler:               crmActivityHandler,
		CRMQuotationHandler:              crmQuotationHandler,
		CRMSalesOrderHandler:             crmSalesOrderHandler,
		CRMDealOrdersHandler:             crmDealOrdersHandler,
		ReceivableContractHandler:        receivableModule.ContractHandler,
		ReceivableArrearsHandler:         receivableModule.ArrearsHandler,
		ReceivableOverviewHandler:        receivableModule.OverviewHandler,
		ReceivableSettlementHandler:      receivableModule.SettlementHandler,
		ReceivablePayoutHandler:          receivableModule.PayoutHandler,
		CRMPublicQuotationHandler:        crmPublicQuotationHandler,
		CRMSelfServeHandler:              crmSelfServeHandler,
		CRMTenantCheckoutHandler:         crmTenantCheckoutHandler,
		ReceivableAccountHandler:         receivableModule.AccountHandler,
		MikrotikRouterHandler:            mikrotikModule.Router,
		MikrotikVPNHandler:               mikrotikModule.VPN,
		MikrotikVPNHubHandler:            mikrotikModule.VPNHub,
		MikrotikSetupHandler:             mikrotikModule.Setup,
		MikrotikSecretHandler:            mikrotikModule.Secret,
		MikrotikSecretOnboardingHandler:  mikrotikModule.SecretOnboarding,
		MikrotikPolicyHandler:            mikrotikModule.Policy,
		MikrotikTaskHandler:              mikrotikModule.Task,
		MikrotikOnboardingHandler:        mikrotikModule.Onboarding,
		MikrotikControlHandler:           mikrotikModule.Control,
		MikrotikPreviewHandler:           mikrotikModule.Preview,
		MikrotikActivityHandler:          mikrotikModule.Activity,
		MikrotikRateCounter:              redisClient,
		MikrotikPublicHandler:            mikrotikModule.Public,
		ReceivableInvoiceHandler:         receivableModule.InvoiceHandler,
		ReceivablePaymentHandler:         receivableModule.PaymentHandler,
		ReceivableSettingsHandler:        receivableModule.SettingsHandler,
		ReceivablePublicInvoiceHandler:   receivableModule.PublicHandler,
		CRMIntegrationHandler:            crmIntegrationHandler,
		WhatsAppEntitlementChecker:       crmEntitlementChecker,
		WhatsAppSessionHandler:           whatsappSessionHandler,
		WhatsAppWebhookHandler:           whatsappWebhookHandler,
		WhatsAppConversationHandler:      whatsappConversationHandler,
		AdminAssetHandler:                adminAssetHandler,
		PlatformAssetHandler:             platformAssetHandler,
		PlatformFinanceCoAHandler:        platformFinanceCoAHandler,
		PlatformFinanceJournalHandler:    platformFinanceJournalHandler,
		PlatformFinanceReportHandler:     platformFinanceReportHandler,
		PlatformFinanceCashBankHandler:   platformFinanceCashBankHandler,
		PlatformMailHandler:              platformMailHandler,
		PlatformFinanceARAPHandler:       platformFinanceARAPHandler,
		PlatformFinanceFixedAssetHandler: platformFinanceFixedAssetHandler,
		PlatformFinanceTaxHandler:        platformFinanceTaxHandler,
		PermissionChecker:                permService,
		Authenticator:                    authService,
		OrganizationResolver:             organizationResolver,
		PublicHostResolver:               publicHostResolver,
		SocialHandlers:                   socialMod.Handlers,
		MessagingHandlers:                messagingMod.Handlers,
		InboxHandlers:                    messagingMod.InboxHandlers,
		RegionHandlers:                   regionMod.Handlers,
	})
	if err != nil {
		return nil, fmt.Errorf("configure trusted proxies: %w", err)
	}

	server := &http.Server{
		Addr:         cfg.App.Address(),
		Handler:      router,
		ReadTimeout:  time.Duration(cfg.HTTP.ReadTimeoutSeconds) * time.Second,
		WriteTimeout: time.Duration(cfg.HTTP.WriteTimeoutSeconds) * time.Second,
		IdleTimeout:  time.Duration(cfg.HTTP.IdleTimeoutSeconds) * time.Second,
	}

	return &App{
		config: cfg,
		logger: log,
		db:     db,
		redis:  redisClient,
		router: router,
		server: server,
	}, nil
}

// buildMediaStorage memilih provider storage sesuai cfg.Driver. Default "local".
func buildMediaStorage(cfg config.StorageConfig) (storage.MediaStorage, error) {
	switch cfg.Driver {
	case "", "local":
		return storage.NewLocalProvider(cfg.LocalPath)
	case "s3":
		return storage.NewS3Provider(storage.S3Config{
			Endpoint:      cfg.S3Endpoint,
			Region:        cfg.S3Region,
			Bucket:        cfg.S3Bucket,
			AccessKey:     cfg.S3AccessKey,
			SecretKey:     cfg.S3SecretKey,
			UsePathStyle:  cfg.S3UsePathStyle,
			PresignExpiry: cfg.S3PresignExpiry,
		})
	default:
		return nil, fmt.Errorf("unknown storage driver %q", cfg.Driver)
	}
}

// NewAssetService builds a standalone asset service from just config/db/log
// — everything internal/app's own big constructor needs to wire it inline,
// factored out so cmd/worker (mail sync's attachment storage) can build the
// same thing without duplicating it.
func NewAssetService(cfg config.Config, db *database.Pool, log *slog.Logger) (assetservice.AssetService, error) {
	mediaStorage, err := buildMediaStorage(cfg.Storage)
	if err != nil {
		return nil, err
	}
	return assetservice.NewAssetService(
		assetrepo.NewAssetRepository(db),
		landingrepo.NewMediaRepository(db),
		assetservice.WithAssetObjectStorage(mediaStorage),
		assetservice.WithAssetEntitlementFinder(organizationrepo.NewEntitlementRepository(db)),
		assetservice.WithAssetLogger(log),
		assetservice.WithAssetPublicBaseURL(cfg.App.URL),
	), nil
}

func Run(ctx context.Context) error {
	app, err := New(ctx)
	if err != nil {
		return err
	}
	app.logger.Info("starting server", "addr", app.server.Addr, "env", app.config.App.Env, "version", app.config.App.Version)
	return app.serve(ctx)
}

func (a *App) cleanup() {
	if a.redis != nil {
		_ = a.redis.Close()
	}
	if a.db != nil {
		a.db.Close()
	}
}

// entitlementAPIFacade combines the entitlement API service with the summary
// service so one value satisfies the handler's OrganizationEntitlementService.
type entitlementAPIFacade struct {
	*organizationservice.EntitlementAPIService
	*organizationservice.EntitlementSummaryService
}
