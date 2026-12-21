-- Akses dasar workspace. Source 'base' = prioritas terendah dan tidak dicabut oleh contract;
-- 'tenant_contract' = fitur dari contract milik tenant (bukan platform), selalu kalah dari 'contract'.
ALTER TABLE organization_entitlements
	DROP CONSTRAINT IF EXISTS organization_entitlements_source_check;
ALTER TABLE organization_entitlements
	ADD CONSTRAINT organization_entitlements_source_check CHECK (
		source IN ('plan', 'addon', 'trial', 'platform_override', 'contract', 'default', 'base', 'tenant_contract')
	);

-- Teks kartu harga yang diubah admin: {"<feature_key>": "<teks>"}. Terpisah dari display_label karena
-- batas yang dikosongkan (angka dasar / tanpa batas) tidak punya baris fitur.
ALTER TABLE catalog_products
	ADD COLUMN IF NOT EXISTS card_texts jsonb NOT NULL DEFAULT '{}'::jsonb;
