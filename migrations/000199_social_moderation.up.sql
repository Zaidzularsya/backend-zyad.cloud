-- Social moderation (stage 3c): reports, moderation state, user suspension, media quarantine,
-- storage alert dedup, permissions and notification templates.
-- Social tables are global (no RLS); authorization is enforced in the service layer.

CREATE TABLE IF NOT EXISTS social_reports (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	reporter_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	target_type text NOT NULL,
	target_id uuid NOT NULL,
	reason text NOT NULL,
	note text NULL,
	status text NOT NULL DEFAULT 'open',
	resolved_by uuid NULL REFERENCES users(id) ON DELETE SET NULL,
	resolved_at timestamptz NULL,
	resolution_note text NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	CONSTRAINT social_reports_target_type_check CHECK (target_type IN ('post', 'comment', 'user')),
	CONSTRAINT social_reports_reason_check
		CHECK (reason IN ('spam', 'gambling', 'pornography', 'sara', 'violence', 'fraud', 'other')),
	CONSTRAINT social_reports_status_check CHECK (status IN ('open', 'resolved', 'dismissed'))
);

-- One open report per reporter and target; reporting again is allowed once it is resolved/dismissed.
CREATE UNIQUE INDEX IF NOT EXISTS uq_social_reports_open_per_reporter
	ON social_reports (reporter_user_id, target_type, target_id) WHERE status = 'open';
CREATE INDEX IF NOT EXISTS idx_social_reports_target
	ON social_reports (target_type, target_id, status);
CREATE INDEX IF NOT EXISTS idx_social_reports_queue
	ON social_reports (status, created_at DESC);

ALTER TABLE social_posts
	ADD COLUMN IF NOT EXISTS moderation_state text NOT NULL DEFAULT 'visible',
	ADD COLUMN IF NOT EXISTS moderated_by uuid NULL,
	ADD COLUMN IF NOT EXISTS moderated_at timestamptz NULL,
	ADD COLUMN IF NOT EXISTS moderation_reason text NULL;
ALTER TABLE social_posts
	ADD CONSTRAINT social_posts_moderation_state_check
	CHECK (moderation_state IN ('visible', 'hidden_pending_review', 'removed'));

ALTER TABLE social_comments
	ADD COLUMN IF NOT EXISTS moderation_state text NOT NULL DEFAULT 'visible',
	ADD COLUMN IF NOT EXISTS moderated_by uuid NULL,
	ADD COLUMN IF NOT EXISTS moderated_at timestamptz NULL,
	ADD COLUMN IF NOT EXISTS moderation_reason text NULL;
ALTER TABLE social_comments
	ADD CONSTRAINT social_comments_moderation_state_check
	CHECK (moderation_state IN ('visible', 'removed'));

CREATE TABLE IF NOT EXISTS social_user_states (
	user_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	state text NOT NULL DEFAULT 'active',
	reason text NULL,
	until timestamptz NULL,
	actor_user_id uuid NULL,
	media_quota_bytes bigint NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now(),
	CONSTRAINT social_user_states_state_check CHECK (state IN ('active', 'suspended'))
);

-- Media quarantine: deleted-post media is moved to quarantine/<key>, never purged automatically.
ALTER TABLE social_media_objects
	ADD COLUMN IF NOT EXISTS quarantine_state text NOT NULL DEFAULT 'none',
	ADD COLUMN IF NOT EXISTS quarantined_at timestamptz NULL,
	ADD COLUMN IF NOT EXISTS quarantine_next_at timestamptz NULL,
	ADD COLUMN IF NOT EXISTS quarantine_attempts integer NOT NULL DEFAULT 0,
	-- Monotonic claim/generation token: bumped by every claim, request and late processing result, never reset.
	ADD COLUMN IF NOT EXISTS quarantine_token bigint NOT NULL DEFAULT 0;
ALTER TABLE social_media_objects
	ADD CONSTRAINT social_media_objects_quarantine_state_check
	CHECK (quarantine_state IN ('none', 'pending', 'quarantined', 'restore_pending', 'purge_pending', 'purged'));

CREATE INDEX IF NOT EXISTS idx_social_media_objects_quarantine_claim
	ON social_media_objects (quarantine_next_at)
	WHERE quarantine_state IN ('pending', 'restore_pending', 'purge_pending');

-- Backfill: media of already-deleted posts waiting for the old janitor purge now go to quarantine.
-- Media of failed posts keep their purge_after (the janitor still cleans those).
UPDATE social_media_objects m
SET quarantine_state = 'pending', purge_after = NULL, quarantine_next_at = now()
FROM social_posts p
WHERE m.post_id = p.id
	AND p.deleted_at IS NOT NULL
	AND m.purge_after IS NOT NULL
	AND m.status <> 'deleted'
	AND m.quarantine_state = 'none';

-- Dedup for storage warning emails: one per threshold per day.
CREATE TABLE IF NOT EXISTS social_storage_alerts (
	threshold integer NOT NULL,
	alert_date date NOT NULL,
	PRIMARY KEY (threshold, alert_date)
);

