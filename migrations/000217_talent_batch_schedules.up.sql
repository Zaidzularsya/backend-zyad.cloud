-- Batch Schedule & Gantt Timeline: supports registration, learning, task,
-- assessment, and announcement periods per bootcamp batch.

CREATE TABLE IF NOT EXISTS talent_batch_schedules (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    batch_id     UUID NOT NULL REFERENCES talent_batches(id) ON DELETE CASCADE,
    phase_kind   TEXT NOT NULL CHECK (phase_kind IN (
        'registration',
        'learning',
        'task',
        'assessment',
        'announcement'
    )),
    title        TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    starts_at    TIMESTAMPTZ NOT NULL,
    ends_at      TIMESTAMPTZ NOT NULL,
    sort_order   INTEGER NOT NULL DEFAULT 0,
    is_published BOOLEAN NOT NULL DEFAULT true,
    created_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_talent_batch_schedules_range CHECK (ends_at >= starts_at)
);

CREATE INDEX IF NOT EXISTS idx_talent_batch_schedules_batch_order
    ON talent_batch_schedules (batch_id, starts_at ASC, sort_order ASC, created_at ASC);

-- Idempotent seed for Batch 1 timeline (WIB / +07:00)
DO $$
DECLARE
    v_batch_id UUID;
BEGIN
    SELECT id INTO v_batch_id
    FROM talent_batches
    WHERE slug = 'batch-1-zero-to-project'
    LIMIT 1;

    IF v_batch_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM talent_batch_schedules WHERE batch_id = v_batch_id
    ) THEN
        INSERT INTO talent_batch_schedules (
            batch_id, phase_kind, title, description, starts_at, ends_at, sort_order, is_published
        ) VALUES
        (
            v_batch_id,
            'registration',
            'Periode Pendaftaran & Onboarding Batch 1',
            'Pendaftaran peserta melalui akun Google dan pengisian formulir onboarding beserta harapan rate freelance.',
            '2026-12-26T00:00:00+07:00'::timestamptz,
            '2027-01-30T23:59:59+07:00'::timestamptz,
            1,
            true
        ),
        (
            v_batch_id,
            'task',
            'Seleksi Tugas Mandiri Pra-Bootcamp',
            'Peserta membuat halaman web responsif sederhana dan merekam video penjelasan berdurasi 3 menit.',
            '2027-01-31T00:00:00+07:00'::timestamptz,
            '2027-02-21T23:59:59+07:00'::timestamptz,
            2,
            true
        ),
        (
            v_batch_id,
            'announcement',
            'Pengumuman Peserta Terpilih Batch 1',
            'Pengumuman daftar peserta yang lolos seleksi tugas mandiri untuk masuk ke fase pembelajaran 8 minggu.',
            '2027-02-22T00:00:00+07:00'::timestamptz,
            '2027-02-25T23:59:59+07:00'::timestamptz,
            3,
            true
        ),
        (
            v_batch_id,
            'learning',
            'Bootcamp Pembelajaran: Fondasi Individu (Minggu 1-4)',
            'Pembelajaran modul HTML/CSS, JavaScript, Observability, SQL/ERD, analisis sistem, dan disiplin pengerjaan kode.',
            '2027-03-17T00:00:00+07:00'::timestamptz,
            '2027-04-11T23:59:59+07:00'::timestamptz,
            4,
            true
        ),
        (
            v_batch_id,
            'assessment',
            'Gerbang Evaluasi Minggu 4 (Presentasi Tanpa AI)',
            'Setiap peserta menjelaskan aplikasi CRUD buatannya selama 10 menit tanpa AI untuk menentukan kesiapan masuk proyek tim.',
            '2027-04-10T00:00:00+07:00'::timestamptz,
            '2027-04-12T23:59:59+07:00'::timestamptz,
            5,
            true
        ),
        (
            v_batch_id,
            'learning',
            'Bootcamp Pembelajaran: Proyek Tim ISP (Minggu 5-8)',
            'Kolaborasi tim peran Solution Engineer (SA & Builder) dan QA pada studi kasus sistem tiket gangguan ISP lokal.',
            '2027-04-13T00:00:00+07:00'::timestamptz,
            '2027-05-08T23:59:59+07:00'::timestamptz,
            6,
            true
        ),
        (
            v_batch_id,
            'task',
            'Pengerjaan Tugas Sprint & Uji Silang QA',
            'Pengiriman pull request mingguan, dokumentasi test case QA, laporan bug reproduktif, serta simulasi pemulihan staging.',
            '2027-04-14T00:00:00+07:00'::timestamptz,
            '2027-05-07T23:59:59+07:00'::timestamptz,
            7,
            true
        ),
        (
            v_batch_id,
            'assessment',
            'Asesmen Akhir: Tes Praktik & Wawancara Terstruktur',
            'Tes praktik individu sesuai peran dan wawancara terstruktur 30 menit untuk pemetaan level L1 atau L2.',
            '2027-05-10T00:00:00+07:00'::timestamptz,
            '2027-05-29T23:59:59+07:00'::timestamptz,
            8,
            true
        ),
        (
            v_batch_id,
            'announcement',
            'Pengumuman Kelulusan & Kualifikasi Proyek Internal Pertama',
            'Pengumuman hasil akhir asesmen dan penawaran kesempatan proyek internal pertama bagi peserta yang lulus.',
            '2027-05-30T00:00:00+07:00'::timestamptz,
            '2027-06-02T23:59:59+07:00'::timestamptz,
            9,
            true
        );

        UPDATE talent_batches
        SET registration_opens_at  = COALESCE(registration_opens_at, '2026-12-26T00:00:00+07:00'::timestamptz),
            registration_closes_at = COALESCE(registration_closes_at, '2027-01-30T23:59:59+07:00'::timestamptz),
            starts_at              = COALESCE(starts_at, '2027-03-17T00:00:00+07:00'::timestamptz),
            ends_at                = COALESCE(ends_at, '2027-06-02T23:59:59+07:00'::timestamptz),
            updated_at             = now()
        WHERE id = v_batch_id;
    END IF;
END $$;
