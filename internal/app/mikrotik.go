package app

import (
	"time"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/config"
	"zyad.cloud/internal/core/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
	mailboxrepo "zyad.cloud/internal/modules/mailbox/repository"
	mikrotikhandler "zyad.cloud/internal/modules/mikrotik/handler"
	mikrotikrepo "zyad.cloud/internal/modules/mikrotik/repository"
	mikrotikservice "zyad.cloud/internal/modules/mikrotik/service"
	receivablerepo "zyad.cloud/internal/modules/receivable/repository"
	receivableservice "zyad.cloud/internal/modules/receivable/service"
	warepo "zyad.cloud/internal/modules/whatsapp/repository"
	"zyad.cloud/internal/platform/database"
)

// mikrotikModule groups the handlers built by buildMikrotik.
type mikrotikModule struct {
	Router *mikrotikhandler.RouterHandler
	Setup  *mikrotikhandler.SetupHandler
	Secret *mikrotikhandler.SecretHandler
	// SecretOnboarding runs the customer onboarding from one PPP secret.
	SecretOnboarding *mikrotikhandler.SecretOnboardingHandler
	Policy           *mikrotikhandler.PolicyHandler
	Task             *mikrotikhandler.TaskHandler
	// Onboarding serves the setup checklist and per-customer isolir status.
	Onboarding *mikrotikhandler.OnboardingHandler
	// Control serves the tenant control center (mode, grace days, pilot, restore all).
	Control *mikrotikhandler.ControlHandler
	// Preview serves the isolation candidate preview and its CSV export.
	Preview *mikrotikhandler.PreviewHandler
	// Activity serves the control center activity log.
	Activity *mikrotikhandler.ActivityHandler
	// VPN serves the tenant side of onboarding routers without a public IP; always
	// built, it reports enabled=false and refuses scripts while the flag is off.
	VPN *mikrotikhandler.VPNHandler
	// VPNHub serves the hub agent; nil unless MIKROTIK_VPN_ENABLED.
	VPNHub *mikrotikhandler.VPNHubHandler
	// Public serves the unauthenticated /public/isolir/* page; mount it ONLY on
	// the host-resolved public group.
	Public *mikrotikhandler.IsolirPublicHandler
	// Provisioning adapts the public service's recovery stage for the public
	// invoice page (wired into the receivable handler in app.go).
	Provisioning mikrotikProvisioningAdapter
	// publicDeps are the collaborators of the public service (kept so the
	// wiring test can assert none is nil).
	publicDeps mikrotikservice.PublicServiceDeps
}

// mikrotikBuild carries the cross-module services the adapters wrap.
type mikrotikBuild struct {
	Accounts mikrotikAccountSource
	Contacts mikrotikContactCreator
	Products mikrotikProductSource
	// Listeners is the receivable registry; the isolation engine registers
	// its invoice listener there when IsolationMode is not off.
	Listeners *receivableservice.Registry
	// Public isolir page collaborators (nil-safe until the page is hit).
	PayLinks    payLinker
	Issuer      mikrotikNotifIssuer
	Features    mikrotikPublicFeatures
	RateCounter middleware.RateCounter
	// Secret onboarding: the CRM chain adapter and the operator permission check.
	OnboardCRM         mikrotikservice.OnboardingCRM
	OnboardPermissions mikrotikservice.OnboardingPermissions
	// Quota enforces mikrotik.max_routers on direct and VPN router creation.
	Quota mikrotikservice.RouterQuotaEnforcer
}

