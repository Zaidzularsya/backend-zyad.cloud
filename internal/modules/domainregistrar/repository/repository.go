package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/domainregistrar/domain"
	"zyad.cloud/internal/platform/database"
)

var (
	ErrNotFound = errors.New("record not found")
	ErrConflict = errors.New("record conflict")
)

type PlatformOrderFilter struct {
	Status  string
	Search  string
	Limit   int
	Offset  int
}

type PlatformOrderRow struct {
	Order            domain.DomainOrder
	OrganizationName string
}

type PlatformCounts struct {
	AwaitingBalance     int64
	ProvisioningFailed  int64
	PendingPayment      int64
	PendingDocs         int64
	ActiveRegistrations int64
	ExpiringSoon        int64
}

type Repository interface {
	// TLD catalog (global)
	ListTLDs(ctx context.Context, enabledOnly bool) ([]domain.TLDConfig, error)
	FindTLD(ctx context.Context, tld string) (domain.TLDConfig, error)
	UpsertDiscoveredTLD(ctx context.Context, cfg domain.TLDConfig) error
	DisableUnsupportedTLDs(ctx context.Context, supportedTLDs []string) error
	UpdateTLD(ctx context.Context, cfg domain.TLDConfig) (domain.TLDConfig, error)
	UpdateTLDCachedCosts(ctx context.Context, tld string, registerCost, renewCost *int64, syncedAt time.Time) error

	// Registrant profiles (tenant RLS)
	ListRegistrantProfiles(ctx context.Context, orgID string) ([]domain.RegistrantProfile, error)
	FindRegistrantProfile(ctx context.Context, orgID, id string) (domain.RegistrantProfile, error)
	CreateRegistrantProfile(ctx context.Context, p domain.RegistrantProfile) (domain.RegistrantProfile, error)
	UpdateRegistrantHandle(ctx context.Context, orgID, id, handleID string) error

	// Domain registrations (non-RLS; tenant queries filter organization_id explicitly)
	ListRegistrations(ctx context.Context, orgID string) ([]domain.DomainRegistration, error)
	FindRegistration(ctx context.Context, orgID, id string) (domain.DomainRegistration, error)
	FindRegistrationByDomain(ctx context.Context, domainName string) (domain.DomainRegistration, error)
	UpsertRegistration(ctx context.Context, reg domain.DomainRegistration) (domain.DomainRegistration, error)
	UpdateRegistrationDNS(ctx context.Context, orgID, id, dnsMode, cfZoneID string, nameservers []string) (domain.DomainRegistration, error)
	UpdateRegistrationLifecycle(ctx context.Context, domainName string, status domain.RegistrationStatus, expiresAt *time.Time) error

	// Domain orders (non-RLS; tenant queries filter organization_id explicitly)
	CreateOrder(ctx context.Context, order domain.DomainOrder) (domain.DomainOrder, error)
	SetOrderInvoice(ctx context.Context, orgID, orderID, invoiceID, paymentURL string) (domain.DomainOrder, error)
	ListOrdersByOrg(ctx context.Context, orgID string, limit, offset int) ([]domain.DomainOrder, int64, error)
	FindOrderByOrg(ctx context.Context, orgID, orderID string) (domain.DomainOrder, error)
	FindOrderByID(ctx context.Context, orderID string) (domain.DomainOrder, error)
	FindOrderByInvoiceID(ctx context.Context, invoiceID string) (domain.DomainOrder, error)
	FindLatestRegisterOrderByDomain(ctx context.Context, orgID, domainName string) (domain.DomainOrder, error)
	UpdatePendingDocsOrderStatusByDomain(ctx context.Context, domainName string, status domain.OrderStatus, lastErr string) error
	MarkOrderPaid(ctx context.Context, orderID string, paidAt time.Time) (domain.DomainOrder, bool, error)
	ClaimOrderForProvisioning(ctx context.Context, orderID string) (domain.DomainOrder, bool, error)
	ListProvisionableOrderIDs(ctx context.Context, limit int) ([]string, error)
	ListAwaitingBalanceOrderIDs(ctx context.Context, limit int) ([]string, error)
	UpdateOrderOutcome(ctx context.Context, orderID string, status domain.OrderStatus, regID *string, providerOrderID string, chargedIDR int64, lastErr string, nextRetry *time.Time) error
	CancelOrderAtomic(ctx context.Context, orderID string, allowedStatuses []domain.OrderStatus, newStatus domain.OrderStatus, note string) (domain.DomainOrder, bool, error)

	// Platform admin queries
	PlatformCounts(ctx context.Context) (PlatformCounts, error)
	PlatformListOrders(ctx context.Context, filter PlatformOrderFilter) ([]PlatformOrderRow, int64, error)

	// KYC documents (non-RLS; tenant queries filter organization_id explicitly)
	ListKYCDocumentsByRegistration(ctx context.Context, orgID, registrationID string) ([]domain.KYCDocument, error)
	CreateKYCDocument(ctx context.Context, doc domain.KYCDocument) (domain.KYCDocument, error)
	SupersedePendingKYCDocuments(ctx context.Context, orgID, registrationID, docType string) error
	UpdateKYCDocumentStatusByProviderID(ctx context.Context, providerDocID string, status domain.KYCDocumentStatus, reason string, reviewedAt *time.Time) (bool, error)
	UpdateKYCDocumentStatusByDomainAndType(ctx context.Context, domainName, docType string, status domain.KYCDocumentStatus, reason string, reviewedAt *time.Time) error

	// Webhook deduplication & audit
	InsertWebhookEventIfNew(ctx context.Context, ev domain.WebhookEvent) (inserted bool, err error)
	UpdateWebhookEventStatus(ctx context.Context, provider, webhookEventID, status, errMsg string) error
}

