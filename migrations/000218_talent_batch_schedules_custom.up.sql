-- Support custom schedule phase kind and optional custom category label.

ALTER TABLE talent_batch_schedules
    ADD COLUMN IF NOT EXISTS custom_label TEXT NOT NULL DEFAULT '';

ALTER TABLE talent_batch_schedules
    DROP CONSTRAINT IF EXISTS talent_batch_schedules_phase_kind_check;

ALTER TABLE talent_batch_schedules
    ADD CONSTRAINT talent_batch_schedules_phase_kind_check
    CHECK (phase_kind IN (
        'registration',
        'learning',
        'task',
        'assessment',
        'announcement',
        'custom'
    ));
