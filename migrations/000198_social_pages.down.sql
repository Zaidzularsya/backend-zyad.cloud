DELETE FROM role_permissions
USING permissions
WHERE role_permissions.permission_id = permissions.id
	AND permissions.permission_name IN ('social.page.manage', 'social.post');
DELETE FROM permissions WHERE permission_name IN ('social.page.manage', 'social.post');

DROP INDEX IF EXISTS idx_social_posts_page;
ALTER TABLE social_posts DROP COLUMN IF EXISTS page_organization_id;

DROP TABLE IF EXISTS social_page_follows;
DROP TABLE IF EXISTS social_pages;
