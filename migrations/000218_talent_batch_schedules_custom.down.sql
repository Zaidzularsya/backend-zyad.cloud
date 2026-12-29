UPDATE talent_batch_schedules SET phase_kind = 'announcement' WHERE phase_kind = 'custom';

ALTER TABLE talent_batch_schedules
    DROP CONSTRAINT IF EXISTS talent_batch_schedules_phase_kind_check;

ALTER TABLE talent_batch_schedules
    ADD CONSTRAINT talent_batch_schedules_phase_kind_check
    CHECK (phase_kind IN (
        'registration',
        'learning',
        'task',
        'assessment',
        'announcement'
    ));

ALTER TABLE talent_batch_schedules
    DROP COLUMN IF EXISTS custom_label;