type PostgresRepository struct {
	db *database.Pool
}

func NewPostgresRepository(db *database.Pool) *PostgresRepository {
	return &PostgresRepository{db: db}
}

func (r *PostgresRepository) withTenantTx(ctx context.Context, orgID string, fn func(pgx.Tx) error) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT set_config('app.organization_id', $1, true)", orgID); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *PostgresRepository) ListTLDs(ctx context.Context, enabledOnly bool) ([]domain.TLDConfig, error) {
	query := `
		SELECT tld, enabled, requires_documents, min_sld_length, min_years, max_years,
		       markup_type, markup_value, rounding_unit,
		       cached_register_cost_idr, cached_renew_cost_idr, cost_synced_at,
		       display_order, updated_by, created_at, updated_at
		FROM domain_tld_configs`
	if enabledOnly {
		query += ` WHERE enabled = true`
	}
	query += ` ORDER BY display_order ASC, tld ASC`

	rows, err := r.db.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []domain.TLDConfig
	for rows.Next() {
		var c domain.TLDConfig
		if err := rows.Scan(
			&c.TLD, &c.Enabled, &c.RequiresDocuments, &c.MinSLDLength, &c.MinYears, &c.MaxYears,
			&c.MarkupType, &c.MarkupValue, &c.RoundingUnit,
			&c.CachedRegisterCostIDR, &c.CachedRenewCostIDR, &c.CostSyncedAt,
			&c.DisplayOrder, &c.UpdatedBy, &c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return nil, err
		}
		items = append(items, c)
	}
	return items, rows.Err()
}

func (r *PostgresRepository) FindTLD(ctx context.Context, tld string) (domain.TLDConfig, error) {
	var c domain.TLDConfig
	err := r.db.QueryRow(ctx, `
		SELECT tld, enabled, requires_documents, min_sld_length, min_years, max_years,
		       markup_type, markup_value, rounding_unit,
		       cached_register_cost_idr, cached_renew_cost_idr, cost_synced_at,
		       display_order, updated_by, created_at, updated_at
		FROM domain_tld_configs
		WHERE tld = $1
	`, domain.NormalizeTLD(tld)).Scan(
		&c.TLD, &c.Enabled, &c.RequiresDocuments, &c.MinSLDLength, &c.MinYears, &c.MaxYears,
		&c.MarkupType, &c.MarkupValue, &c.RoundingUnit,
		&c.CachedRegisterCostIDR, &c.CachedRenewCostIDR, &c.CostSyncedAt,
		&c.DisplayOrder, &c.UpdatedBy, &c.CreatedAt, &c.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.TLDConfig{}, ErrNotFound
	}
	return c, err
}

func (r *PostgresRepository) UpsertDiscoveredTLD(ctx context.Context, cfg domain.TLDConfig) error {
	tld := domain.NormalizeTLD(cfg.TLD)
	if tld == "" {
		return nil
	}
	_, err := r.db.Exec(ctx, `
		INSERT INTO domain_tld_configs (
			tld, enabled, requires_documents, min_sld_length, min_years, max_years,
			markup_type, markup_value, rounding_unit, display_order
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (tld) DO UPDATE SET
			requires_documents = EXCLUDED.requires_documents,
			min_years = EXCLUDED.min_years,
			max_years = EXCLUDED.max_years,
			updated_at = now()
	`, tld, cfg.Enabled, cfg.RequiresDocuments, cfg.MinSLDLength, cfg.MinYears, cfg.MaxYears,
		cfg.MarkupType, cfg.MarkupValue, cfg.RoundingUnit, cfg.DisplayOrder,
	)
	return err
}

func (r *PostgresRepository) DisableUnsupportedTLDs(ctx context.Context, supportedTLDs []string) error {
	if len(supportedTLDs) == 0 {
		return nil
	}
	normalized := make([]string, 0, len(supportedTLDs))
	for _, t := range supportedTLDs {
		if n := domain.NormalizeTLD(t); n != "" {
			normalized = append(normalized, n)
		}
	}
	if len(normalized) == 0 {
		return nil
	}
	_, err := r.db.Exec(ctx, `
		UPDATE domain_tld_configs
		SET enabled = false, updated_at = now()
		WHERE NOT (tld = ANY($1)) AND enabled = true
	`, normalized)
	return err
}

func (r *PostgresRepository) UpdateTLD(ctx context.Context, cfg domain.TLDConfig) (domain.TLDConfig, error) {
	var c domain.TLDConfig
	err := r.db.QueryRow(ctx, `
		UPDATE domain_tld_configs
		SET enabled = $2,
		    min_sld_length = $3,
		    min_years = $4,
		    max_years = $5,
		    markup_type = $6,
		    markup_value = $7,
		    rounding_unit = $8,
		    display_order = $9,
		    updated_by = $10,
		    updated_at = now()
		WHERE tld = $1
		RETURNING tld, enabled, requires_documents, min_sld_length, min_years, max_years,
		          markup_type, markup_value, rounding_unit,
		          cached_register_cost_idr, cached_renew_cost_idr, cost_synced_at,
		          display_order, updated_by, created_at, updated_at
	`, domain.NormalizeTLD(cfg.TLD), cfg.Enabled, cfg.MinSLDLength, cfg.MinYears, cfg.MaxYears,
		cfg.MarkupType, cfg.MarkupValue, cfg.RoundingUnit, cfg.DisplayOrder, cfg.UpdatedBy,
	).Scan(
		&c.TLD, &c.Enabled, &c.RequiresDocuments, &c.MinSLDLength, &c.MinYears, &c.MaxYears,
		&c.MarkupType, &c.MarkupValue, &c.RoundingUnit,
		&c.CachedRegisterCostIDR, &c.CachedRenewCostIDR, &c.CostSyncedAt,
		&c.DisplayOrder, &c.UpdatedBy, &c.CreatedAt, &c.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.TLDConfig{}, ErrNotFound
	}
	return c, err
}

