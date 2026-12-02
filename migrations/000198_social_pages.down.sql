DELETE FROM role_permissions
USING permissions
WHERE role_permissions.permission_id = permissions.id
	AND permissions.permission_name IN ('social.page.manage', 'social.post');
DELETE FROM permissions WHERE permission_name IN ('social.page.manage', 'social.post');

-- up -> down -> up is NOT lossless: page posts cannot survive without
-- page_organization_id (they would turn into personal posts of the staff
-- author), so they are soft-deleted first and their media is scheduled for
-- purge the same way PostRepository.SoftDelete does (30 days retention,
-- repository.MediaPurgeRetention). Page follows and social_pages rows are dropped.
UPDATE social_media_objects m SET purge_after = now() + interval '30 days'
FROM social_posts p
WHERE m.post_id = p.id AND p.page_organization_id IS NOT NULL AND p.deleted_at IS NULL
	AND m.status <> 'deleted';
UPDATE social_posts SET deleted_at = now()
WHERE page_organization_id IS NOT NULL AND deleted_at IS NULL;

DROP INDEX IF EXISTS idx_social_posts_page;
ALTER TABLE social_posts DROP COLUMN IF EXISTS page_organization_id;

DROP TABLE IF EXISTS social_page_follows;
DROP TABLE IF EXISTS social_pages;
