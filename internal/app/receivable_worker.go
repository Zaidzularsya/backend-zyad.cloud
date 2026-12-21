package app

import (
	"fmt"
	"log/slog"

	"zyad.cloud/internal/config"
	"zyad.cloud/internal/core/notification/mailsender"
	notificationpublisher "zyad.cloud/internal/core/notification/publisher"
	notificationrepo "zyad.cloud/internal/core/notification/repository"
	permissionrepo "zyad.cloud/internal/core/permission/repository"
	permissionservice "zyad.cloud/internal/core/permission/service"
	catalogrepo "zyad.cloud/internal/modules/catalog/repository"
	catalogservice "zyad.cloud/internal/modules/catalog/service"
	crmrepo "zyad.cloud/internal/modules/crm/repository"
	crmservice "zyad.cloud/internal/modules/crm/service"
	landingrepo "zyad.cloud/internal/modules/landing/repository"
	mailboxrepo "zyad.cloud/internal/modules/mailbox/repository"
	mailboxservice "zyad.cloud/internal/modules/mailbox/service"
	organizationrepo "zyad.cloud/internal/modules/organization/repository"
	organizationservice "zyad.cloud/internal/modules/organization/service"
	productrepo "zyad.cloud/internal/modules/product/repository"
	receivablerepo "zyad.cloud/internal/modules/receivable/repository"
	receivableservice "zyad.cloud/internal/modules/receivable/service"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/mail"
	"zyad.cloud/internal/shared/publiclink"
)

// NewReceivableBillingRunner merakit job billing run per jam (cmd/worker saja). Service invoice dirakit
// sama seperti di API karena penerbitan memakai PDF, link publik, dan kirim otomatis (email/WhatsApp);
// bedanya worker tidak punya Redis, sehingga WhatsApp berjalan tanpa rate limiter dan tanpa realtime bus.
// Mengembalikan galat bila storage tenant belum dikonfigurasi (PDF snapshot butuh asset store).
func NewReceivableBillingRunner(cfg config.Config, db *database.Pool, log *slog.Logger) (*receivableservice.BillingRunner, error) {
	module, err := newWorkerReceivableModule(cfg, db, log)
	if err != nil {
		return nil, err
	}

	// Billing run mengakhiri contract; listener CRM mencabut akses workspace-nya.
	access := withBillingSuspend(newCRMTenantAccess(db, module.Invoices, module.Contracts, workerDefaultAccess(cfg, db)), cfg, db, module.Invoices)
	module.Listeners.Add(crmservice.NewReceivableListener(crmrepo.NewSalesOrderRepository(db), nil, nil).
		WithTenantAccess(access).WithReactivation(access, cfg.SelfServe.GraceDays))
	run := receivableservice.NewBillingRun(receivablerepo.NewContractRepository(db), module.Invoices, receivablerepo.NewSettingsRepository(db), module.Listeners, nil)
	scopes := organizationservice.NewWorkerResolver(organizationrepo.NewOrganizationRepository(db), receivableservice.BillingRunWorkerIdentity)
	return receivableservice.NewBillingRunner(receivableOrgLister{repo: organizationrepo.NewOrganizationRepository(db)}, scopes, run), nil
}

// newWorkerReceivableModule merakit modul receivable untuk worker (lihat NewReceivableBillingRunner).
func newWorkerReceivableModule(cfg config.Config, db *database.Pool, log *slog.Logger) (receivableModule, error) {
	b, err := newWorkerReceivableBuild(cfg, db, log)
	if err != nil {
		return receivableModule{}, err
	}
	return buildReceivable(b), nil
}

