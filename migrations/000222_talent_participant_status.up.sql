-- One participant status per person per batch, separate from the batch phase (schedules)
-- and from the skill level (level_result, set only when somebody graduates).

ALTER TABLE talent_applications DROP CONSTRAINT IF EXISTS talent_applications_status_check;
ALTER TABLE talent_applications ADD CONSTRAINT talent_applications_status_check CHECK (status IN (
    'registered', 'invited', 'waitlisted', 'accepted', 'project',
    'listener', 'graduated', 'alumni', 'rejected', 'withdrawn'
));

ALTER TABLE talent_applications
    ADD COLUMN IF NOT EXISTS level_result TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS previous_status TEXT NOT NULL DEFAULT '';

ALTER TABLE talent_applications ADD CONSTRAINT talent_applications_level_result_check CHECK (
    (status = 'graduated' AND level_result IN ('L1', 'L2'))
    OR (status <> 'graduated' AND level_result = '')
);

-- Which part of the program a task or material belongs to. It decides who may open it.
ALTER TABLE talent_batch_tasks
    ADD COLUMN IF NOT EXISTS phase TEXT NOT NULL DEFAULT 'class'
    CONSTRAINT talent_batch_tasks_phase_check CHECK (phase IN ('selection', 'class', 'project'));
ALTER TABLE talent_batch_materials
    ADD COLUMN IF NOT EXISTS phase TEXT NOT NULL DEFAULT 'class'
    CONSTRAINT talent_batch_materials_phase_check CHECK (phase IN ('selection', 'class', 'project'));

UPDATE talent_batch_tasks SET phase = 'project' WHERE kind = 'project_requirement';
UPDATE talent_batch_tasks SET phase = 'selection' WHERE stage_label ILIKE '%seleksi%';
UPDATE talent_batch_materials SET phase = 'selection' WHERE week_label ILIKE '%seleksi%';
