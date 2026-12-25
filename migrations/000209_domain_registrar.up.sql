-- Registrasi & manajemen domain reseller (IDCloudHost SRS + Cloudflare Auto-DNS).
-- Tabel katalog TLD & webhook log bersifat global/platform (tanpa RLS).
-- Tabel profil registrant, registrasi domain, dan order milik tenant memakai
-- apply_organization_rls + filter organization_id eksplisit di setiap query.

CREATE TABLE domain_tld_configs (
	tld text PRIMARY KEY,
	enabled boolean NOT NULL DEFAULT false,
	requires_documents boolean NOT NULL DEFAULT false,
	min_sld_length smallint NOT NULL DEFAULT 3 CHECK (min_sld_length >= 1),
	min_years smallint NOT NULL DEFAULT 1 CHECK (min_years >= 1),
	max_years smallint NOT NULL DEFAULT 5 CHECK (max_years >= min_years),
	markup_type text NOT NULL DEFAULT 'flat' CHECK (markup_type IN ('flat', 'percent')),
	markup_value bigint NOT NULL DEFAULT 25000 CHECK (markup_value >= 0),
	rounding_unit bigint NOT NULL DEFAULT 1000 CHECK (rounding_unit >= 1),
	cached_register_cost_idr bigint CHECK (cached_register_cost_idr IS NULL OR cached_register_cost_idr >= 0),
	cached_renew_cost_idr bigint CHECK (cached_renew_cost_idr IS NULL OR cached_renew_cost_idr >= 0),
	cost_synced_at timestamptz,
	display_order smallint NOT NULL DEFAULT 100,
	updated_by uuid REFERENCES users(id) ON DELETE SET NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE domain_webhook_events (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	provider text NOT NULL DEFAULT 'idcloudhost',
	webhook_event_id text NOT NULL,
	event_type text NOT NULL,
	domain_name text,
	payload jsonb NOT NULL DEFAULT '{}'::jsonb,
	status text NOT NULL DEFAULT 'received' CHECK (status IN ('received', 'processed', 'ignored', 'failed')),
	error_message text,
	processed_at timestamptz,
	received_at timestamptz NOT NULL DEFAULT now(),
	UNIQUE (provider, webhook_event_id)
);

CREATE INDEX idx_domain_webhook_events_type_received
	ON domain_webhook_events (event_type, received_at DESC);

CREATE TABLE domain_registrant_profiles (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
	provider text NOT NULL DEFAULT 'idcloudhost',
	provider_handle_id text,
	contact_type text NOT NULL DEFAULT 'organization' CHECK (contact_type IN ('individual', 'organization')),
	name text NOT NULL,
	organization_name text NOT NULL DEFAULT '',
	email text NOT NULL,
	phone text NOT NULL,
	street text NOT NULL,
	city text NOT NULL,
	state text NOT NULL DEFAULT '',
	postal_code text NOT NULL,
	country_code char(2) NOT NULL DEFAULT 'ID',
	is_default boolean NOT NULL DEFAULT true,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_domain_registrant_profiles_org
	ON domain_registrant_profiles (organization_id, is_default DESC, created_at DESC);

SELECT apply_organization_rls('domain_registrant_profiles'::regclass);

-- Tanpa RLS (pola organization_domains & mikrotik_router_vpns): webhook IDCloudHost mencari domain
-- berdasarkan domain_name dan admin platform/worker memantau registrasi lintas tenant. Setiap query
-- tenant wajib memfilter organization_id secara eksplisit.
CREATE TABLE domain_registrations (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
	organization_domain_id uuid REFERENCES organization_domains(id) ON DELETE SET NULL,
	provider text NOT NULL DEFAULT 'idcloudhost',
	domain_name text NOT NULL,
	tld text NOT NULL,
	status text NOT NULL DEFAULT 'provisioning' CHECK (
		status IN (
			'provisioning',
			'pending_docs',
			'active',
			'expiring_soon',
			'expired',
			'redemption',
			'transferred_out',
			'deleted',
			'failed'
		)
	),
	registrant_profile_id uuid REFERENCES domain_registrant_profiles(id) ON DELETE SET NULL,
	provider_handle_id text NOT NULL DEFAULT '',
	provider_domain_id text NOT NULL DEFAULT '',
	dns_mode text NOT NULL DEFAULT 'zyad_cloudflare' CHECK (dns_mode IN ('zyad_cloudflare', 'custom_ns')),
	cloudflare_zone_id text NOT NULL DEFAULT '',
	nameservers jsonb NOT NULL DEFAULT '[]'::jsonb,
	auto_renew boolean NOT NULL DEFAULT false,
	registered_at timestamptz,
	expires_at timestamptz,
	last_synced_at timestamptz,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now(),
	deleted_at timestamptz
);

CREATE UNIQUE INDEX uq_domain_registrations_active_name
	ON domain_registrations (lower(domain_name))
	WHERE deleted_at IS NULL AND status NOT IN ('deleted', 'failed', 'transferred_out');

CREATE INDEX idx_domain_registrations_org_status
	ON domain_registrations (organization_id, status, expires_at ASC)
	WHERE deleted_at IS NULL;

-- Tanpa RLS (pola organization_domains & mikrotik_router_vpns): listener DOKU InvoicePaid mencari order
-- berdasarkan receivable_invoice_id (scope platform), worker memproses antrean lintas tenant, dan admin
-- platform memantau order awaiting_balance/provisioning_failed. Setiap query tenant wajib memfilter
-- organization_id secara eksplisit.
CREATE TABLE domain_orders (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
	registration_id uuid REFERENCES domain_registrations(id) ON DELETE SET NULL,
	action text NOT NULL CHECK (action IN ('register', 'renew')),
	domain_name text NOT NULL,
	tld text NOT NULL,
	period_years smallint NOT NULL CHECK (period_years >= 1 AND period_years <= 10),
	registrant_profile_id uuid REFERENCES domain_registrant_profiles(id) ON DELETE SET NULL,
	dns_mode text NOT NULL DEFAULT 'zyad_cloudflare' CHECK (dns_mode IN ('zyad_cloudflare', 'custom_ns')),
	custom_nameservers jsonb NOT NULL DEFAULT '[]'::jsonb,
	cost_subtotal_idr bigint NOT NULL DEFAULT 0 CHECK (cost_subtotal_idr >= 0),
	cost_tax_idr bigint NOT NULL DEFAULT 0 CHECK (cost_tax_idr >= 0),
	cost_grand_total_idr bigint NOT NULL DEFAULT 0 CHECK (cost_grand_total_idr >= 0),
	markup_idr bigint NOT NULL DEFAULT 0 CHECK (markup_idr >= 0),
	sell_price_idr bigint NOT NULL CHECK (sell_price_idr > 0),
	receivable_invoice_id uuid,
	payment_url text NOT NULL DEFAULT '',
	paid_at timestamptz,
	status text NOT NULL DEFAULT 'pending_payment' CHECK (
		status IN (
			'pending_payment',
			'paid',
			'provisioning',
			'awaiting_balance',
			'pending_docs',
			'completed',
			'provisioning_failed',
			'cancelled',
			'refunded'
		)
	),
	provider_order_id text NOT NULL DEFAULT '',
	provider_charged_idr bigint NOT NULL DEFAULT 0,
	idempotency_key text NOT NULL UNIQUE,
	attempts smallint NOT NULL DEFAULT 0,
	last_error text NOT NULL DEFAULT '',
	next_retry_at timestamptz,
	created_by uuid REFERENCES users(id) ON DELETE SET NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_domain_orders_org_created
	ON domain_orders (organization_id, created_at DESC);

CREATE INDEX idx_domain_orders_invoice
	ON domain_orders (receivable_invoice_id)
	WHERE receivable_invoice_id IS NOT NULL;

CREATE INDEX idx_domain_orders_worker_queue
	ON domain_orders (status, next_retry_at ASC, created_at ASC)
	WHERE status IN ('paid', 'awaiting_balance', 'provisioning_failed');

-- Seed katalog TLD awal: Fase 1 aktif untuk TLD instan tanpa dokumen.
INSERT INTO domain_tld_configs (
	tld, enabled, requires_documents, min_sld_length, min_years, max_years,
	markup_type, markup_value, rounding_unit, display_order
)
VALUES
	('.com',    true,  false, 3, 1, 5, 'flat', 25000, 1000, 10),
	('.id',     true,  false, 5, 1, 5, 'flat', 30000, 1000, 20),
	('.my.id',  true,  false, 3, 1, 5, 'flat', 15000, 1000, 30),
	('.biz.id', true,  false, 3, 1, 5, 'flat', 15000, 1000, 40),
	('.net',    true,  false, 3, 1, 5, 'flat', 25000, 1000, 50),
	('.cloud',  true,  false, 3, 1, 5, 'flat', 25000, 1000, 60),
	('.online', true,  false, 3, 1, 5, 'flat', 25000, 1000, 70),
	('.co.id',  false, true,  3, 1, 5, 'flat', 35000, 1000, 80),
	('.or.id',  false, true,  3, 1, 5, 'flat', 20000, 1000, 90),
	('.sch.id', false, true,  3, 1, 5, 'flat', 20000, 1000, 100)
ON CONFLICT (tld) DO NOTHING;

-- Seed permissions untuk tenant domain store dan admin platform registrar.
WITH new_perms(permission_name, module, action, name, slug, description) AS (
	VALUES
		('domain_store.read', 'domain_store', 'read', 'domain_store.read', 'domain_store.read', 'Search domains and view tenant domain registrations and orders'),
		('domain_store.manage', 'domain_store', 'manage', 'domain_store.manage', 'domain_store.manage', 'Purchase, renew, and manage registered tenant domains'),
		('platform.domain_registrar.read', 'platform', 'domain_registrar_read', 'platform.domain_registrar.read', 'platform.domain_registrar.read', 'View domain registrar balance, TLD catalog, and order queue'),
		('platform.domain_registrar.manage', 'platform', 'domain_registrar_manage', 'platform.domain_registrar.manage', 'platform.domain_registrar.manage', 'Configure TLD markup and manage domain provisioning retries')
)
INSERT INTO permissions (permission_name, module, action, name, slug, description, created_at, updated_at)
SELECT permission_name, module, action, name, slug, description, now(), now()
FROM new_perms
ON CONFLICT (slug)
DO UPDATE SET
	permission_name = EXCLUDED.permission_name,
	module = EXCLUDED.module,
	action = EXCLUDED.action,
	name = EXCLUDED.name,
	description = EXCLUDED.description,
	updated_at = now();

WITH grants(role_slug, perm_slug) AS (
	VALUES
		('organization_owner', 'domain_store.read'),
		('organization_owner', 'domain_store.manage'),
		('owner', 'domain_store.read'),
		('owner', 'domain_store.manage'),
		('admin', 'domain_store.read'),
		('admin', 'domain_store.manage'),
		('super_admin', 'domain_store.read'),
		('super_admin', 'domain_store.manage'),
		('super_admin', 'platform.domain_registrar.read'),
		('super_admin', 'platform.domain_registrar.manage'),
		('platform_finance', 'platform.domain_registrar.read'),
		('platform_finance', 'platform.domain_registrar.manage'),
		('platform_support', 'platform.domain_registrar.read')
)
INSERT INTO role_permissions (role_id, permission_id, scope, granted_at)
SELECT r.id, p.id, 'all', now()
FROM grants g
JOIN roles r ON r.slug = g.role_slug OR r.role_name = g.role_slug
JOIN permissions p ON p.slug = g.perm_slug OR p.permission_name = g.perm_slug
ON CONFLICT (role_id, permission_id)
DO UPDATE SET
	scope = EXCLUDED.scope,
	granted_at = now();