// buildMikrotik assembles the Mikrotik module: repositories, production
// RouterOS client factory, services, cross-module adapters and HTTP handlers.
//
// With MIKROTIK_VPN_ENABLED the CA file is read here, so a missing or invalid
// file stops the API at startup. The worker never calls this function and does
// not need the CA file or the hub token.
func buildMikrotik(cfg config.Config, db *database.Pool, b mikrotikBuild) (mikrotikModule, error) {
	repo := mikrotikrepo.NewRouterRepository(db)
	svc := newMikrotikRouterService(cfg, db, repo)
	if b.Quota != nil {
		svc.SetQuotaEnforcer(b.Quota)
	}
	vpnCfg := cfg.Mikrotik.VPN
	caPEM := ""
	if vpnCfg.Enabled {
		var err error
		if caPEM, err = mikrotikservice.LoadVPNCA(vpnCfg.OpenVPNCAFile); err != nil {
			return mikrotikModule{}, err
		}
	}
	vpnSvc := mikrotikservice.NewVPNService(vpnCfg, caPEM, cfg.App.Secret, mikrotikrepo.NewVPNRepository(db), repo)
	if b.Quota != nil {
		vpnSvc.SetQuotaEnforcer(b.Quota)
	}
	var vpnHub *mikrotikhandler.VPNHubHandler
	if vpnCfg.Enabled {
		vpnHub = mikrotikhandler.NewVPNHubHandler(vpnSvc, vpnCfg.HubToken)
	}
	setup := mikrotikservice.NewSetupService(svc, repo, mikrotikrepo.NewAdvisoryLocker(db),
		mikrotikservice.SetupOptions{
			AllowREST: cfg.Mikrotik.SetupAllowREST,
			Defaults: mikrotikservice.SetupDefaults{
				PlatformHost: cfg.Mikrotik.SetupPlatformHost,
				PayHost:      cfg.Mikrotik.SetupPayHost,
				DokuBaseURL:  cfg.Doku.BaseURL,
				ExtraHosts:   cfg.Mikrotik.SetupExtraHosts,
			},
		})

	reader := newMikrotikReceivableReader(db)
	accounts := mikrotikAccountDirectory{accounts: b.Accounts}
	secretRepo := mikrotikrepo.NewSecretRepository(db)
	policyRepo := mikrotikrepo.NewPolicyRepository(db)
	secrets := mikrotikservice.NewSecretService(svc, secretRepo, repo, accounts,
		mikrotikContactProvisioner{contacts: b.Contacts, accounts: b.Accounts})
	policyDeps := mikrotikservice.PolicyDeps{
		Repo:     policyRepo,
		Accounts: accounts,
		Products: mikrotikProductCatalog{products: b.Products, inUse: reader},
		Usage:    reader,
		Audit:    repo,
	}

	// Isolation engine triggers (API process only: payments and pairing
	// happen here; the worker runs the reconciler and the task processor).
	// Mode off wires nothing, so existing flows are unchanged. All hooks are
	// set before serving.
	engineMode := mikrotikIsolationMode(cfg.Mikrotik.IsolationMode)
	controlRepo := mikrotikrepo.NewControlRepository(db)
	taskRepo := mikrotikrepo.NewTaskRepository(db)
	var eval *mikrotikservice.Evaluator
	if engineMode != mikrotikservice.ModeOff {
		eval = mikrotikservice.NewEvaluator(mikrotikservice.EvaluatorDeps{
			Source: reader, Policy: policyRepo, Secrets: secretRepo, Tasks: taskRepo, Mode: engineMode,
			Control: controlRepo,
		})
		policyDeps.OnChange = mikrotikEvaluateHook(eval, "customer_policy_changed")
		secrets.SetOnChange(mikrotikEvaluateHook(eval, "secret_pairing_changed"))
		registerMikrotikInvoiceListener(engineMode, b.Listeners, mikrotikservice.NewInvoiceListener(reader, eval))
	}
	policy := mikrotikservice.NewPolicyService(policyDeps)
	preview := mikrotikservice.NewPreviewService(reader, controlRepo, nil)
	onboarding := mikrotikservice.NewOnboardingService(
		mikrotikrepo.NewOnboardingRepository(db), mikrotikSenderSettings{settings: receivablerepo.NewSettingsRepository(db)})
	onboarding.SetPendingReader(preview)
	publicAdapter := newMikrotikPublicAdapter(secretRepo, reader, b.Accounts,
		receivablerepo.NewSettingsRepository(db), b.PayLinks, b.Issuer, b.Features,
		warepo.NewSessionRepository(db), mailboxrepo.NewMailboxRepository(db))
	publicDeps := mikrotikservice.PublicServiceDeps{
		Directory: publicAdapter, Secrets: secretRepo, Overdue: reader, PayLinks: publicAdapter,
		Profile: publicAdapter, Gate: publicAdapter, Tasks: taskRepo,
		// Read directly (not via eval, which is nil while the engine is off).
		Control: controlRepo, Policy: policyRepo,
	}
	publicSvc := mikrotikservice.NewPublicService(publicDeps)
	return mikrotikModule{
		VPN:          mikrotikhandler.NewVPNHandler(vpnSvc, svc),
		VPNHub:       vpnHub,
		publicDeps:   publicDeps,
		Provisioning: newMikrotikProvisioningAdapter(publicSvc, publicAdapter, publicAdapter, time.Now),
		Public:       mikrotikhandler.NewIsolirPublicHandler(publicSvc, b.RateCounter),
		Router:       mikrotikhandler.NewRouterHandler(svc),
		Setup:        mikrotikhandler.NewSetupHandler(setup),
		Secret: mikrotikhandler.NewSecretHandler(mikrotikSecretFacade{
			SecretService: secrets,
			SuggestionService: mikrotikservice.NewSuggestionService(svc, secretRepo, accounts,
				mikrotikrepo.NewSuggestionRepository(db), mikrotikrepo.NewAdvisoryLocker(db)),
		}),
		SecretOnboarding: mikrotikhandler.NewSecretOnboardingHandler(mikrotikservice.NewSecretOnboardingService(
			secrets, b.OnboardCRM, policyDeps.Products, b.OnboardPermissions,
			mikrotikservice.NewOnboardingStore(mikrotikrepo.NewSecretOnboardingRepository(db)), mikrotikrepo.NewAdvisoryLocker(db))),
		Policy:     mikrotikhandler.NewPolicyHandler(policy),
		Task:       mikrotikhandler.NewTaskHandler(mikrotikservice.NewTaskService(taskRepo, secretRepo, repo)),
		Onboarding: mikrotikhandler.NewOnboardingHandler(onboarding),
		// eval is nil while the engine is off; the service then refuses pilot tests.
		Control: mikrotikhandler.NewControlHandler(mikrotikservice.NewControlService(mikrotikservice.ControlDeps{
			Control: controlRepo, Secrets: secretRepo, Tasks: taskRepo, Accounts: accounts, Audit: repo, Evaluator: eval, Profile: publicAdapter,
		}, engineMode)),
		Preview: mikrotikhandler.NewPreviewHandler(preview),
		Activity: mikrotikhandler.NewActivityHandler(mikrotikservice.NewActivityService(
			mikrotikrepo.NewActivityRepository(db), reader)),
	}, nil
}