func (r *PostgresRepository) UpdateTLDCachedCosts(ctx context.Context, tld string, registerCost, renewCost *int64, syncedAt time.Time) error {
	_, err := r.db.Exec(ctx, `
		UPDATE domain_tld_configs
		SET cached_register_cost_idr = COALESCE($2, cached_register_cost_idr),
		    cached_renew_cost_idr = COALESCE($3, cached_renew_cost_idr),
		    cost_synced_at = $4,
		    updated_at = now()
		WHERE tld = $1
	`, domain.NormalizeTLD(tld), registerCost, renewCost, syncedAt.UTC())
	return err
}

func (r *PostgresRepository) ListRegistrantProfiles(ctx context.Context, orgID string) ([]domain.RegistrantProfile, error) {
	var items []domain.RegistrantProfile
	err := r.withTenantTx(ctx, orgID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, organization_id, provider, COALESCE(provider_handle_id, ''), contact_type,
			       name, organization_name, email, phone, street, city, state, postal_code,
			       country_code, is_default, created_at, updated_at
			FROM domain_registrant_profiles
			WHERE organization_id = $1
			ORDER BY is_default DESC, created_at DESC
		`, orgID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p domain.RegistrantProfile
			if err := rows.Scan(
				&p.ID, &p.OrganizationID, &p.Provider, &p.ProviderHandleID, &p.ContactType,
				&p.Name, &p.OrganizationName, &p.Email, &p.Phone, &p.Street, &p.City, &p.State,
				&p.PostalCode, &p.CountryCode, &p.IsDefault, &p.CreatedAt, &p.UpdatedAt,
			); err != nil {
				return err
			}
			items = append(items, p)
		}
		return rows.Err()
	})
	return items, err
}

func (r *PostgresRepository) FindRegistrantProfile(ctx context.Context, orgID, id string) (domain.RegistrantProfile, error) {
	var p domain.RegistrantProfile
	err := r.withTenantTx(ctx, orgID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			SELECT id, organization_id, provider, COALESCE(provider_handle_id, ''), contact_type,
			       name, organization_name, email, phone, street, city, state, postal_code,
			       country_code, is_default, created_at, updated_at
			FROM domain_registrant_profiles
			WHERE organization_id = $1 AND id = $2
		`, orgID, id).Scan(
			&p.ID, &p.OrganizationID, &p.Provider, &p.ProviderHandleID, &p.ContactType,
			&p.Name, &p.OrganizationName, &p.Email, &p.Phone, &p.Street, &p.City, &p.State,
			&p.PostalCode, &p.CountryCode, &p.IsDefault, &p.CreatedAt, &p.UpdatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return p, err
}

func (r *PostgresRepository) CreateRegistrantProfile(ctx context.Context, p domain.RegistrantProfile) (domain.RegistrantProfile, error) {
	var out domain.RegistrantProfile
	err := r.withTenantTx(ctx, p.OrganizationID, func(tx pgx.Tx) error {
		if p.IsDefault {
			if _, err := tx.Exec(ctx, `
				UPDATE domain_registrant_profiles SET is_default = false, updated_at = now()
				WHERE organization_id = $1 AND is_default = true
			`, p.OrganizationID); err != nil {
				return err
			}
		}
		return tx.QueryRow(ctx, `
			INSERT INTO domain_registrant_profiles (
				organization_id, provider, provider_handle_id, contact_type,
				name, organization_name, email, phone, street, city, state,
				postal_code, country_code, is_default
			)
			VALUES ($1, $2, NULLIF($3, ''), $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
			RETURNING id, organization_id, provider, COALESCE(provider_handle_id, ''), contact_type,
			          name, organization_name, email, phone, street, city, state, postal_code,
			          country_code, is_default, created_at, updated_at
		`, p.OrganizationID, p.Provider, p.ProviderHandleID, p.ContactType,
			p.Name, p.OrganizationName, p.Email, p.Phone, p.Street, p.City, p.State,
			p.PostalCode, p.CountryCode, p.IsDefault,
		).Scan(
			&out.ID, &out.OrganizationID, &out.Provider, &out.ProviderHandleID, &out.ContactType,
			&out.Name, &out.OrganizationName, &out.Email, &out.Phone, &out.Street, &out.City, &out.State,
			&out.PostalCode, &out.CountryCode, &out.IsDefault, &out.CreatedAt, &out.UpdatedAt,
		)
	})
	return out, err
}

func (r *PostgresRepository) UpdateRegistrantHandle(ctx context.Context, orgID, id, handleID string) error {
	return r.withTenantTx(ctx, orgID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE domain_registrant_profiles
			SET provider_handle_id = $3, updated_at = now()
			WHERE organization_id = $1 AND id = $2
		`, orgID, id, handleID)
		return err
	})
}

const registrationSelectCols = `
	id, organization_id, organization_domain_id, provider, domain_name, tld, status,
	registrant_profile_id, provider_handle_id, provider_domain_id, dns_mode,
	cloudflare_zone_id, nameservers, auto_renew, registered_at, expires_at,
	last_synced_at, created_at, updated_at, deleted_at
`

func scanRegistration(row pgx.Row) (domain.DomainRegistration, error) {
	var reg domain.DomainRegistration
	var status string
	var nsJSON []byte
	err := row.Scan(
		&reg.ID, &reg.OrganizationID, &reg.OrganizationDomainID, &reg.Provider, &reg.DomainName,
		&reg.TLD, &status, &reg.RegistrantProfileID, &reg.ProviderHandleID, &reg.ProviderDomainID,
		&reg.DNSMode, &reg.CloudflareZoneID, &nsJSON, &reg.AutoRenew, &reg.RegisteredAt,
		&reg.ExpiresAt, &reg.LastSyncedAt, &reg.CreatedAt, &reg.UpdatedAt, &reg.DeletedAt,
	)
	if err != nil {
		return domain.DomainRegistration{}, err
	}
	reg.Status = domain.RegistrationStatus(status)
	if len(nsJSON) > 0 {
		_ = json.Unmarshal(nsJSON, &reg.Nameservers)
	}
	return reg, nil
}

func (r *PostgresRepository) ListRegistrations(ctx context.Context, orgID string) ([]domain.DomainRegistration, error) {
	rows, err := r.db.Query(ctx, `
		SELECT `+registrationSelectCols+`
		FROM domain_registrations
		WHERE organization_id = $1 AND deleted_at IS NULL
		ORDER BY created_at DESC
	`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []domain.DomainRegistration
	for rows.Next() {
		reg, err := scanRegistration(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, reg)
	}
	return items, rows.Err()
}

func (r *PostgresRepository) FindRegistration(ctx context.Context, orgID, id string) (domain.DomainRegistration, error) {
	reg, err := scanRegistration(r.db.QueryRow(ctx, `
		SELECT `+registrationSelectCols+`
		FROM domain_registrations
		WHERE organization_id = $1 AND id = $2 AND deleted_at IS NULL
	`, orgID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DomainRegistration{}, ErrNotFound
	}
	return reg, err
}

func (r *PostgresRepository) FindRegistrationByDomain(ctx context.Context, domainName string) (domain.DomainRegistration, error) {
	reg, err := scanRegistration(r.db.QueryRow(ctx, `
		SELECT `+registrationSelectCols+`
		FROM domain_registrations
		WHERE lower(domain_name) = lower($1) AND deleted_at IS NULL
		ORDER BY created_at DESC
		LIMIT 1
	`, strings.TrimSpace(domainName)))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DomainRegistration{}, ErrNotFound
	}
	return reg, err
}

func (r *PostgresRepository) UpsertRegistration(ctx context.Context, reg domain.DomainRegistration) (domain.DomainRegistration, error) {
	nsBytes, _ := json.Marshal(reg.Nameservers)
	if len(nsBytes) == 0 {
		nsBytes = []byte("[]")
	}
	if reg.ID != "" {
		out, err := scanRegistration(r.db.QueryRow(ctx, `
			UPDATE domain_registrations
			SET organization_domain_id = COALESCE($3, organization_domain_id),
			    status = $4,
			    provider_handle_id = COALESCE(NULLIF($5, ''), provider_handle_id),
			    provider_domain_id = COALESCE(NULLIF($6, ''), provider_domain_id),
			    dns_mode = $7,
			    cloudflare_zone_id = COALESCE(NULLIF($8, ''), cloudflare_zone_id),
			    nameservers = $9,
			    auto_renew = $10,
			    registered_at = COALESCE($11, registered_at),
			    expires_at = COALESCE($12, expires_at),
			    last_synced_at = now(),
			    updated_at = now()
			WHERE organization_id = $1 AND id = $2 AND deleted_at IS NULL
			RETURNING `+registrationSelectCols,
			reg.OrganizationID, reg.ID, reg.OrganizationDomainID, string(reg.Status),
			reg.ProviderHandleID, reg.ProviderDomainID, reg.DNSMode, reg.CloudflareZoneID,
			nsBytes, reg.AutoRenew, reg.RegisteredAt, reg.ExpiresAt,
		))
		return out, err
	}

	out, err := scanRegistration(r.db.QueryRow(ctx, `
		INSERT INTO domain_registrations (
			organization_id, organization_domain_id, provider, domain_name, tld, status,
			registrant_profile_id, provider_handle_id, provider_domain_id, dns_mode,
			cloudflare_zone_id, nameservers, auto_renew, registered_at, expires_at, last_synced_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, now())
		RETURNING `+registrationSelectCols,
		reg.OrganizationID, reg.OrganizationDomainID, reg.Provider, strings.ToLower(reg.DomainName),
		reg.TLD, string(reg.Status), reg.RegistrantProfileID, reg.ProviderHandleID,
		reg.ProviderDomainID, reg.DNSMode, reg.CloudflareZoneID, nsBytes, reg.AutoRenew,
		reg.RegisteredAt, reg.ExpiresAt,
	))
	return out, err
}

func (r *PostgresRepository) UpdateRegistrationDNS(ctx context.Context, orgID, id, dnsMode, cfZoneID string, nameservers []string) (domain.DomainRegistration, error) {
	nsBytes, _ := json.Marshal(nameservers)
	out, err := scanRegistration(r.db.QueryRow(ctx, `
		UPDATE domain_registrations
		SET dns_mode = $3,
		    cloudflare_zone_id = COALESCE(NULLIF($4, ''), cloudflare_zone_id),
		    nameservers = $5,
		    last_synced_at = now(),
		    updated_at = now()
		WHERE organization_id = $1 AND id = $2 AND deleted_at IS NULL
		RETURNING `+registrationSelectCols,
		orgID, id, dnsMode, cfZoneID, nsBytes,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DomainRegistration{}, ErrNotFound
	}
	return out, err
}

func (r *PostgresRepository) UpdateRegistrationLifecycle(ctx context.Context, domainName string, status domain.RegistrationStatus, expiresAt *time.Time) error {
	_, err := r.db.Exec(ctx, `
		UPDATE domain_registrations
		SET status = $2,
		    expires_at = COALESCE($3, expires_at),
		    last_synced_at = now(),
		    updated_at = now()
		WHERE lower(domain_name) = lower($1) AND deleted_at IS NULL
	`, strings.TrimSpace(domainName), string(status), expiresAt)
	return err
}

const orderSelectCols = `
	id, organization_id, registration_id, action, domain_name, tld, period_years,
	registrant_profile_id, dns_mode, custom_nameservers,
	cost_subtotal_idr, cost_tax_idr, cost_grand_total_idr, markup_idr, sell_price_idr,
	receivable_invoice_id, payment_url, paid_at, status, provider_order_id,
	provider_charged_idr, idempotency_key, attempts, last_error, next_retry_at,
	created_by, created_at, updated_at
`

func scanOrder(row pgx.Row) (domain.DomainOrder, error) {
	var o domain.DomainOrder
	var status string
	var customNS []byte
	err := row.Scan(
		&o.ID, &o.OrganizationID, &o.RegistrationID, &o.Action, &o.DomainName, &o.TLD,
		&o.PeriodYears, &o.RegistrantProfileID, &o.DNSMode, &customNS,
		&o.CostSubtotalIDR, &o.CostTaxIDR, &o.CostGrandTotalIDR, &o.MarkupIDR, &o.SellPriceIDR,
		&o.ReceivableInvoiceID, &o.PaymentURL, &o.PaidAt, &status, &o.ProviderOrderID,
		&o.ProviderChargedIDR, &o.IdempotencyKey, &o.Attempts, &o.LastError, &o.NextRetryAt,
		&o.CreatedBy, &o.CreatedAt, &o.UpdatedAt,
	)
	if err != nil {
		return domain.DomainOrder{}, err
	}
	o.Status = domain.OrderStatus(status)
	if len(customNS) > 0 {
		_ = json.Unmarshal(customNS, &o.CustomNameservers)
	}
	return o, nil
}

func (r *PostgresRepository) CreateOrder(ctx context.Context, o domain.DomainOrder) (domain.DomainOrder, error) {
	nsBytes, _ := json.Marshal(o.CustomNameservers)
	if len(nsBytes) == 0 {
		nsBytes = []byte("[]")
	}
	return scanOrder(r.db.QueryRow(ctx, `
		INSERT INTO domain_orders (
			organization_id, registration_id, action, domain_name, tld, period_years,
			registrant_profile_id, dns_mode, custom_nameservers,
			cost_subtotal_idr, cost_tax_idr, cost_grand_total_idr, markup_idr, sell_price_idr,
			status, idempotency_key, created_by
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
		RETURNING `+orderSelectCols,
		o.OrganizationID, o.RegistrationID, o.Action, strings.ToLower(o.DomainName), o.TLD,
		o.PeriodYears, o.RegistrantProfileID, o.DNSMode, nsBytes,
		o.CostSubtotalIDR, o.CostTaxIDR, o.CostGrandTotalIDR, o.MarkupIDR, o.SellPriceIDR,
		string(o.Status), o.IdempotencyKey, o.CreatedBy,
	))
}

func (r *PostgresRepository) SetOrderInvoice(ctx context.Context, orgID, orderID, invoiceID, paymentURL string) (domain.DomainOrder, error) {
	out, err := scanOrder(r.db.QueryRow(ctx, `
		UPDATE domain_orders
		SET receivable_invoice_id = $3,
		    payment_url = $4,
		    updated_at = now()
		WHERE organization_id = $1 AND id = $2
		RETURNING `+orderSelectCols,
		orgID, orderID, invoiceID, paymentURL,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DomainOrder{}, ErrNotFound
	}
	return out, err
}

func (r *PostgresRepository) ListOrdersByOrg(ctx context.Context, orgID string, limit, offset int) ([]domain.DomainOrder, int64, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	var total int64
	if err := r.db.QueryRow(ctx, `SELECT count(*) FROM domain_orders WHERE organization_id = $1`, orgID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.db.Query(ctx, `
		SELECT `+orderSelectCols+`
		FROM domain_orders
		WHERE organization_id = $1
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3
	`, orgID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var items []domain.DomainOrder
	for rows.Next() {
		o, err := scanOrder(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, o)
	}
	return items, total, rows.Err()
}

func (r *PostgresRepository) FindOrderByOrg(ctx context.Context, orgID, orderID string) (domain.DomainOrder, error) {
	o, err := scanOrder(r.db.QueryRow(ctx, `
		SELECT `+orderSelectCols+`
		FROM domain_orders
		WHERE organization_id = $1 AND id = $2
	`, orgID, orderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DomainOrder{}, ErrNotFound
	}
	return o, err
}

func (r *PostgresRepository) FindOrderByID(ctx context.Context, orderID string) (domain.DomainOrder, error) {
	o, err := scanOrder(r.db.QueryRow(ctx, `
		SELECT `+orderSelectCols+`
		FROM domain_orders
		WHERE id = $1
	`, orderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DomainOrder{}, ErrNotFound
	}
	return o, err
}

func (r *PostgresRepository) FindOrderByInvoiceID(ctx context.Context, invoiceID string) (domain.DomainOrder, error) {
	o, err := scanOrder(r.db.QueryRow(ctx, `
		SELECT `+orderSelectCols+`
		FROM domain_orders
		WHERE receivable_invoice_id = $1
		LIMIT 1
	`, invoiceID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DomainOrder{}, ErrNotFound
	}
	return o, err
}

func (r *PostgresRepository) FindLatestRegisterOrderByDomain(ctx context.Context, orgID, domainName string) (domain.DomainOrder, error) {
	o, err := scanOrder(r.db.QueryRow(ctx, `
		SELECT `+orderSelectCols+`
		FROM domain_orders
		WHERE organization_id = $1 AND lower(domain_name) = lower($2) AND action = 'register'
		ORDER BY created_at DESC
		LIMIT 1
	`, orgID, strings.TrimSpace(domainName)))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DomainOrder{}, ErrNotFound
	}
	return o, err
}

func (r *PostgresRepository) UpdatePendingDocsOrderStatusByDomain(ctx context.Context, domainName string, status domain.OrderStatus, lastErr string) error {
	_, err := r.db.Exec(ctx, `
		UPDATE domain_orders
		SET status = $2,
		    last_error = CASE WHEN $3 <> '' THEN $3 ELSE last_error END,
		    updated_at = now()
		WHERE lower(domain_name) = lower($1) AND status = 'pending_docs'
	`, strings.TrimSpace(domainName), string(status), lastErr)
	return err
}

func (r *PostgresRepository) MarkOrderPaid(ctx context.Context, orderID string, paidAt time.Time) (domain.DomainOrder, bool, error) {
	o, err := scanOrder(r.db.QueryRow(ctx, `
		UPDATE domain_orders
		SET status = 'paid',
		    paid_at = COALESCE(paid_at, $2),
		    next_retry_at = now(),
		    updated_at = now()
		WHERE id = $1 AND status = 'pending_payment'
		RETURNING `+orderSelectCols,
		orderID, paidAt.UTC(),
	))
	if errors.Is(err, pgx.ErrNoRows) {
		existing, findErr := r.FindOrderByID(ctx, orderID)
		return existing, false, findErr
	}
	return o, err == nil, err
}

func (r *PostgresRepository) ClaimOrderForProvisioning(ctx context.Context, orderID string) (domain.DomainOrder, bool, error) {
	o, err := scanOrder(r.db.QueryRow(ctx, `
		UPDATE domain_orders
		SET status = 'provisioning',
		    attempts = attempts + 1,
		    updated_at = now()
		WHERE id = $1 AND status IN ('paid', 'awaiting_balance', 'provisioning_failed')
		RETURNING `+orderSelectCols,
		orderID,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DomainOrder{}, false, nil
	}
	return o, err == nil, err
}

func (r *PostgresRepository) ListProvisionableOrderIDs(ctx context.Context, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := r.db.Query(ctx, `
		SELECT id
		FROM domain_orders
		WHERE status = 'paid'
		   OR (status = 'awaiting_balance' AND (next_retry_at IS NULL OR next_retry_at <= now()))
		ORDER BY created_at ASC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *PostgresRepository) ListAwaitingBalanceOrderIDs(ctx context.Context, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := r.db.Query(ctx, `
		SELECT id
		FROM domain_orders
		WHERE status = 'awaiting_balance'
		ORDER BY created_at ASC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *PostgresRepository) UpdateOrderOutcome(
	ctx context.Context,
	orderID string,
	status domain.OrderStatus,
	regID *string,
	providerOrderID string,
	chargedIDR int64,
	lastErr string,
	nextRetry *time.Time,
) error {
	_, err := r.db.Exec(ctx, `
		UPDATE domain_orders
		SET status = $2,
		    registration_id = COALESCE($3, registration_id),
		    provider_order_id = COALESCE(NULLIF($4, ''), provider_order_id),
		    provider_charged_idr = CASE WHEN $5 > 0 THEN $5 ELSE provider_charged_idr END,
		    last_error = $6,
		    next_retry_at = $7,
		    updated_at = now()
		WHERE id = $1
	`, orderID, string(status), regID, providerOrderID, chargedIDR, lastErr, nextRetry)
	return err
}

func (r *PostgresRepository) CancelOrderAtomic(
	ctx context.Context,
	orderID string,
	allowedStatuses []domain.OrderStatus,
	newStatus domain.OrderStatus,
	note string,
) (domain.DomainOrder, bool, error) {
	allowed := make([]string, 0, len(allowedStatuses))
	for _, st := range allowedStatuses {
		allowed = append(allowed, string(st))
	}
	o, err := scanOrder(r.db.QueryRow(ctx, `
		UPDATE domain_orders
		SET status = $3,
		    last_error = $4,
		    next_retry_at = NULL,
		    updated_at = now()
		WHERE id = $1
		  AND status = ANY($2)
		  AND provider_order_id = ''
		RETURNING `+orderSelectCols,
		orderID, allowed, string(newStatus), strings.TrimSpace(note),
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DomainOrder{}, false, nil
	}
	return o, err == nil, err
}

func (r *PostgresRepository) PlatformCounts(ctx context.Context) (PlatformCounts, error) {
	var c PlatformCounts
	err := r.db.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM domain_orders WHERE status = 'awaiting_balance'),
			(SELECT count(*) FROM domain_orders WHERE status = 'provisioning_failed'),
			(SELECT count(*) FROM domain_orders WHERE status = 'pending_payment'),
			(SELECT count(*) FROM domain_registrations WHERE deleted_at IS NULL AND status = 'pending_docs'),
			(SELECT count(*) FROM domain_registrations WHERE deleted_at IS NULL AND status IN ('active', 'expiring_soon')),
			(SELECT count(*) FROM domain_registrations WHERE deleted_at IS NULL AND status IN ('active', 'expiring_soon') AND expires_at IS NOT NULL AND expires_at <= now() + interval '30 days')
	`).Scan(&c.AwaitingBalance, &c.ProvisioningFailed, &c.PendingPayment, &c.PendingDocs, &c.ActiveRegistrations, &c.ExpiringSoon)
	return c, err
}

func (r *PostgresRepository) PlatformListOrders(ctx context.Context, filter PlatformOrderFilter) ([]PlatformOrderRow, int64, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	var conds []string
	var args []any
	argIdx := 1

	if st := strings.TrimSpace(filter.Status); st != "" {
		conds = append(conds, fmt.Sprintf("o.status = $%d", argIdx))
		args = append(args, st)
		argIdx++
	}
	if q := strings.TrimSpace(filter.Search); q != "" {
		conds = append(conds, fmt.Sprintf("(o.domain_name ILIKE $%d OR org.name ILIKE $%d)", argIdx, argIdx))
		args = append(args, "%"+q+"%")
		argIdx++
	}

	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}

	var total int64
	if err := r.db.QueryRow(ctx, `
		SELECT count(*)
		FROM domain_orders o
		LEFT JOIN organizations org ON org.id = o.organization_id
		`+where, args...,
	).Scan(&total); err != nil {
		return nil, 0, err
	}

	args = append(args, limit, offset)
	rows, err := r.db.Query(ctx, fmt.Sprintf(`
		SELECT o.id, o.organization_id, o.registration_id, o.action, o.domain_name, o.tld, o.period_years,
		       o.registrant_profile_id, o.dns_mode, o.custom_nameservers,
		       o.cost_subtotal_idr, o.cost_tax_idr, o.cost_grand_total_idr, o.markup_idr, o.sell_price_idr,
		       o.receivable_invoice_id, o.payment_url, o.paid_at, o.status, o.provider_order_id,
		       o.provider_charged_idr, o.idempotency_key, o.attempts, o.last_error, o.next_retry_at,
		       o.created_by, o.created_at, o.updated_at, COALESCE(org.name, '')
		FROM domain_orders o
		LEFT JOIN organizations org ON org.id = o.organization_id
		%s
		ORDER BY CASE o.status WHEN 'awaiting_balance' THEN 0 WHEN 'provisioning_failed' THEN 1 WHEN 'paid' THEN 2 ELSE 3 END,
		         o.created_at DESC
		LIMIT $%d OFFSET $%d
	`, where, argIdx, argIdx+1), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var items []PlatformOrderRow
	for rows.Next() {
		var row PlatformOrderRow
		var status string
		var customNS []byte
		if err := rows.Scan(
			&row.Order.ID, &row.Order.OrganizationID, &row.Order.RegistrationID, &row.Order.Action,
			&row.Order.DomainName, &row.Order.TLD, &row.Order.PeriodYears,
			&row.Order.RegistrantProfileID, &row.Order.DNSMode, &customNS,
			&row.Order.CostSubtotalIDR, &row.Order.CostTaxIDR, &row.Order.CostGrandTotalIDR,
			&row.Order.MarkupIDR, &row.Order.SellPriceIDR, &row.Order.ReceivableInvoiceID,
			&row.Order.PaymentURL, &row.Order.PaidAt, &status, &row.Order.ProviderOrderID,
			&row.Order.ProviderChargedIDR, &row.Order.IdempotencyKey, &row.Order.Attempts,
			&row.Order.LastError, &row.Order.NextRetryAt, &row.Order.CreatedBy,
			&row.Order.CreatedAt, &row.Order.UpdatedAt, &row.OrganizationName,
		); err != nil {
			return nil, 0, err
		}
		row.Order.Status = domain.OrderStatus(status)
		if len(customNS) > 0 {
			_ = json.Unmarshal(customNS, &row.Order.CustomNameservers)
		}
		items = append(items, row)
	}
	return items, total, rows.Err()
}

const kycDocSelectCols = `
	id, organization_id, registration_id, order_id, domain_name, doc_type, doc_label,
	filename, content_type, size_bytes, provider_document_id, provider_object_key,
	status, reject_reason, uploaded_by, reviewed_at, created_at, updated_at
`

func scanKYCDocument(row pgx.Row) (domain.KYCDocument, error) {
	var d domain.KYCDocument
	var status string
	err := row.Scan(
		&d.ID, &d.OrganizationID, &d.RegistrationID, &d.OrderID, &d.DomainName,
		&d.DocType, &d.DocLabel, &d.Filename, &d.ContentType, &d.SizeBytes,
		&d.ProviderDocumentID, &d.ProviderObjectKey, &status, &d.RejectReason,
		&d.UploadedBy, &d.ReviewedAt, &d.CreatedAt, &d.UpdatedAt,
	)
	if err != nil {
		return domain.KYCDocument{}, err
	}
	d.Status = domain.KYCDocumentStatus(status)
	return d, nil
}

func (r *PostgresRepository) ListKYCDocumentsByRegistration(ctx context.Context, orgID, registrationID string) ([]domain.KYCDocument, error) {
	rows, err := r.db.Query(ctx, `
		SELECT `+kycDocSelectCols+`
		FROM domain_kyc_documents
		WHERE organization_id = $1 AND registration_id = $2
		ORDER BY created_at DESC
	`, orgID, registrationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []domain.KYCDocument
	for rows.Next() {
		d, err := scanKYCDocument(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, d)
	}
	return items, rows.Err()
}

func (r *PostgresRepository) CreateKYCDocument(ctx context.Context, doc domain.KYCDocument) (domain.KYCDocument, error) {
	return scanKYCDocument(r.db.QueryRow(ctx, `
		INSERT INTO domain_kyc_documents (
			organization_id, registration_id, order_id, domain_name, doc_type, doc_label,
			filename, content_type, size_bytes, provider_document_id, provider_object_key,
			status, reject_reason, uploaded_by
		)
		VALUES ($1, $2, $3, lower($4), $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		RETURNING `+kycDocSelectCols,
		doc.OrganizationID, doc.RegistrationID, doc.OrderID, strings.TrimSpace(doc.DomainName),
		strings.TrimSpace(doc.DocType), doc.DocLabel, doc.Filename, doc.ContentType, doc.SizeBytes,
		doc.ProviderDocumentID, doc.ProviderObjectKey, string(doc.Status), doc.RejectReason, doc.UploadedBy,
	))
}

func (r *PostgresRepository) SupersedePendingKYCDocuments(ctx context.Context, orgID, registrationID, docType string) error {
	_, err := r.db.Exec(ctx, `
		UPDATE domain_kyc_documents
		SET status = 'superseded', updated_at = now()
		WHERE organization_id = $1
		  AND registration_id = $2
		  AND upper(doc_type) = upper($3)
		  AND status IN ('pending_verification', 'request_info', 'rejected')
	`, orgID, registrationID, strings.TrimSpace(docType))
	return err
}

func (r *PostgresRepository) UpdateKYCDocumentStatusByProviderID(ctx context.Context, providerDocID string, status domain.KYCDocumentStatus, reason string, reviewedAt *time.Time) (bool, error) {
	pid := strings.TrimSpace(providerDocID)
	if pid == "" {
		return false, nil
	}
	tag, err := r.db.Exec(ctx, `
		UPDATE domain_kyc_documents
		SET status = $2,
		    reject_reason = CASE WHEN $2 = 'approved' THEN '' ELSE COALESCE(NULLIF($3, ''), reject_reason) END,
		    reviewed_at = COALESCE($4, reviewed_at),
		    updated_at = now()
		WHERE provider_document_id = $1
	`, pid, string(status), reason, reviewedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (r *PostgresRepository) UpdateKYCDocumentStatusByDomainAndType(ctx context.Context, domainName, docType string, status domain.KYCDocumentStatus, reason string, reviewedAt *time.Time) error {
	dn := strings.TrimSpace(domainName)
	dt := strings.TrimSpace(docType)
	if dn == "" || dt == "" {
		return nil
	}
	_, err := r.db.Exec(ctx, `
		UPDATE domain_kyc_documents
		SET status = $3,
		    reject_reason = CASE WHEN $3 = 'approved' THEN '' ELSE COALESCE(NULLIF($4, ''), reject_reason) END,
		    reviewed_at = COALESCE($5, reviewed_at),
		    updated_at = now()
		WHERE id = (
			SELECT id FROM domain_kyc_documents
			WHERE lower(domain_name) = lower($1) AND upper(doc_type) = upper($2) AND status <> 'superseded'
			ORDER BY created_at DESC
			LIMIT 1
		)
	`, dn, dt, string(status), reason, reviewedAt)
	return err
}

func (r *PostgresRepository) InsertWebhookEventIfNew(ctx context.Context, ev domain.WebhookEvent) (bool, error) {
	payload := ev.Payload
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	var id string
	err := r.db.QueryRow(ctx, `
		INSERT INTO domain_webhook_events (provider, webhook_event_id, event_type, domain_name, payload, status)
		VALUES ($1, $2, $3, NULLIF($4, ''), $5, 'received')
		ON CONFLICT (provider, webhook_event_id) DO NOTHING
		RETURNING id
	`, ev.Provider, ev.WebhookEventID, ev.EventType, ev.DomainName, payload).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (r *PostgresRepository) UpdateWebhookEventStatus(ctx context.Context, provider, webhookEventID, status, errMsg string) error {
	_, err := r.db.Exec(ctx, `
		UPDATE domain_webhook_events
		SET status = $3,
		    error_message = NULLIF($4, ''),
		    processed_at = now()
		WHERE provider = $1 AND webhook_event_id = $2
	`, provider, webhookEventID, status, errMsg)
	return err
}

var _ Repository = (*PostgresRepository)(nil)
