DROP TABLE IF EXISTS user_notification_actors;
DROP TABLE IF EXISTS user_notifications;
DROP INDEX IF EXISTS uq_dm_messages_media;
DROP TABLE IF EXISTS dm_messages;
DROP TABLE IF EXISTS dm_participants;
DROP TABLE IF EXISTS dm_conversations;

DELETE FROM social_media_objects WHERE kind = 'dm_photo';
ALTER TABLE social_media_objects DROP CONSTRAINT IF EXISTS social_media_objects_kind_check;
ALTER TABLE social_media_objects
	ADD CONSTRAINT social_media_objects_kind_check CHECK (kind IN ('photo', 'video'));
