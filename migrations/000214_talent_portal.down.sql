DELETE FROM role_permissions
WHERE permission_id IN (
	SELECT id FROM permissions
	WHERE slug IN ('platform.talent.read', 'platform.talent.manage', 'platform.talent.export')
);

DELETE FROM permissions
WHERE slug IN ('platform.talent.read', 'platform.talent.manage', 'platform.talent.export');

DELETE FROM reserved_subdomains
WHERE label IN ('talent', 'bootcamp', 'career', 'academy');

DROP TABLE IF EXISTS talent_applications;
DROP TABLE IF EXISTS talent_batches;
