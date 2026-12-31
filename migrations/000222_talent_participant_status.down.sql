ALTER TABLE talent_batch_materials DROP COLUMN IF EXISTS phase;
ALTER TABLE talent_batch_tasks DROP COLUMN IF EXISTS phase;

ALTER TABLE talent_applications DROP CONSTRAINT IF EXISTS talent_applications_level_result_check;
ALTER TABLE talent_applications
    DROP COLUMN IF EXISTS previous_status,
    DROP COLUMN IF EXISTS level_result;

-- Lossy: the previous schema only knows accepted/rejected for these people.
UPDATE talent_applications SET status = 'accepted'
    WHERE status IN ('project', 'listener', 'graduated', 'alumni');
UPDATE talent_applications SET status = 'rejected' WHERE status = 'withdrawn';

ALTER TABLE talent_applications DROP CONSTRAINT IF EXISTS talent_applications_status_check;
ALTER TABLE talent_applications ADD CONSTRAINT talent_applications_status_check
    CHECK (status IN ('registered', 'invited', 'accepted', 'waitlisted', 'rejected'));
