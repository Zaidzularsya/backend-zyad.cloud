DROP INDEX IF EXISTS idx_talent_task_submissions_task_status;

-- revision_requested does not exist in the previous schema; the work was submitted before review.
UPDATE talent_task_submissions SET status = 'submitted' WHERE status = 'revision_requested';
ALTER TABLE talent_task_submissions DROP CONSTRAINT IF EXISTS talent_task_submissions_status_check;
ALTER TABLE talent_task_submissions ADD CONSTRAINT talent_task_submissions_status_check
    CHECK (status IN ('draft', 'submitted', 'graded'));

ALTER TABLE talent_task_submissions
    DROP COLUMN IF EXISTS graded_by,
    DROP COLUMN IF EXISTS question_scores,
    DROP COLUMN IF EXISTS answer_map;
ALTER TABLE talent_batch_tasks DROP COLUMN IF EXISTS config;
