-- settlement.read dan service_area.manage untuk super_admin sengaja dibiarkan:
-- grant itu tidak bisa dibedakan dari yang sudah ada sebelum migration ini.
DELETE FROM role_permissions
WHERE role_id IN (
	SELECT id FROM roles
	WHERE slug IN ('platform_support', 'platform_sales', 'platform_finance', 'platform_marketing')
);

DELETE FROM roles
WHERE slug IN ('platform_support', 'platform_sales', 'platform_finance', 'platform_marketing');

DELETE FROM role_permissions
WHERE permission_id IN (SELECT id FROM permissions WHERE permission_name = 'platform.console.access');

DELETE FROM permissions WHERE permission_name = 'platform.console.access';
