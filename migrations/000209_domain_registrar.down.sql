DELETE FROM role_permissions
WHERE permission_id IN (
	SELECT id FROM permissions
	WHERE slug IN (
		'domain_store.read',
		'domain_store.manage',
		'platform.domain_registrar.read',
		'platform.domain_registrar.manage'
	)
);

DELETE FROM permissions
WHERE slug IN (
	'domain_store.read',
	'domain_store.manage',
	'platform.domain_registrar.read',
	'platform.domain_registrar.manage'
);

DROP TABLE IF EXISTS domain_orders;
DROP TABLE IF EXISTS domain_registrations;
DROP TABLE IF EXISTS domain_registrant_profiles;
DROP TABLE IF EXISTS domain_webhook_events;
DROP TABLE IF EXISTS domain_tld_configs;
