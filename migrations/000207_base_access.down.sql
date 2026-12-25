-- WAJIB dijalankan sebelum rilis lama dihidupkan lagi: kode lama tidak mengenal kedua source ini dan
-- urutan prioritasnya akan menaruh baris itu di atas contract.
DELETE FROM organization_entitlements WHERE source = 'base';
-- Baris 'contract' lama yang sudah dicabut saat dipindah ke 'tenant_contract': buang kembarannya dulu.
DELETE FROM organization_entitlements c
USING organization_entitlements t
WHERE c.source = 'contract' AND c.status <> 'active'
	AND t.source = 'tenant_contract'
	AND t.organization_id = c.organization_id
	AND t.feature_key = c.feature_key
	AND t.source_reference = c.source_reference;
UPDATE organization_entitlements
SET source = 'contract', updated_at = now()
WHERE source = 'tenant_contract';

ALTER TABLE organization_entitlements
	DROP CONSTRAINT IF EXISTS organization_entitlements_source_check;
ALTER TABLE organization_entitlements
	ADD CONSTRAINT organization_entitlements_source_check CHECK (
		source IN ('plan', 'addon', 'trial', 'platform_override', 'contract', 'default')
	);

ALTER TABLE catalog_products DROP COLUMN IF EXISTS card_texts;
