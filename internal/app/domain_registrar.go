package app

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"zyad.cloud/internal/config"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
	domainregistrarhandler "zyad.cloud/internal/modules/domainregistrar/handler"
	domainregistrarrepo "zyad.cloud/internal/modules/domainregistrar/repository"
	domainregistrarservice "zyad.cloud/internal/modules/domainregistrar/service"
	organizationmodel "zyad.cloud/internal/modules/organization/model"
	organizationrepo "zyad.cloud/internal/modules/organization/repository"
	receivabledomain "zyad.cloud/internal/modules/receivable/domain"
	receivableservice "zyad.cloud/internal/modules/receivable/service"
	"zyad.cloud/internal/platform/cloudflaredns"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/idcloudhost"
	"zyad.cloud/internal/shared/pricing"
)

func buildIDCloudHostClient(cfg config.DomainRegistrarConfig) idcloudhost.Client {
	if cfg.Driver == "idcloudhost" && strings.TrimSpace(cfg.IDCloudHostAPIKey) != "" {
		return idcloudhost.NewHTTPClient(idcloudhost.Config{
			BaseURL:        cfg.IDCloudHostBaseURL,
			APIKey:         cfg.IDCloudHostAPIKey,
			WebhookSecret:  cfg.IDCloudHostWebhookSecret,
			TimeoutSeconds: cfg.HTTPTimeoutSeconds,
		})
	}
	return idcloudhost.NewMockClient(cfg.MockInitialBalanceIDR)
}

func buildCloudflareDNSClient(cfg config.DomainRegistrarConfig) cloudflaredns.Client {
	if cfg.CloudflareDNSDriver == "cloudflare" && strings.TrimSpace(cfg.CloudflareAPIToken) != "" {
		return cloudflaredns.NewHTTPClient(cloudflaredns.Config{
			BaseURL:        cfg.CloudflareBaseURL,
			APIToken:       cfg.CloudflareAPIToken,
			AccountID:      cfg.CloudflareAccountID,
			TimeoutSeconds: cfg.HTTPTimeoutSeconds,
		})
	}
	return cloudflaredns.NewMockClient()
}

// domainRegistrarBilling issues platform-organization receivable invoices (DOKU checkout)
// for tenant domain purchase and renewal orders.
type domainRegistrarBilling struct {
	platformOrgID string
	accounts      receivableservice.AccountService
	invoices      receivableservice.InvoiceService
	settlements   receivableservice.SettlementService
}

func (b domainRegistrarBilling) platformScope() (coretenant.Scope, error) {
	if strings.TrimSpace(b.platformOrgID) == "" {
		return coretenant.Scope{}, fmt.Errorf("platform organization id is not configured")
	}
	tctx, err := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
		OrganizationID:     b.platformOrgID,
		OrganizationSlug:   "platform",
		OrganizationType:   coretenant.OrganizationTypePlatform,
		OrganizationStatus: coretenant.OrganizationStatusActive,
		DataPlacement:      coretenant.DataPlacementShared,
		ResolutionSource:   coretenant.ResolutionSourceWorker,
	})
	if err != nil {
		return coretenant.Scope{}, err
	}
	return coretenant.NewScope(tctx)
}

func (b domainRegistrarBilling) VoidInvoice(ctx context.Context, invoiceID, reason, actorUserID string) error {
	if b.invoices == nil || strings.TrimSpace(invoiceID) == "" {
		return nil
	}
	scope, err := b.platformScope()
	if err != nil {
		return err
	}
	if strings.TrimSpace(reason) == "" {
		reason = "Pesanan domain dibatalkan"
	}
	_, err = b.invoices.Void(ctx, scope, strings.TrimSpace(invoiceID), strings.TrimSpace(reason), actorUserID)
	return err
}

func (b domainRegistrarBilling) CreditTenantBalance(ctx context.Context, tenantOrgID string, amountIDR int64, note, actorUserID string) (string, error) {
	if b.settlements == nil {
		return "", fmt.Errorf("settlement service is not configured")
	}
	if amountIDR <= 0 {
		return "", fmt.Errorf("refund amount must be positive")
	}
	entry, err := b.settlements.Record(ctx, strings.TrimSpace(tenantOrgID), receivableservice.SettlementEntryInput{
		Kind:   "adjustment",
		Amount: fmt.Sprintf("%d.00", amountIDR),
		Note:   strings.TrimSpace(note),
	}, actorUserID)
	if err != nil {
		return "", err
	}
	return entry.ID, nil
}

