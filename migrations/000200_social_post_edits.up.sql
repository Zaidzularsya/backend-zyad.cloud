-- Social post edits (phase B): edit marker, revision history for moderators and the
-- platform-wide edit window. Social tables are global (no RLS); authorization is
-- enforced in the service layer.

ALTER TABLE social_posts
	ADD COLUMN IF NOT EXISTS edited_at timestamptz NULL,
	ADD COLUMN IF NOT EXISTS edit_count integer NOT NULL DEFAULT 0;

-- One row per edit holding the version BEFORE that edit (revision = edit number).
-- media_ids are the attached media in display order; media dropped by an edit keep
-- post_id (position NULL) and go to quarantine, so moderators can still inspect them.
CREATE TABLE IF NOT EXISTS social_post_revisions (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	post_id uuid NOT NULL REFERENCES social_posts(id) ON DELETE CASCADE,
	revision integer NOT NULL,
	body text NOT NULL,
	media_ids uuid[] NOT NULL DEFAULT '{}',
	edited_by uuid NULL REFERENCES users(id) ON DELETE SET NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	CONSTRAINT social_post_revisions_post_revision_key UNIQUE (post_id, revision)
);

-- Single-row platform settings for the social module (super admin, no tenant).
-- post_edit_window_minutes: 0 = authors may edit their posts at any time.
CREATE TABLE IF NOT EXISTS social_platform_settings (
	id boolean PRIMARY KEY DEFAULT true,
	post_edit_window_minutes integer NOT NULL DEFAULT 0,
	updated_by uuid NULL REFERENCES users(id) ON DELETE SET NULL,
	updated_at timestamptz NOT NULL DEFAULT now(),
	CONSTRAINT social_platform_settings_singleton CHECK (id),
	CONSTRAINT social_platform_settings_edit_window_check CHECK (post_edit_window_minutes BETWEEN 0 AND 525600)
);

INSERT INTO social_platform_settings (id, post_edit_window_minutes) VALUES (true, 0)
ON CONFLICT (id) DO NOTHING;
