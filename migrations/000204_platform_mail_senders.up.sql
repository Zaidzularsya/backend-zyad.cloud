-- Transport SMTP dan pengirim email per kategori untuk email sistem platform.
-- Tidak ada seed transport/pengirim: tanpa baris, email tetap lewat env MAIL_*.
CREATE TABLE IF NOT EXISTS platform_mail_transports (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	name varchar(100) NOT NULL,
	host varchar(255) NOT NULL,
	port integer NOT NULL,
	security varchar(20) NOT NULL,
	username varchar(255) NOT NULL DEFAULT '',
	password_encrypted text NOT NULL DEFAULT '',
	is_active boolean NOT NULL DEFAULT true,
	last_test_at timestamp without time zone,
	last_test_status varchar(20),
	last_test_error text,
	created_by uuid,
	updated_by uuid,
	created_at timestamp without time zone NOT NULL DEFAULT now(),
	updated_at timestamp without time zone NOT NULL DEFAULT now(),
	CONSTRAINT platform_mail_transports_security_check CHECK (security IN ('ssl', 'starttls', 'none')),
	CONSTRAINT platform_mail_transports_last_test_status_check CHECK (last_test_status IS NULL OR last_test_status IN ('ok', 'failed')),
	CONSTRAINT platform_mail_transports_port_check CHECK (port BETWEEN 1 AND 65535),
	CONSTRAINT fk_platform_mail_transports_created_by FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE SET NULL,
	CONSTRAINT fk_platform_mail_transports_updated_by FOREIGN KEY (updated_by) REFERENCES users(id) ON DELETE SET NULL
);

CREATE TABLE IF NOT EXISTS platform_mail_senders (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	category varchar(30) NOT NULL,
	from_email varchar(255) NOT NULL,
	from_name varchar(150) NOT NULL DEFAULT '',
	reply_to_email varchar(255),
	reply_to_name varchar(150),
	transport_id uuid NOT NULL,
	is_active boolean NOT NULL DEFAULT true,
	created_by uuid,
	updated_by uuid,
	created_at timestamp without time zone NOT NULL DEFAULT now(),
	updated_at timestamp without time zone NOT NULL DEFAULT now(),
	CONSTRAINT platform_mail_senders_category_unique UNIQUE (category),
	CONSTRAINT platform_mail_senders_category_check CHECK (category IN ('account', 'billing', 'support', 'info')),
	CONSTRAINT fk_platform_mail_senders_transport FOREIGN KEY (transport_id) REFERENCES platform_mail_transports(id) ON DELETE RESTRICT,
	CONSTRAINT fk_platform_mail_senders_created_by FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE SET NULL,
	CONSTRAINT fk_platform_mail_senders_updated_by FOREIGN KEY (updated_by) REFERENCES users(id) ON DELETE SET NULL
);

CREATE INDEX IF NOT EXISTS idx_platform_mail_senders_transport_id ON platform_mail_senders(transport_id);

-- Kategori template: default 'support'; pemetaan eksplisit di bawah.
ALTER TABLE notification_templates
	ADD COLUMN IF NOT EXISTS category varchar(30) NOT NULL DEFAULT 'support';

ALTER TABLE notification_templates
	ADD CONSTRAINT notification_templates_category_check
	CHECK (category IN ('account', 'billing', 'support', 'info'));

UPDATE notification_templates SET category = 'account'
WHERE code IN (
	'auth.email_verification',
	'auth.password_reset',
	'auth.password_changed',
	'security.new_login',
	'user.invitation',
	'permission.updated',
	'social.customer_claim_invite'
);

UPDATE notification_templates SET category = 'billing'
WHERE code IN (
	'payment.paid',
	'landing.activation_paid',
	'receivable.invoice_send_failed',
	'receivable.payout_account_submitted',
	'receivable.payout_account_verified',
	'receivable.payout_account_rejected',
	'receivable.payout_account_assigned',
	'self_serve.workspace_suspended',
	'self_serve.workspace_reactivated'
);

UPDATE notification_templates SET category = 'support'
WHERE code IN (
	'whatsapp.session_disconnected',
	'mikrotik.isolation_task_failed',
	'social.moderation_post_hidden',
	'social.media_storage_warning',
	'crm.quotation_approved',
	'crm.quotation_revision_requested',
	'crm.sales_order_created',
	'lead.created'
);

WITH new_permissions(permission_name, action, description) AS (
	VALUES
		('platform.mail.sender.read', 'read', 'View platform mail transport and senders'),
		('platform.mail.sender.manage', 'manage', 'Manage platform mail transport and senders')
)
INSERT INTO permissions (permission_name, module, action, name, slug, description, created_at, updated_at)
SELECT permission_name, 'platform_mail', action, permission_name, permission_name, description, now(), now()
FROM new_permissions
ON CONFLICT (slug)
DO UPDATE SET
	permission_name = EXCLUDED.permission_name,
	module = EXCLUDED.module,
	action = EXCLUDED.action,
	name = EXCLUDED.name,
	description = EXCLUDED.description,
	updated_at = now();

INSERT INTO role_permissions (role_id, permission_id, scope, granted_at)
SELECT r.id, p.id, 'all', now()
FROM roles r
JOIN permissions p ON p.permission_name IN ('platform.mail.sender.read', 'platform.mail.sender.manage')
WHERE r.slug = 'super_admin'
ON CONFLICT (role_id, permission_id)
DO NOTHING;
