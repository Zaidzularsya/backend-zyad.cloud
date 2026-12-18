-- Welcome email dikirim sekali per pengguna setelah akun aktif (verifikasi email / daftar Google).
ALTER TABLE users ADD COLUMN IF NOT EXISTS welcome_email_queued_at timestamp NULL;

-- Pengguna yang sudah ada dianggap sudah "disambut" supaya tidak menerima welcome retroaktif.
UPDATE users
SET welcome_email_queued_at = COALESCE(email_verified_at, created_at)
WHERE welcome_email_queued_at IS NULL;

INSERT INTO notification_templates (
	code, name, description, channel, locale, category, subject_template, body_template,
	available_variables, sample_payload, status, is_system, is_active, version, created_at, updated_at
)
VALUES (
	'auth.welcome',
	'Welcome Email',
	'Sent once to a user after the account becomes active (email verified or new Google sign-up)',
	'email',
	'id-ID',
	'account',
	'Selamat datang di {{app_name}}',
	E'Hi {{user_name}}, akun {{app_name}} Anda sudah aktif.\n\nLangkah berikutnya: buat workspace untuk bisnis Anda, lalu tambahkan kontak pertama atau terbitkan halaman landing. Mulai dari dasbor: {{dashboard_url}}\n\nButuh bantuan? Balas email ini, tim kami akan menjawab.',
	'[
		{"key":"app_name","description":"Application name","required":true,"example":"Zyad Cloud"},
		{"key":"user_name","description":"Recipient user name","required":true,"example":"Sari"},
		{"key":"dashboard_url","description":"Dashboard URL","required":true,"example":"https://app.example.test/app"}
	]'::jsonb,
	'{
		"app_name":"Zyad Cloud",
		"user_name":"Sari",
		"dashboard_url":"https://app.example.test/app"
	}'::jsonb,
	'active',
	true,
	true,
	1,
	now(),
	now()
)
ON CONFLICT (code, channel, locale, version)
DO UPDATE SET
	name = EXCLUDED.name,
	description = EXCLUDED.description,
	category = EXCLUDED.category,
	subject_template = EXCLUDED.subject_template,
	body_template = EXCLUDED.body_template,
	available_variables = EXCLUDED.available_variables,
	sample_payload = EXCLUDED.sample_payload,
	status = 'active',
	is_system = true,
	is_active = true,
	updated_at = now()
WHERE notification_templates.is_system = true;
