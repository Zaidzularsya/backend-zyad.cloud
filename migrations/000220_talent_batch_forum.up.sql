-- Unified Batch Forum & Announcements Social Feed:
-- Enriches talent_batch_announcements with social feed metadata (category, author, code snippet, tags)
-- and adds threaded comments, likes, and bookmarks shared live between Super Admin and Talent.

ALTER TABLE talent_batch_announcements
    ADD COLUMN IF NOT EXISTS category     TEXT NOT NULL DEFAULT 'pengumuman',
    ADD COLUMN IF NOT EXISTS author_name  TEXT NOT NULL DEFAULT 'Tim Mentor Zyad Talent',
    ADD COLUMN IF NOT EXISTS author_role  TEXT NOT NULL DEFAULT 'Super Admin & Mentor',
    ADD COLUMN IF NOT EXISTS is_mentor    BOOLEAN NOT NULL DEFAULT true,
    ADD COLUMN IF NOT EXISTS code_snippet TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS code_lang    TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS tags         JSONB NOT NULL DEFAULT '[]'::jsonb;

ALTER TABLE talent_batch_announcements
    DROP CONSTRAINT IF EXISTS chk_talent_batch_announcements_category;

ALTER TABLE talent_batch_announcements
    ADD CONSTRAINT chk_talent_batch_announcements_category
    CHECK (category IN ('pengumuman', 'diskusi', 'tanya_qa', 'showcase'));

CREATE TABLE IF NOT EXISTS talent_batch_announcement_comments (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    announcement_id UUID NOT NULL REFERENCES talent_batch_announcements(id) ON DELETE CASCADE,
    batch_id        UUID NOT NULL REFERENCES talent_batches(id) ON DELETE CASCADE,
    user_id         UUID REFERENCES users(id) ON DELETE SET NULL,
    author_name     TEXT NOT NULL,
    author_role     TEXT NOT NULL DEFAULT '',
    is_mentor       BOOLEAN NOT NULL DEFAULT false,
    body            TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_talent_batch_ann_comments_post_created
    ON talent_batch_announcement_comments (announcement_id, created_at ASC);

CREATE INDEX IF NOT EXISTS idx_talent_batch_ann_comments_batch
    ON talent_batch_announcement_comments (batch_id);

CREATE TABLE IF NOT EXISTS talent_batch_announcement_likes (
    announcement_id UUID NOT NULL REFERENCES talent_batch_announcements(id) ON DELETE CASCADE,
    user_id         UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (announcement_id, user_id)
);

CREATE TABLE IF NOT EXISTS talent_batch_announcement_bookmarks (
    announcement_id UUID NOT NULL REFERENCES talent_batch_announcements(id) ON DELETE CASCADE,
    user_id         UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (announcement_id, user_id)
);

CREATE TABLE IF NOT EXISTS talent_batch_comment_likes (
    comment_id UUID NOT NULL REFERENCES talent_batch_announcement_comments(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (comment_id, user_id)
);
