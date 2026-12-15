DROP INDEX IF EXISTS idx_social_media_objects_reel;
DROP INDEX IF EXISTS idx_social_media_objects_claim_kind;

ALTER TABLE social_media_objects DROP CONSTRAINT IF EXISTS social_media_objects_duration_check;
ALTER TABLE social_media_objects DROP COLUMN IF EXISTS duration_ms;

-- Video rows cannot satisfy the photo-only constraint; they are removed (their
-- bucket objects are left for manual cleanup).
DELETE FROM social_media_objects WHERE kind = 'video';
ALTER TABLE social_media_objects DROP CONSTRAINT IF EXISTS social_media_objects_kind_check;
ALTER TABLE social_media_objects
	ADD CONSTRAINT social_media_objects_kind_check CHECK (kind IN ('photo'));