func (b domainRegistrarBilling) IssueInvoice(
	ctx context.Context,
	req domainregistrarservice.InvoiceRequest,
	actorUserID string,
) (domainregistrarservice.IssuedInvoice, error) {
	if strings.TrimSpace(b.platformOrgID) == "" {
		return domainregistrarservice.IssuedInvoice{}, fmt.Errorf("platform organization id is not configured")
	}
	tctx, err := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
		OrganizationID:     b.platformOrgID,
		OrganizationSlug:   "platform",
		OrganizationType:   coretenant.OrganizationTypePlatform,
		OrganizationStatus: coretenant.OrganizationStatusActive,
		DataPlacement:      coretenant.DataPlacementShared,
		ResolutionSource:   coretenant.ResolutionSourceWorker,
	})
	if err != nil {
		return domainregistrarservice.IssuedInvoice{}, err
	}
	scope, err := coretenant.NewScope(tctx)
	if err != nil {
		return domainregistrarservice.IssuedInvoice{}, err
	}
	account, err := b.accounts.Create(ctx, scope, receivableservice.AccountInput{
		Name:  req.BuyerName,
		Email: req.BuyerEmail,
		Phone: req.BuyerPhone,
	}, actorUserID)
	if err != nil {
		return domainregistrarservice.IssuedInvoice{}, err
	}
	due := req.DueAt.UTC()
	inv, err := b.invoices.CreateAndIssue(ctx, scope, receivableservice.InvoiceInput{
		AccountID:      account.ID,
		SourceType:     receivabledomain.SourceManual,
		SourceID:       req.OrderID,
		IdempotencyKey: "dom-" + req.OrderID,
		DueDate:        &due,
		Lines: []receivableservice.LineInput{{
			LineInput: pricing.LineInput{
				Description: req.Description,
				Quantity:    "1",
				UnitPrice:   fmt.Sprintf("%d.00", req.AmountIDR),
			},
		}},
	}, actorUserID)
	if err != nil {
		return domainregistrarservice.IssuedInvoice{}, err
	}
	payURL, _, err := b.invoices.Link(ctx, scope, inv.ID, actorUserID)
	if err != nil {
		return domainregistrarservice.IssuedInvoice{InvoiceID: inv.ID}, err
	}
	return domainregistrarservice.IssuedInvoice{
		InvoiceID:  inv.ID,
		PaymentURL: payURL,
	}, nil
}

// domainRegistrarReceivableListener bridges DOKU/receivable InvoicePaid events
// into the domainregistrar provisioning flow.
type domainRegistrarReceivableListener struct {
	svc    *domainregistrarservice.Service
	logger *slog.Logger
}

func (l domainRegistrarReceivableListener) InvoicePaid(ctx context.Context, _ coretenant.Scope, inv receivableservice.InvoiceRef) {
	if l.svc == nil {
		return
	}
	if err := l.svc.HandleInvoicePaid(ctx, inv.ID); err != nil && l.logger != nil {
		l.logger.Warn("domain registrar InvoicePaid handling failed", "invoice_id", inv.ID, "error", err)
	}
}

func (l domainRegistrarReceivableListener) InvoicePaidReplay(ctx context.Context, scope coretenant.Scope, inv receivableservice.InvoiceRef) {
	l.InvoicePaid(ctx, scope, inv)
}

func (domainRegistrarReceivableListener) ContractCreated(context.Context, coretenant.Scope, receivableservice.ContractRef) {
}

func (domainRegistrarReceivableListener) ContractEnded(context.Context, coretenant.Scope, receivableservice.ContractRef) {
}

var _ receivableservice.Listener = domainRegistrarReceivableListener{}

// orgDomainProvisionedAttacher activates a registrar-purchased custom domain
// directly inside organization_domains so Caddy On-Demand TLS serves HTTPS
// without manual TXT verification.
type orgDomainProvisionedAttacher struct {
	repo *organizationrepo.DomainRepository
}