// newMikrotikRouterService builds the RouterService for both the API and the
// worker. The VPN reader is attached regardless of MIKROTIK_VPN_ENABLED: routers
// created earlier keep their /32 dial permission when the flag is turned off.
func newMikrotikRouterService(cfg config.Config, db *database.Pool, repo mikrotikrepo.RouterRepository) *mikrotikservice.RouterService {
	svc := mikrotikservice.NewRouterService(
		repo,
		mikrotikservice.NewPlatformClientFactory(),
		cfg.App.Secret,
		cfg.Mikrotik.AllowedPrivateCIDRs,
	)
	svc.SetVPNReader(mikrotikrepo.NewVPNRepository(db))
	return svc
}

// mikrotikSecretFacade presents the secret and suggestion services as the one
// service interface the secret handler expects.
type mikrotikSecretFacade struct {
	*mikrotikservice.SecretService
	*mikrotikservice.SuggestionService
}

// Every call that logs in to a tenant router (create, update, check, setup/*)
// is limited per organization: each one is a login attempt against a
// tenant-chosen host (credential oracle, the router may blacklist the platform
// IP) and can hold a socket for many seconds.
const (
	mikrotikProbeLimit       = 20
	mikrotikProbeLimitWindow = time.Minute
)

// Live router stats (dashboard polling) get their own, smaller bucket so they
// neither starve nor are starved by the probe bucket.
const (
	mikrotikStatsLimit       = 10
	mikrotikStatsLimitWindow = time.Minute
)

