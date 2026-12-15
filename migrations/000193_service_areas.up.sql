-- Area Layanan tenant (social stage 2): the districts an organization serves.
-- Tenant-owned table: apply_organization_rls + explicit organization_id filter in every query.
-- Only active district-level codes are accepted; that rule is enforced by the region service
-- (the FK alone only guarantees the code exists).
CREATE TABLE IF NOT EXISTS organization_service_areas (
	organization_id uuid NOT NULL,
	region_code varchar(13) NOT NULL,
	created_by uuid NULL,
	created_at timestamp without time zone NOT NULL DEFAULT now(),
	PRIMARY KEY (organization_id, region_code),
	CONSTRAINT fk_organization_service_areas_organization_id
		FOREIGN KEY (organization_id) REFERENCES organizations(id) ON DELETE CASCADE,
	CONSTRAINT fk_organization_service_areas_region_code
		FOREIGN KEY (region_code) REFERENCES regions(code),
	CONSTRAINT fk_organization_service_areas_created_by
		FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE SET NULL
);

-- Stage 3 reads service areas by district (feed); the PK already serves per-organization reads.
CREATE INDEX IF NOT EXISTS idx_organization_service_areas_region_code
	ON organization_service_areas (region_code);

SELECT apply_organization_rls('organization_service_areas'::regclass);

-- Quota key. No entitlement row = default cap of 10 (organization/service DefaultLimitWhenAbsent).
INSERT INTO product_features (
	feature_key, module, name, description, value_type, unit, reset_strategy, is_active, created_at, updated_at
)
VALUES
	('social.max_service_areas', 'social', 'Maximum service areas', 'Maximum number of districts an organization may list as its service area', 'integer', 'district', 'never', true, now(), now())
ON CONFLICT (feature_key)
DO NOTHING;

-- service_area.manage: tenant owner and admin (where an admin role exists) edit the service area.
WITH new_permission AS (
	INSERT INTO permissions (
		permission_name, module, action, name, slug, description, created_at, updated_at
	)
	VALUES (
		'service_area.manage', 'service_area', 'manage', 'service_area.manage',
		'service_area.manage', 'Replace the own organization service area districts', now(), now()
	)
	ON CONFLICT (slug)
	DO UPDATE SET
		permission_name = EXCLUDED.permission_name,
		module = EXCLUDED.module,
		action = EXCLUDED.action,
		name = EXCLUDED.name,
		description = EXCLUDED.description,
		updated_at = now()
	RETURNING id
),
target_roles AS (
	SELECT id
	FROM roles
	WHERE role_name IN ('organization_owner', 'admin')
		OR slug IN ('organization_owner', 'admin')
)
INSERT INTO role_permissions (role_id, permission_id, scope, granted_at)
SELECT target_roles.id, new_permission.id, 'organization', now()
FROM target_roles
CROSS JOIN new_permission
ON CONFLICT (role_id, permission_id)
DO UPDATE SET scope = EXCLUDED.scope, granted_at = EXCLUDED.granted_at;
