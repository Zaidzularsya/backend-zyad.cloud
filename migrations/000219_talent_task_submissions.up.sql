-- Talent task & questionnaire submissions (draft, submitted, graded).

CREATE TABLE IF NOT EXISTS talent_task_submissions (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    task_id         UUID NOT NULL REFERENCES talent_batch_tasks(id) ON DELETE CASCADE,
    batch_id        UUID NOT NULL REFERENCES talent_batches(id) ON DELETE CASCADE,
    user_id         UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    status          TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'submitted', 'graded')),
    submission_url  TEXT NOT NULL DEFAULT '',
    demo_url        TEXT NOT NULL DEFAULT '',
    notes           TEXT NOT NULL DEFAULT '',
    answers         JSONB NOT NULL DEFAULT '[]'::jsonb,
    qa_checks       JSONB NOT NULL DEFAULT '[]'::jsonb,
    score           SMALLINT CHECK (score IS NULL OR (score >= 0 AND score <= 100)),
    mentor_feedback TEXT NOT NULL DEFAULT '',
    submitted_at    TIMESTAMPTZ,
    graded_at       TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_talent_task_submissions_task_user UNIQUE (task_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_talent_task_submissions_batch_user
    ON talent_task_submissions (batch_id, user_id);