// registerMikrotikRoutes mounts /app/mikrotik under the authenticated group.
// Tenant rules match CRM/receivable and the whole group is gated by the
// mikrotik.enabled entitlement. Order per route: tenant + entitlement guards,
// then the per-organization rate limit (router-contacting routes only), then
// the permission check. Kept separate from newRouter so the gates can be tested
// without the full dependency graph.
func registerMikrotikRoutes(protected *gin.RouterGroup, deps Dependencies) {
	if deps.MikrotikRouterHandler == nil {
		return
	}
	group := protected.Group("/app/mikrotik")
	group.Use(
		middleware.RequireActiveTenant(),
		middleware.RequireCustomerOrPlatformTenant(),
		middleware.RequireEntitlement(deps.CRMEntitlementChecker, "mikrotik.enabled"),
	)
	// Fail open when no counter is configured or Redis errors (middleware behavior).
	orgKey := func(c *gin.Context) string {
		if tc, ok := coretenant.FromContext(c.Request.Context()); ok {
			return tc.OrganizationID()
		}
		return "unknown"
	}
	probeLimit := middleware.RateLimit(deps.MikrotikRateCounter, "rl:mikrotik:org:", mikrotikProbeLimit, mikrotikProbeLimitWindow, orgKey)
	statsLimit := middleware.RateLimit(deps.MikrotikRateCounter, "rl:mikrotik:stats:org:", mikrotikStatsLimit, mikrotikStatsLimitWindow, orgKey)
	deps.MikrotikRouterHandler.RegisterRoutes(group, deps.PermissionChecker, probeLimit, statsLimit)
	if deps.MikrotikVPNHandler != nil {
		deps.MikrotikVPNHandler.RegisterRoutes(group, deps.PermissionChecker, probeLimit)
	}
	if deps.MikrotikSetupHandler != nil {
		deps.MikrotikSetupHandler.RegisterRoutes(group, deps.PermissionChecker, probeLimit)
	}
	if deps.MikrotikSecretHandler != nil {
		deps.MikrotikSecretHandler.RegisterRoutes(group, deps.PermissionChecker, probeLimit)
	}
	if deps.MikrotikSecretOnboardingHandler != nil {
		deps.MikrotikSecretOnboardingHandler.RegisterRoutes(group, deps.PermissionChecker, probeLimit)
	}
	if deps.MikrotikPolicyHandler != nil {
		deps.MikrotikPolicyHandler.RegisterRoutes(group, deps.PermissionChecker, probeLimit)
	}
	if deps.MikrotikTaskHandler != nil {
		deps.MikrotikTaskHandler.RegisterRoutes(group, deps.PermissionChecker, probeLimit)
	}
	if deps.MikrotikOnboardingHandler != nil {
		deps.MikrotikOnboardingHandler.RegisterRoutes(group, deps.PermissionChecker, probeLimit)
	}
	if deps.MikrotikControlHandler != nil {
		deps.MikrotikControlHandler.RegisterRoutes(group, deps.PermissionChecker, probeLimit)
	}
	if deps.MikrotikPreviewHandler != nil {
		deps.MikrotikPreviewHandler.RegisterRoutes(group, deps.PermissionChecker, probeLimit)
	}
	if deps.MikrotikActivityHandler != nil {
		deps.MikrotikActivityHandler.RegisterRoutes(group, deps.PermissionChecker, probeLimit)
	}
}
