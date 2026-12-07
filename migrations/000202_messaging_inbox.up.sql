-- Direct messages (1:1) and per-user notification inbox.

CREATE TABLE IF NOT EXISTS dm_conversations (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	user_low_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	user_high_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	last_message_id uuid NULL,
	last_message_at timestamptz NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	CONSTRAINT dm_conversations_pair_key UNIQUE (user_low_id, user_high_id),
	CONSTRAINT dm_conversations_order_check CHECK (user_low_id < user_high_id)
);

CREATE TABLE IF NOT EXISTS dm_participants (
	conversation_id uuid NOT NULL REFERENCES dm_conversations(id) ON DELETE CASCADE,
	user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	last_read_message_id uuid NULL,
	last_read_at timestamptz NULL,
	unread_count integer NOT NULL DEFAULT 0,
	cleared_before timestamptz NULL,
	hidden boolean NOT NULL DEFAULT false,
	PRIMARY KEY (conversation_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_dm_participants_user_visible
	ON dm_participants (user_id) WHERE NOT hidden;

CREATE TABLE IF NOT EXISTS dm_messages (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	conversation_id uuid NOT NULL REFERENCES dm_conversations(id) ON DELETE CASCADE,
	sender_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	body text NOT NULL DEFAULT '',
	media_id uuid NULL REFERENCES social_media_objects(id) ON DELETE SET NULL,
	client_id uuid NOT NULL,
	created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
	deleted_at timestamptz NULL,
	CONSTRAINT dm_messages_sender_client_key UNIQUE (sender_user_id, client_id),
	CONSTRAINT dm_messages_body_len_check CHECK (char_length(body) <= 4000)
);
CREATE INDEX IF NOT EXISTS idx_dm_messages_conversation
	ON dm_messages (conversation_id, created_at DESC, id DESC);
-- A DM photo belongs to exactly one message.
CREATE UNIQUE INDEX IF NOT EXISTS uq_dm_messages_media
	ON dm_messages (media_id) WHERE media_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS user_notifications (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	type text NOT NULL,
	organization_id uuid NULL REFERENCES organizations(id) ON DELETE CASCADE,
	actor_user_id uuid NULL REFERENCES users(id) ON DELETE SET NULL,
	actor_count integer NOT NULL DEFAULT 1,
	target_type text NOT NULL DEFAULT '',
	target_id uuid NULL,
	group_key text NULL,
	dedupe_key text NULL,
	data jsonb NOT NULL DEFAULT '{}'::jsonb,
	read_at timestamptz NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now(),
	CONSTRAINT user_notifications_type_check CHECK (type IN (
		'social.like', 'social.comment', 'social.reply', 'social.follow', 'social.post_hidden',
		'crm.lead_assigned', 'billing.invoice_issued', 'billing.invoice_due'
	))
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_user_notifications_unread_group
	ON user_notifications (user_id, group_key) WHERE read_at IS NULL AND group_key IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_user_notifications_dedupe
	ON user_notifications (user_id, dedupe_key) WHERE dedupe_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_user_notifications_inbox
	ON user_notifications (user_id, updated_at DESC, id DESC);

-- Distinct actors per grouped notification, so the same actor is not counted twice.
CREATE TABLE IF NOT EXISTS user_notification_actors (
	notification_id uuid NOT NULL REFERENCES user_notifications(id) ON DELETE CASCADE,
	actor_user_id uuid NOT NULL,
	PRIMARY KEY (notification_id, actor_user_id)
);

-- DM photos reuse social_media_objects (post_id stays NULL).
ALTER TABLE social_media_objects DROP CONSTRAINT IF EXISTS social_media_objects_kind_check;
ALTER TABLE social_media_objects
	ADD CONSTRAINT social_media_objects_kind_check CHECK (kind IN ('photo', 'video', 'dm_photo'));
