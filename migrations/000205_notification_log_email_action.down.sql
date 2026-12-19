ALTER TABLE notification_logs
	DROP COLUMN IF EXISTS action_url,
	DROP COLUMN IF EXISTS action_label;
