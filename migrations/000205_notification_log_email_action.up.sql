ALTER TABLE notification_logs
	ADD COLUMN action_url text NULL,
	ADD COLUMN action_label varchar(100) NULL;