// newWorkerReceivableBuild merakit dependensi modul receivable untuk worker. Dipisah dari
// newWorkerReceivableModule supaya job lain (isolir Mikrotik) memakai kanal kirim yang sama.
func newWorkerReceivableBuild(cfg config.Config, db *database.Pool, log *slog.Logger) (receivableBuild, error) {
	assetSvc, err := NewAssetService(cfg, db, log)
	if err != nil {
		return receivableBuild{}, fmt.Errorf("receivable worker: asset storage: %w", err)
	}

	leadRepo, contactRepo, activityRepo := crmrepo.NewLeadRepository(db), crmrepo.NewContactRepository(db), crmrepo.NewActivityRepository(db)
	mailboxRepo, messageRepo := mailboxrepo.NewMailboxRepository(db), mailboxrepo.NewMessageRepository(db)
	mailboxSvc := mailboxservice.NewMailboxService(mailboxRepo, messageRepo, assetSvc, mailboxservice.MailboxServiceOptions{
		SecretKey: cfg.App.Secret, AllowPrivateHosts: cfg.Mail.MailboxAllowPrivateHosts,
		MicrosoftOAuth: NewMicrosoftMailOAuth(cfg),
	})
	messageSvc := mailboxservice.NewMessageService(mailboxRepo, messageRepo, assetSvc,
		mailboxservice.NewCRMGateway(leadRepo, contactRepo, activityRepo),
		mailboxservice.MessageServiceOptions{
			SecretKey: cfg.App.Secret, AllowPrivateHosts: cfg.Mail.MailboxAllowPrivateHosts,
			MicrosoftOAuth: NewMicrosoftMailOAuth(cfg), Log: log,
		})

	entitlements := organizationservice.NewEntitlementService(organizationrepo.NewEntitlementRepository(db))
	guard := organizationservice.NewEntitlementGuard(
		entitlements,
		organizationservice.WithOrganizationTypeResolver(organizationrepo.NewOrganizationRepository(db)),
	)

	// Resolver pengirim Tagihan sendiri: worker tidak berbagi cache dengan API, jadi perubahan
	// pengirim berlaku setelah TTL cache resolver.
	billingSenders := mailsender.NewResolver(mailsender.NewRepository(db.Pool), mail.NewMailerFromConfig(cfg.Mail), cfg.App.Secret, cfg.Mail.MailboxAllowPrivateHosts)

	return receivableBuild{
		DB: db, Assets: assetSvc, Links: publiclink.NewService(publiclink.NewRepository(db), cfg.App.Secret),
		Mailboxes: mailboxSvc, Messages: messageSvc,
		WhatsApp:     NewWhatsAppConversationService(cfg, db, nil, nil, log),
		Entitlements: entitlementChecker{guard: guard},
		Permissions:  permissionservice.New(permissionrepo.New(db)),
		Publisher:    notificationpublisher.NewOutboxPublisher(notificationrepo.NewOutboxRepository(db), cfg.Notification.MaxAttempts),
		Members:      crmrepo.NewMemberRepository(db), Issuers: crmrepo.NewQuotationIssuerRepository(db),
		AppName: cfg.App.Name, FrontendURL: cfg.App.FrontendURL, NotificationLocale: cfg.Notification.DefaultLocale,
		ActivationInvoices: activationInvoiceChecker{activations: landingrepo.NewActivationRepository(db)},
		BillingSenders:     billingSenders, Organizations: organizationrepo.NewOrganizationRepository(db),
	}, nil
}

// workerDefaultAccess mengembalikan paket gratis saat contract berakhir lewat billing run.
func workerDefaultAccess(cfg config.Config, db *database.Pool) defaultAccessProvisioner {
	return defaultAccessProvisioner{
		scopes: newPlatformScopeResolver(organizationrepo.NewOrganizationRepository(db)),
		products: catalogservice.NewProductService(catalogrepo.NewProductRepository(db),
			catalogFeatureRegistry{features: productrepo.NewFeatureRepository(db)}),
		features: catalogFeatureRegistry{features: productrepo.NewFeatureRepository(db)},
		writer:   organizationservice.NewContractEntitlementService(organizationrepo.NewEntitlementRepository(db)),
		kinds:    organizationKinds{db: db},
		sku:      cfg.SelfServe.FreeProductSKU,
	}
}