func (a orgDomainProvisionedAttacher) AttachProvisionedDomain(ctx context.Context, orgID, host, actorUserID string) (string, error) {
	if a.repo == nil {
		return "", nil
	}
	cleanHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	existing, _, err := a.repo.ListByOrganization(ctx, orgID, organizationrepo.DomainListFilter{
		Type:  organizationmodel.DomainTypeCustom,
		Limit: 100,
	})
	var dom organizationmodel.OrganizationDomain
	found := false
	if err == nil {
		for _, d := range existing {
			if strings.EqualFold(d.CanonicalHost, cleanHost) {
				dom = d
				found = true
				break
			}
		}
	}

	now := time.Now().UTC()
	if !found {
		dom, err = a.repo.Create(ctx, organizationrepo.CreateDomainParams{
			OrganizationID: orgID,
			Type:           organizationmodel.DomainTypeCustom,
			CanonicalHost:  cleanHost,
			SSLStatus:      organizationmodel.DomainSSLStatusProvisioning,
			ActorUserID:    actorUserID,
		})
		if err != nil {
			return "", err
		}
	}

	if dom.Status != organizationmodel.DomainStatusActive {
		if dom.Status != organizationmodel.DomainStatusVerified {
			if _, err := a.repo.UpdateVerification(ctx, orgID, dom.ID, organizationrepo.UpdateDomainVerificationParams{
				Status:      organizationmodel.DomainStatusVerified,
				AttemptedAt: now,
				VerifiedAt:  &now,
			}); err != nil {
				return dom.ID, err
			}
		}
		if _, err := a.repo.Activate(ctx, orgID, dom.ID, false, now, actorUserID); err != nil {
			return dom.ID, err
		}
	}
	return dom.ID, nil
}

// NewDomainRegistrarWorkerRunner constructs the background provisioning service
// for cmd/worker so awaiting_balance and paid domain orders retry automatically.
func NewDomainRegistrarWorkerRunner(cfg config.Config, db *database.Pool, log *slog.Logger) *domainregistrarservice.Service {
	repo := domainregistrarrepo.NewPostgresRepository(db)
	orgDomainRepo := organizationrepo.NewDomainRepository(db)
	return domainregistrarservice.New(
		repo,
		buildIDCloudHostClient(cfg.DomainRegistrar),
		buildCloudflareDNSClient(cfg.DomainRegistrar),
		nil,
		orgDomainProvisionedAttacher{repo: orgDomainRepo},
		domainregistrarservice.Config{
			Driver:             cfg.DomainRegistrar.Driver,
			DNSDriver:          cfg.DomainRegistrar.CloudflareDNSDriver,
			WebhookSecret:      cfg.DomainRegistrar.IDCloudHostWebhookSecret,
			MinBalanceAlertIDR: cfg.DomainRegistrar.MinBalanceAlertIDR,
			AutoDNSTargetIPv4:  cfg.DomainRegistrar.AutoDNSTargetIPv4,
		},
		log,
	)
}

func buildDomainRegistrarHandler(
	cfg config.Config,
	db *database.Pool,
	rm receivableModule,
	checker permissionmiddleware.CombinedPermissionChecker,
	log *slog.Logger,
) (*domainregistrarservice.Service, *domainregistrarhandler.Handler) {
	repo := domainregistrarrepo.NewPostgresRepository(db)
	orgDomainRepo := organizationrepo.NewDomainRepository(db)
	billing := domainRegistrarBilling{
		platformOrgID: cfg.MultiTenant.PlatformOrganizationID,
		accounts:      rm.Accounts,
		invoices:      rm.Invoices,
		settlements:   rm.Settlements,
	}
	svc := domainregistrarservice.New(
		repo,
		buildIDCloudHostClient(cfg.DomainRegistrar),
		buildCloudflareDNSClient(cfg.DomainRegistrar),
		billing,
		orgDomainProvisionedAttacher{repo: orgDomainRepo},
		domainregistrarservice.Config{
			Driver:             cfg.DomainRegistrar.Driver,
			DNSDriver:          cfg.DomainRegistrar.CloudflareDNSDriver,
			WebhookSecret:      cfg.DomainRegistrar.IDCloudHostWebhookSecret,
			MinBalanceAlertIDR: cfg.DomainRegistrar.MinBalanceAlertIDR,
			AutoDNSTargetIPv4:  cfg.DomainRegistrar.AutoDNSTargetIPv4,
		},
		log,
	).WithBillingAdjuster(billing)
	return svc, domainregistrarhandler.New(svc, checker)
}
