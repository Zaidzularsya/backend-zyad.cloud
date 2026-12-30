DROP TABLE IF EXISTS talent_batch_comment_likes;
DROP TABLE IF EXISTS talent_batch_announcement_bookmarks;
DROP TABLE IF EXISTS talent_batch_announcement_likes;
DROP TABLE IF EXISTS talent_batch_announcement_comments;

ALTER TABLE talent_batch_announcements
    DROP CONSTRAINT IF EXISTS chk_talent_batch_announcements_category;

ALTER TABLE talent_batch_announcements
    DROP COLUMN IF EXISTS tags,
    DROP COLUMN IF EXISTS code_lang,
    DROP COLUMN IF EXISTS code_snippet,
    DROP COLUMN IF EXISTS is_mentor,
    DROP COLUMN IF EXISTS author_role,
    DROP COLUMN IF EXISTS author_name,
    DROP COLUMN IF EXISTS category;
