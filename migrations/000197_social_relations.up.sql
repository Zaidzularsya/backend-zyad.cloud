-- Social relations (stage 3b-2a): follows, blocks, mutes, saved posts.
-- Global tables (no RLS); visibility is enforced in the repository layer.
CREATE TABLE IF NOT EXISTS social_follows (
	follower_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	followee_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (follower_user_id, followee_user_id),
	CONSTRAINT social_follows_not_self CHECK (follower_user_id <> followee_user_id)
);
-- Followers list and follower count.
CREATE INDEX IF NOT EXISTS idx_social_follows_followee
	ON social_follows (followee_user_id, created_at DESC);

CREATE TABLE IF NOT EXISTS social_blocks (
	blocker_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	blocked_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (blocker_user_id, blocked_user_id),
	CONSTRAINT social_blocks_not_self CHECK (blocker_user_id <> blocked_user_id)
);
-- Reverse lookup for two-way block checks.
CREATE INDEX IF NOT EXISTS idx_social_blocks_blocked
	ON social_blocks (blocked_user_id);

CREATE TABLE IF NOT EXISTS social_mutes (
	muter_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	muted_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (muter_user_id, muted_user_id),
	CONSTRAINT social_mutes_not_self CHECK (muter_user_id <> muted_user_id)
);

CREATE TABLE IF NOT EXISTS social_saves (
	user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	post_id uuid NOT NULL REFERENCES social_posts(id) ON DELETE CASCADE,
	created_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (user_id, post_id)
);
-- Saved list keyset (created_at, post_id).
CREATE INDEX IF NOT EXISTS idx_social_saves_user
	ON social_saves (user_id, created_at DESC, post_id);
