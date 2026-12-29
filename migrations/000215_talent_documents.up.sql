-- Talent private profile documents (KTP, CV, certificates, portfolio, other).
-- Stored in private object storage and accessible only to the owning talent (and Super Admin).

CREATE TABLE IF NOT EXISTS talent_documents (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    doc_type     VARCHAR(32) NOT NULL CHECK (doc_type IN ('ktp', 'cv', 'certificate', 'portfolio', 'other')),
    title        VARCHAR(150) NOT NULL DEFAULT '',
    file_name    VARCHAR(255) NOT NULL,
    content_type VARCHAR(120) NOT NULL,
    file_size    BIGINT NOT NULL CHECK (file_size > 0),
    object_key   TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_talent_documents_user_created
    ON talent_documents (user_id, created_at DESC);
