DELETE FROM role_permissions
WHERE permission_id IN (
	SELECT id FROM permissions
	WHERE permission_name IN ('platform.mail.sender.read', 'platform.mail.sender.manage')
);

DELETE FROM permissions
WHERE permission_name IN ('platform.mail.sender.read', 'platform.mail.sender.manage');

ALTER TABLE notification_templates DROP CONSTRAINT IF EXISTS notification_templates_category_check;
ALTER TABLE notification_templates DROP COLUMN IF EXISTS category;

DROP TABLE IF EXISTS platform_mail_senders;
DROP TABLE IF EXISTS platform_mail_transports;
