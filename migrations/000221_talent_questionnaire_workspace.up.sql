-- Questionnaire builder config, answers keyed by question id, and mentor review.

ALTER TABLE talent_batch_tasks
    ADD COLUMN IF NOT EXISTS config JSONB NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE talent_task_submissions
    ADD COLUMN IF NOT EXISTS answer_map JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS question_scores JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS graded_by UUID REFERENCES users(id) ON DELETE SET NULL;

ALTER TABLE talent_task_submissions DROP CONSTRAINT IF EXISTS talent_task_submissions_status_check;
ALTER TABLE talent_task_submissions ADD CONSTRAINT talent_task_submissions_status_check
    CHECK (status IN ('draft', 'submitted', 'revision_requested', 'graded'));

-- Existing answers are positional. Give each question a stable id (q1, q2, ...) and
-- key the answers by it, so reordering questions no longer shifts old answers.
UPDATE talent_batch_tasks t
SET questions = (
    SELECT jsonb_agg(
        CASE WHEN COALESCE(q.item->>'id', '') <> '' THEN q.item
             ELSE q.item || jsonb_build_object('id', 'q' || q.ord) END
        ORDER BY q.ord)
    FROM jsonb_array_elements(t.questions) WITH ORDINALITY AS q(item, ord)
)
WHERE jsonb_array_length(t.questions) > 0;

UPDATE talent_task_submissions s
SET answer_map = COALESCE((
    SELECT jsonb_object_agg('q' || a.ord, jsonb_build_array(a.val))
    FROM jsonb_array_elements_text(s.answers) WITH ORDINALITY AS a(val, ord)
    WHERE btrim(a.val) <> ''
), '{}'::jsonb)
WHERE jsonb_array_length(s.answers) > 0;

CREATE INDEX IF NOT EXISTS idx_talent_task_submissions_task_status
    ON talent_task_submissions (task_id, status);
