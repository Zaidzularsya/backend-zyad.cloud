-- Social feed (stage 3b-1): posts, photo objects, regions snapshot, likes, comments.
-- Social tables are global (no RLS); visibility is enforced in the repository layer.
CREATE TABLE IF NOT EXISTS social_posts (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	author_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	body text NOT NULL DEFAULT '',
	status text NOT NULL,
	failure_reason text NULL,
	like_count integer NOT NULL DEFAULT 0,
	comment_count integer NOT NULL DEFAULT 0,
	created_at timestamptz NOT NULL DEFAULT now(),
	published_at timestamptz NULL,
	deleted_at timestamptz NULL,
	deleted_by uuid NULL REFERENCES users(id) ON DELETE SET NULL,
	CONSTRAINT social_posts_status_check CHECK (status IN ('processing', 'published', 'failed'))
);

CREATE INDEX IF NOT EXISTS idx_social_posts_feed
	ON social_posts (published_at DESC, id DESC)
	WHERE status = 'published' AND deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_social_posts_author
	ON social_posts (author_user_id, created_at DESC);

CREATE TABLE IF NOT EXISTS social_media_objects (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	owner_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	kind text NOT NULL,
	status text NOT NULL,
	source_key text NULL,
	content_type text NULL,
	declared_bytes bigint NULL,
	size_bytes bigint NOT NULL DEFAULT 0,
	key_1080 text NULL,
	key_320 text NULL,
	width integer NULL,
	height integer NULL,
	post_id uuid NULL REFERENCES social_posts(id) ON DELETE CASCADE,
	position smallint NULL,
	attempts smallint NOT NULL DEFAULT 0,
	lease_until timestamptz NULL,
	next_attempt_at timestamptz NULL,
	error text NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	processed_at timestamptz NULL,
	deleted_at timestamptz NULL,
	purge_after timestamptz NULL,
	CONSTRAINT social_media_objects_kind_check CHECK (kind IN ('photo')),
	CONSTRAINT social_media_objects_status_check
		CHECK (status IN ('uploading', 'queued', 'processing', 'ready', 'failed', 'deleted')),
	CONSTRAINT social_media_objects_position_check CHECK (position IS NULL OR position BETWEEN 0 AND 3),
	CONSTRAINT social_media_objects_post_position_key UNIQUE (post_id, position)
);

-- Per-user quota sum and worker claim queries.
CREATE INDEX IF NOT EXISTS idx_social_media_objects_owner
	ON social_media_objects (owner_user_id) WHERE status <> 'deleted';
CREATE INDEX IF NOT EXISTS idx_social_media_objects_claim
	ON social_media_objects (next_attempt_at) WHERE status IN ('queued', 'processing');
CREATE INDEX IF NOT EXISTS idx_social_media_objects_purge
	ON social_media_objects (purge_after) WHERE purge_after IS NOT NULL;

-- Snapshot of user_profiles.region_code at posting time.
CREATE TABLE IF NOT EXISTS social_post_regions (
	post_id uuid NOT NULL REFERENCES social_posts(id) ON DELETE CASCADE,
	region_code varchar(13) NOT NULL REFERENCES regions(code),
	PRIMARY KEY (post_id, region_code)
);
CREATE INDEX IF NOT EXISTS idx_social_post_regions_region_code ON social_post_regions (region_code);

CREATE TABLE IF NOT EXISTS social_post_likes (
	post_id uuid NOT NULL REFERENCES social_posts(id) ON DELETE CASCADE,
	user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (post_id, user_id)
);

CREATE TABLE IF NOT EXISTS social_comments (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	post_id uuid NOT NULL REFERENCES social_posts(id) ON DELETE CASCADE,
	author_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	parent_comment_id uuid NULL REFERENCES social_comments(id) ON DELETE CASCADE,
	body text NOT NULL,
	reply_count integer NOT NULL DEFAULT 0,
	created_at timestamptz NOT NULL DEFAULT now(),
	deleted_at timestamptz NULL,
	deleted_by uuid NULL REFERENCES users(id) ON DELETE SET NULL
);

CREATE INDEX IF NOT EXISTS idx_social_comments_top
	ON social_comments (post_id, created_at, id)
	WHERE parent_comment_id IS NULL AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_social_comments_replies
	ON social_comments (parent_comment_id, created_at, id)
	WHERE deleted_at IS NULL;
