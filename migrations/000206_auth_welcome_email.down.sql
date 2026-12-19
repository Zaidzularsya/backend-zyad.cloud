DELETE FROM notification_templates
WHERE code = 'auth.welcome'
	AND channel = 'email'
	AND locale = 'id-ID'
	AND version = 1
	AND is_system = true;

ALTER TABLE users DROP COLUMN IF EXISTS welcome_email_queued_at;
