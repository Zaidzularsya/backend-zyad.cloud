-- Role template staf platform (global, tanpa organization_id) + permission
-- platform.console.access. Idempoten.
WITH console_permission AS (
	INSERT INTO permissions (permission_name, module, action, name, slug, description, created_at, updated_at)
	VALUES (
		'platform.console.access',
		'platform',
		'console_access',
		'platform.console.access',
		'platform.console.access',
		'Access the platform console',
		now(),
		now()
	)
	ON CONFLICT (slug)
	DO UPDATE SET
		permission_name = EXCLUDED.permission_name,
		module = EXCLUDED.module,
		action = EXCLUDED.action,
		name = EXCLUDED.name,
		description = EXCLUDED.description,
		updated_at = now()
	RETURNING id
)
SELECT count(*) FROM console_permission;

WITH staff_roles(slug, role_name, description) AS (
	VALUES
		('platform_support', 'Support', 'Platform staff: tenant and user support'),
		('platform_sales', 'Sales', 'Platform staff: sales and CRM'),
		('platform_finance', 'Finance', 'Platform staff: billing and finance'),
		('platform_marketing', 'Marketing', 'Platform staff: marketing site content')
)
INSERT INTO roles (role_name, slug, description, is_system, created_at, updated_at)
SELECT role_name, slug, description, true, now(), now()
FROM staff_roles
ON CONFLICT (slug)
DO UPDATE SET
	role_name = EXCLUDED.role_name,
	description = EXCLUDED.description,
	is_system = true,
	updated_at = now();

WITH grants(role_slug, permission_name) AS (
	VALUES
		('platform_support', 'platform.console.access'),
		('platform_support', 'platform.organization.read'),
		('platform_support', 'platform.organization.impersonate'),
		('platform_support', 'user.read'),
		('platform_support', 'user.update_status'),
		('platform_support', 'user.session.read'),
		('platform_support', 'user.session.revoke'),
		('platform_support', 'platform.social.moderate'),
		('platform_support', 'notification_log.read'),
		('platform_support', 'notification_log.retry'),
		('platform_support', 'audit.read'),
		('platform_sales', 'platform.console.access'),
		('platform_sales', 'lead.assign'),
		('platform_sales', 'lead.convert'),
		('platform_sales', 'lead.create'),
		('platform_sales', 'lead.delete'),
		('platform_sales', 'lead.read'),
		('platform_sales', 'lead.restore'),
		('platform_sales', 'lead.update'),
		('platform_sales', 'contact.create'),
		('platform_sales', 'contact.delete'),
		('platform_sales', 'contact.read'),
		('platform_sales', 'contact.restore'),
		('platform_sales', 'contact.update'),
		('platform_sales', 'company.create'),
		('platform_sales', 'company.delete'),
		('platform_sales', 'company.link_workspace'),
		('platform_sales', 'company.read'),
		('platform_sales', 'company.restore'),
		('platform_sales', 'company.update'),
		('platform_sales', 'deal.approve_discount'),
		('platform_sales', 'deal.close_lost'),
		('platform_sales', 'deal.close_won'),
		('platform_sales', 'deal.create'),
		('platform_sales', 'deal.delete'),
		('platform_sales', 'deal.move_stage'),
		('platform_sales', 'deal.read'),
		('platform_sales', 'deal.update'),
		('platform_sales', 'pipeline.read'),
		('platform_sales', 'activity.assign'),
		('platform_sales', 'activity.cancel'),
		('platform_sales', 'activity.complete'),
		('platform_sales', 'activity.create'),
		('platform_sales', 'activity.delete'),
		('platform_sales', 'activity.read'),
		('platform_sales', 'activity.update'),
		('platform_sales', 'quotation.approve'),
		('platform_sales', 'quotation.create'),
		('platform_sales', 'quotation.delete'),
		('platform_sales', 'quotation.read'),
		('platform_sales', 'quotation.reject'),
		('platform_sales', 'quotation.send'),
		('platform_sales', 'quotation.update'),
		('platform_sales', 'sales_order.confirm'),
		('platform_sales', 'sales_order.manage'),
		('platform_sales', 'sales_order.read'),
		('platform_sales', 'contract.read'),
		('platform_sales', 'catalog_product.read'),
		('platform_finance', 'platform.console.access'),
		('platform_finance', 'invoice.cancel'),
		('platform_finance', 'invoice.create'),
		('platform_finance', 'invoice.isolir_flag'),
		('platform_finance', 'invoice.mark_paid'),
		('platform_finance', 'invoice.read'),
		('platform_finance', 'invoice.record_arrears'),
		('platform_finance', 'invoice.send'),
		('platform_finance', 'invoice.update'),
		('platform_finance', 'invoice.void'),
		('platform_finance', 'contract.read'),
		('platform_finance', 'settlement.read'),
		('platform_finance', 'settlement.manage'),
		('platform_finance', 'payout_account.manage'),
		('platform_finance', 'platform.finance.arap.manage'),
		('platform_finance', 'platform.finance.arap.read'),
		('platform_finance', 'platform.finance.asset.manage'),
		('platform_finance', 'platform.finance.asset.read'),
		('platform_finance', 'platform.finance.cashbank.manage'),
		('platform_finance', 'platform.finance.cashbank.read'),
		('platform_finance', 'platform.finance.coa.manage'),
		('platform_finance', 'platform.finance.coa.read'),
		('platform_finance', 'platform.finance.journal.manage'),
		('platform_finance', 'platform.finance.journal.read'),
		('platform_finance', 'platform.finance.tax.manage'),
		('platform_finance', 'platform.finance.tax.read'),
		('platform_finance', 'platform.finance.reports.view'),
		('platform_marketing', 'platform.console.access'),
		('platform_marketing', 'landing.page.archive'),
		('platform_marketing', 'landing.page.create'),
		('platform_marketing', 'landing.page.delete'),
		('platform_marketing', 'landing.page.publish'),
		('platform_marketing', 'landing.page.read'),
		('platform_marketing', 'landing.page.restore'),
		('platform_marketing', 'landing.page.update'),
		('platform_marketing', 'landing.section.manage'),
		('platform_marketing', 'landing.media.manage'),
		('platform_marketing', 'landing.seo.manage'),
		('platform_marketing', 'landing.menu.manage'),
		('platform_marketing', 'landing.branding.read'),
		('platform_marketing', 'landing.branding.update'),
		('platform_marketing', 'landing.theme.manage'),
		('platform_marketing', 'landing.cta.manage'),
		('platform_marketing', 'landing.form.manage'),
		('platform_marketing', 'landing.domain.read'),
		('platform_marketing', 'landing.submission.read'),
		('platform_marketing', 'landing.submission.update'),
		('platform_marketing', 'landing.submission.export'),
		('platform_marketing', 'landing.preview'),
		-- super_admin: akses console + permission menu yang belum dimilikinya
		('super_admin', 'platform.console.access'),
		('super_admin', 'settlement.read'),
		('super_admin', 'service_area.manage')
)
INSERT INTO role_permissions (role_id, permission_id, scope, granted_at)
SELECT r.id, p.id, 'all', now()
FROM grants g
JOIN roles r ON r.slug = g.role_slug
JOIN permissions p ON p.permission_name = g.permission_name
-- DO NOTHING: jangan menimpa scope grant super_admin yang sudah ada.
ON CONFLICT (role_id, permission_id)
DO NOTHING;
