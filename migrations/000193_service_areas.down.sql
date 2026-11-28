DELETE FROM role_permissions
USING permissions
WHERE role_permissions.permission_id = permissions.id
	AND permissions.permission_name = 'service_area.manage';
DELETE FROM permissions WHERE permission_name = 'service_area.manage';

DELETE FROM product_features WHERE feature_key = 'social.max_service_areas';

DROP TABLE IF EXISTS organization_service_areas;
