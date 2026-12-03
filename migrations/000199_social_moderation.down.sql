DELETE FROM notification_templates
WHERE code IN ('social.moderation_post_hidden', 'social.media_storage_warning')
	AND channel = 'email'
	AND locale = 'id-ID'
	AND version = 1
	AND is_system = true;

DELETE FROM role_permissions
USING permissions
WHERE role_permissions.permission_id = permissions.id
	AND permissions.permission_name IN ('social.moderate', 'platform.social.moderate', 'platform.social.purge');
DELETE FROM permissions
WHERE permission_name IN ('social.moderate', 'platform.social.moderate', 'platform.social.purge');

DROP TABLE IF EXISTS social_storage_alerts;

DROP INDEX IF EXISTS idx_social_media_objects_quarantine_claim;
ALTER TABLE social_media_objects DROP CONSTRAINT IF EXISTS social_media_objects_quarantine_state_check;
ALTER TABLE social_media_objects
	DROP COLUMN IF EXISTS quarantine_token,
	DROP COLUMN IF EXISTS quarantine_attempts,
	DROP COLUMN IF EXISTS quarantine_next_at,
	DROP COLUMN IF EXISTS quarantined_at,
	DROP COLUMN IF EXISTS quarantine_state;

DROP TABLE IF EXISTS social_user_states;

ALTER TABLE social_comments DROP CONSTRAINT IF EXISTS social_comments_moderation_state_check;
ALTER TABLE social_comments
	DROP COLUMN IF EXISTS moderation_reason,
	DROP COLUMN IF EXISTS moderated_at,
	DROP COLUMN IF EXISTS moderated_by,
	DROP COLUMN IF EXISTS moderation_state;

ALTER TABLE social_posts DROP CONSTRAINT IF EXISTS social_posts_moderation_state_check;
ALTER TABLE social_posts
	DROP COLUMN IF EXISTS moderation_reason,
	DROP COLUMN IF EXISTS moderated_at,
	DROP COLUMN IF EXISTS moderated_by,
	DROP COLUMN IF EXISTS moderation_state;

DROP TABLE IF EXISTS social_reports;
