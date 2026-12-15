-- Social tenant pages (stage 3b-2b): an organization's official page, follows, and page posts.
-- Social tables are global (no RLS); visibility is enforced in the repository layer.
CREATE TABLE IF NOT EXISTS social_pages (
	organization_id uuid PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
	status text NOT NULL,
	display_name text NOT NULL,
	logo_url text NULL,
	service_area_codes text[] NOT NULL DEFAULT '{}',
	activated_by uuid NULL REFERENCES users(id) ON DELETE SET NULL,
	activated_at timestamptz NULL,
	deactivated_at timestamptz NULL,
	refreshed_at timestamptz NOT NULL DEFAULT now(),
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now(),
	CONSTRAINT social_pages_status_check CHECK (status IN ('active', 'inactive'))
);

CREATE TABLE IF NOT EXISTS social_page_follows (
	user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	organization_id uuid NOT NULL REFERENCES social_pages(organization_id) ON DELETE CASCADE,
	created_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (user_id, organization_id)
);

-- Follower count and follower listing per page.
CREATE INDEX IF NOT EXISTS idx_social_page_follows_organization
	ON social_page_follows (organization_id, created_at DESC);

-- NULL = personal post; set = post published as the organization page.
ALTER TABLE social_posts
	ADD COLUMN IF NOT EXISTS page_organization_id uuid NULL REFERENCES social_pages(organization_id) ON DELETE CASCADE;

CREATE INDEX IF NOT EXISTS idx_social_posts_page
	ON social_posts (page_organization_id, published_at DESC, id DESC)
	WHERE page_organization_id IS NOT NULL;

-- social.page.manage: only the tenant owner activates/refreshes the page and may delete any page post.
-- social.post: owner and admin (where an admin role exists) publish as the page.
-- Same idempotent pattern as migration 000193.
WITH new_permission AS (
	INSERT INTO permissions (
		permission_name, module, action, name, slug, description, created_at, updated_at
	)
	VALUES (
		'social.page.manage', 'social', 'page.manage', 'social.page.manage',
		'social.page.manage', 'Activate, deactivate and refresh the organization social page', now(), now()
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
	WHERE role_name = 'organization_owner' OR slug = 'organization_owner'
)
INSERT INTO role_permissions (role_id, permission_id, scope, granted_at)
SELECT target_roles.id, new_permission.id, 'organization', now()
FROM target_roles
CROSS JOIN new_permission
ON CONFLICT (role_id, permission_id)
DO UPDATE SET scope = EXCLUDED.scope, granted_at = EXCLUDED.granted_at;

WITH new_permission AS (
	INSERT INTO permissions (
		permission_name, module, action, name, slug, description, created_at, updated_at
	)
	VALUES (
		'social.post', 'social', 'post', 'social.post',
		'social.post', 'Publish and delete posts as the organization social page', now(), now()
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
