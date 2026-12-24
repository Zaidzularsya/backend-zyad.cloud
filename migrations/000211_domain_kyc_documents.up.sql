-- Fase 2 KYC PANDI: tabel dokumen verifikasi per registrasi domain
-- serta aktivasi TLD berdokumen (.co.id, .or.id, .sch.id, .ac.id) dan .net.id (light tier).
-- Tanpa RLS (konsisten dengan domain_registrations & domain_orders): webhook IDCloudHost
-- memperbarui status dokumen berdasarkan provider_document_id / domain_name lintas tenant,
-- sedangkan setiap query tenant wajib memfilter organization_id secara eksplisit.

CREATE TABLE domain_kyc_documents (
	id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
	registration_id uuid NOT NULL REFERENCES domain_registrations(id) ON DELETE CASCADE,
	order_id uuid REFERENCES domain_orders(id) ON DELETE SET NULL,
	domain_name text NOT NULL,
	doc_type text NOT NULL,
	doc_label text NOT NULL DEFAULT '',
	filename text NOT NULL,
	content_type text NOT NULL,
	size_bytes bigint NOT NULL CHECK (size_bytes > 0),
	provider_document_id text NOT NULL DEFAULT '',
	provider_object_key text NOT NULL DEFAULT '',
	status text NOT NULL DEFAULT 'pending_verification' CHECK (
		status IN (
			'pending_verification',
			'request_info',
			'approved',
			'rejected',
			'superseded'
		)
	),
	reject_reason text NOT NULL DEFAULT '',
	uploaded_by uuid REFERENCES users(id) ON DELETE SET NULL,
	reviewed_at timestamptz,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_domain_kyc_documents_reg
	ON domain_kyc_documents (registration_id, created_at DESC);

CREATE INDEX idx_domain_kyc_documents_org_domain
	ON domain_kyc_documents (organization_id, lower(domain_name));

CREATE INDEX idx_domain_kyc_documents_provider_id
	ON domain_kyc_documents (provider_document_id)
	WHERE provider_document_id <> '';

-- Aktifkan TLD KYC PANDI yang sudah memiliki daftar doc_type resmi di IDCloudHost.
UPDATE domain_tld_configs
SET enabled = true, requires_documents = true, updated_at = now()
WHERE tld IN ('.co.id', '.or.id', '.sch.id', '.ac.id');

-- Sesuai dokumentasi IDCloudHost SRS, .net.id termasuk PANDI light tier (tanpa dokumen KYC).
UPDATE domain_tld_configs
SET enabled = true, requires_documents = false, updated_at = now()
WHERE tld = '.net.id';