-- Permissions. social.moderate: tenant owner (+ admin where it exists); platform.*: super_admin only.
WITH new_permissions(permission_name, module, action, description) AS (
	VALUES
		('social.moderate', 'social', 'moderate', 'Moderate social content within the own organization'),
		('platform.social.moderate', 'social', 'platform_moderate', 'Moderate social content platform-wide (reports, hide/remove, suspend)'),
		('platform.social.purge', 'social', 'platform_purge', 'Permanently delete quarantined social media')
),
upserted_permissions AS (
	INSERT INTO permissions (permission_name, module, action, name, slug, description, created_at, updated_at)
	SELECT permission_name, module, action, permission_name, permission_name, description, now(), now()
	FROM new_permissions
	ON CONFLICT (slug)
	DO UPDATE SET permission_name = EXCLUDED.permission_name, module = EXCLUDED.module, action = EXCLUDED.action,
		name = EXCLUDED.name, description = EXCLUDED.description, updated_at = now()
	RETURNING id, permission_name
),
grants AS (
	SELECT r.id AS role_id, p.id AS permission_id
	FROM upserted_permissions p
	JOIN roles r ON
		(p.permission_name = 'social.moderate' AND r.slug IN ('organization_owner', 'admin'))
		OR (p.permission_name IN ('platform.social.moderate', 'platform.social.purge') AND r.slug = 'super_admin')
)
INSERT INTO role_permissions (role_id, permission_id, scope, granted_at)
SELECT role_id, permission_id, 'organization', now()
FROM grants
ON CONFLICT (role_id, permission_id)
DO UPDATE SET scope = EXCLUDED.scope, granted_at = EXCLUDED.granted_at;

-- Notification templates (email, sent to super admins).
INSERT INTO notification_templates (
	code, name, description, channel, locale, subject_template, body_template,
	available_variables, sample_payload, status, is_system, is_active, version, created_at, updated_at
)
VALUES
(
	'social.moderation_post_hidden',
	'Social Post Auto-Hidden',
	'Sent to super admins when a social post is hidden automatically after enough reports',
	'email',
	'id-ID',
	'Postingan disembunyikan otomatis setelah {{report_count}} laporan',
	'Sebuah postingan di {{app_name}} disembunyikan otomatis setelah menerima {{report_count}} laporan: "{{post_excerpt}}". Mohon tinjau dan putuskan untuk memulihkan atau menghapusnya: {{review_url}}',
	'[
		{"key":"app_name","description":"Application name","required":true,"example":"Zyad Cloud"},
		{"key":"post_excerpt","description":"Short excerpt of the post body","required":true,"example":"Promo judi online..."},
		{"key":"report_count","description":"Number of eligible reports","required":true,"example":"3"},
		{"key":"review_url","description":"Moderation review link","required":true,"example":"https://app.example.test/app/social/moderation"}
	]'::jsonb,
	'{
		"app_name":"Zyad Cloud",
		"post_excerpt":"Promo judi online...",
		"report_count":"3",
		"review_url":"https://app.example.test/app/social/moderation"
	}'::jsonb,
	'active', true, true, 1, now(), now()
),
(
	'social.media_storage_warning',
	'Social Media Storage Warning',
	'Sent to super admins when social media storage crosses a usage threshold',
	'email',
	'id-ID',
	'Penyimpanan media sosial mencapai {{percent}}%',
	'Penyimpanan media sosial {{app_name}} sudah terpakai {{percent}}% dari batas {{cap_bytes}} byte. Rincian: media aktif {{active_bytes}} byte, karantina {{quarantine_bytes}} byte, total {{total_bytes}} byte. Pertimbangkan memindahkan data atau menambah kapasitas sebelum penyimpanan penuh.',
	'[
		{"key":"app_name","description":"Application name","required":true,"example":"Zyad Cloud"},
		{"key":"percent","description":"Usage percent of the cap","required":true,"example":"80"},
		{"key":"active_bytes","description":"Bytes used by active media","required":true,"example":"7000000000"},
		{"key":"quarantine_bytes","description":"Bytes used by quarantined media","required":true,"example":"1000000000"},
		{"key":"total_bytes","description":"Total bytes used","required":true,"example":"8000000000"},
		{"key":"cap_bytes","description":"Configured storage cap in bytes","required":true,"example":"10000000000"}
	]'::jsonb,
	'{
		"app_name":"Zyad Cloud",
		"percent":"80",
		"active_bytes":"7000000000",
		"quarantine_bytes":"1000000000",
		"total_bytes":"8000000000",
		"cap_bytes":"10000000000"
	}'::jsonb,
	'active', true, true, 1, now(), now()
)
ON CONFLICT (code, channel, locale, version)
DO UPDATE SET
	name = EXCLUDED.name,
	description = EXCLUDED.description,
	subject_template = EXCLUDED.subject_template,
	body_template = EXCLUDED.body_template,
	available_variables = EXCLUDED.available_variables,
	sample_payload = EXCLUDED.sample_payload,
	status = 'active',
	is_system = true,
	is_active = true,
	updated_at = now()
WHERE notification_templates.is_system = true;
