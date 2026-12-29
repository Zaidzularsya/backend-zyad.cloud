-- Batch Control Center: curriculum materials (PDF + thumbnail + video link),
-- tasks/questionnaires/project requirements, and batch announcements.

CREATE TABLE IF NOT EXISTS talent_batch_materials (
    id                     UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id               UUID NOT NULL REFERENCES talent_batches(id) ON DELETE CASCADE,
    week_label             TEXT NOT NULL DEFAULT '',
    title                  TEXT NOT NULL,
    description            TEXT NOT NULL DEFAULT '',
    role_scope             TEXT NOT NULL DEFAULT 'all' CHECK (role_scope IN ('all', 'solution_engineer', 'qa')),
    duration_label         TEXT NOT NULL DEFAULT '',
    video_url              TEXT NOT NULL DEFAULT '',
    pdf_file_name          TEXT NOT NULL DEFAULT '',
    pdf_object_key         TEXT NOT NULL DEFAULT '',
    pdf_file_size          BIGINT NOT NULL DEFAULT 0,
    thumbnail_object_key   TEXT NOT NULL DEFAULT '',
    thumbnail_content_type TEXT NOT NULL DEFAULT '',
    sort_order             INTEGER NOT NULL DEFAULT 0,
    is_published           BOOLEAN NOT NULL DEFAULT true,
    created_by             UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_talent_batch_materials_batch_order
    ON talent_batch_materials (batch_id, sort_order ASC, created_at ASC);

CREATE TABLE IF NOT EXISTS talent_batch_tasks (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id       UUID NOT NULL REFERENCES talent_batches(id) ON DELETE CASCADE,
    kind           TEXT NOT NULL DEFAULT 'assignment' CHECK (kind IN ('assignment', 'questionnaire', 'project_requirement')),
    stage_label    TEXT NOT NULL DEFAULT '',
    title          TEXT NOT NULL,
    description    TEXT NOT NULL DEFAULT '',
    role_scope     TEXT NOT NULL DEFAULT 'all' CHECK (role_scope IN ('all', 'solution_engineer', 'qa')),
    deliverable    TEXT NOT NULL DEFAULT '',
    qa_criteria    TEXT NOT NULL DEFAULT '',
    questions      JSONB NOT NULL DEFAULT '[]'::jsonb,
    weight_percent SMALLINT NOT NULL DEFAULT 0 CHECK (weight_percent >= 0 AND weight_percent <= 100),
    due_at         TIMESTAMPTZ,
    sort_order     INTEGER NOT NULL DEFAULT 0,
    is_published   BOOLEAN NOT NULL DEFAULT true,
    created_by     UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_talent_batch_tasks_batch_order
    ON talent_batch_tasks (batch_id, sort_order ASC, created_at ASC);

CREATE TABLE IF NOT EXISTS talent_batch_announcements (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id     UUID NOT NULL REFERENCES talent_batches(id) ON DELETE CASCADE,
    title        TEXT NOT NULL,
    body         TEXT NOT NULL,
    is_pinned    BOOLEAN NOT NULL DEFAULT false,
    is_published BOOLEAN NOT NULL DEFAULT true,
    created_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_talent_batch_announcements_batch_created
    ON talent_batch_announcements (batch_id, is_pinned DESC, created_at DESC);
