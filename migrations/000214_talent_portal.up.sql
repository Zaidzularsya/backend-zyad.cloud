-- Portal Talent & Bootcamp Zero to Project (Rilis 1).
-- Modul milik organisasi platform (Super Admin). Tabel tanpa RLS tenant karena peserta
-- bootcamp tidak memiliki workspace tenant; isolasi dijamin lewat filter user_id pada
-- endpoint /talent/me/* dan permission platform.talent.* pada endpoint /platform/talent/*.

CREATE TABLE talent_batches (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	slug text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9]+(?:-[a-z0-9]+)*$'),
	title text NOT NULL,
	description text NOT NULL DEFAULT '',
	status text NOT NULL DEFAULT 'open' CHECK (status IN ('draft', 'open', 'closed', 'archived')),
	capacity integer NOT NULL DEFAULT 20 CHECK (capacity >= 1),
	registration_opens_at timestamptz,
	registration_closes_at timestamptz,
	starts_at timestamptz,
	ends_at timestamptz,
	created_by uuid REFERENCES users(id) ON DELETE SET NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_talent_batches_status_created
	ON talent_batches (status, created_at DESC);

CREATE TABLE talent_applications (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	batch_id uuid NOT NULL REFERENCES talent_batches(id) ON DELETE RESTRICT,
	user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	full_name text NOT NULL,
	email text NOT NULL,
	whatsapp text NOT NULL,
	city text NOT NULL,
	background text NOT NULL CHECK (
		background IN (
			'non_tech',
			'student',
			'it_support',
			'network_infra',
			'junior_dev',
			'career_switcher',
			'other'
		)
	),
	experience_summary text NOT NULL DEFAULT '',
	role_interest text NOT NULL DEFAULT 'solution_engineer' CHECK (
		role_interest IN (
			'solution_engineer',
			'analyst_coordinator',
			'builder',
			'qa',
			'data_ops'
		)
	),
	device_specs text NOT NULL,
	weekly_hours smallint NOT NULL CHECK (weekly_hours >= 1 AND weekly_hours <= 80),
	motivation text NOT NULL,
	portfolio_url text NOT NULL DEFAULT '',
	expected_rate_amount bigint NOT NULL CHECK (expected_rate_amount > 0),
	expected_rate_unit text NOT NULL CHECK (expected_rate_unit IN ('per_project', 'per_week', 'per_month')),
	rate_notes text NOT NULL DEFAULT '',
	is_age_18_plus boolean NOT NULL DEFAULT false CHECK (is_age_18_plus = true),
	consent_selection_data boolean NOT NULL DEFAULT false CHECK (consent_selection_data = true),
	consent_selection_at timestamptz NOT NULL DEFAULT now(),
	consent_client_sharing boolean NOT NULL DEFAULT false,
	consent_client_sharing_at timestamptz,
	status text NOT NULL DEFAULT 'registered' CHECK (
		status IN ('registered', 'invited', 'accepted', 'waitlisted', 'rejected')
	),
	admin_notes text NOT NULL DEFAULT '',
	reviewed_by uuid REFERENCES users(id) ON DELETE SET NULL,
	reviewed_at timestamptz,
	data_deletion_requested_at timestamptz,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now(),
	CONSTRAINT uq_talent_applications_batch_user UNIQUE (batch_id, user_id)
);

CREATE INDEX idx_talent_applications_batch_status_created
	ON talent_applications (batch_id, status, created_at DESC);

CREATE INDEX idx_talent_applications_user_created
	ON talent_applications (user_id, created_at DESC);

-- Seed batch percontohan awal.
INSERT INTO talent_batches (slug, title, description, status, capacity)
VALUES (
	'batch-1-zero-to-project',
	'Bootcamp Zero to Project: Freelance Solution Engineering - Batch 1',
	'Batch percontohan gratis 8 minggu (4 minggu fondasi + 4 minggu proyek tim studi kasus nyata) menuju talent pool freelance Solution Engineer Zyad Cloud.',
	'open',
	20
)
ON CONFLICT (slug) DO NOTHING;

-- Cadangkan label subdomain portal talent & bootcamp agar tidak bisa diklaim tenant.
INSERT INTO reserved_subdomains (label, reason)
VALUES
	('talent', 'Portal talent dan bootcamp Zyad Cloud'),
	('bootcamp', 'Subdomain program bootcamp Zyad Cloud'),
	('career', 'Subdomain karier Zyad Cloud'),
	('academy', 'Subdomain akademi Zyad Cloud')
ON CONFLICT (label) DO NOTHING;

-- Seed permissions khusus Super Admin untuk modul talent.
WITH new_perms(permission_name, module, action, name, slug, description) AS (
	VALUES
		('platform.talent.read', 'platform', 'talent_read', 'platform.talent.read', 'platform.talent.read', 'View talent batches and bootcamp applications'),
		('platform.talent.manage', 'platform', 'talent_manage', 'platform.talent.manage', 'platform.talent.manage', 'Manage talent batches, applicant statuses, and internal review notes'),
		('platform.talent.export', 'platform', 'talent_export', 'platform.talent.export', 'platform.talent.export', 'Export talent applications to CSV')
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
		('super_admin', 'platform.talent.read'),
		('super_admin', 'platform.talent.manage'),
		('super_admin', 'platform.talent.export')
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
