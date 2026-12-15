-- Social video (phase C): a post holds 1-4 photos or exactly 1 video. A video reuses
-- the photo columns: key_1080 = transcoded MP4 (H.264/AAC, longest side 1280),
-- key_320 = JPEG poster, so the quarantine, purge and janitor paths cover it unchanged.

ALTER TABLE social_media_objects DROP CONSTRAINT IF EXISTS social_media_objects_kind_check;
ALTER TABLE social_media_objects
	ADD CONSTRAINT social_media_objects_kind_check CHECK (kind IN ('photo', 'video'));

ALTER TABLE social_media_objects
	ADD COLUMN IF NOT EXISTS duration_ms integer NULL;

ALTER TABLE social_media_objects DROP CONSTRAINT IF EXISTS social_media_objects_duration_check;
ALTER TABLE social_media_objects
	ADD CONSTRAINT social_media_objects_duration_check CHECK (duration_ms IS NULL OR duration_ms > 0);

-- Worker claims per kind (videos run on their own longer lease).
CREATE INDEX IF NOT EXISTS idx_social_media_objects_claim_kind
	ON social_media_objects (kind, next_attempt_at) WHERE status IN ('queued', 'processing');

-- Reels: a ready, vertical video of at most 3 minutes.
CREATE INDEX IF NOT EXISTS idx_social_media_objects_reel
	ON social_media_objects (post_id)
	WHERE kind = 'video' AND status = 'ready' AND quarantine_state = 'none'
	  AND height > width AND duration_ms <= 180000;
