DROP TABLE IF EXISTS social_platform_settings;
DROP TABLE IF EXISTS social_post_revisions;

ALTER TABLE social_posts
	DROP COLUMN IF EXISTS edit_count,
	DROP COLUMN IF EXISTS edited_at;
