-- Selaraskan katalog TLD default dengan daftar TLD aktual IDCloudHost SRS (/v1/public/tlds):
-- nonaktifkan TLD yang belum didukung (.cloud, .online) dan tambahkan TLD instan & KYC yang didukung.

UPDATE domain_tld_configs
SET enabled = false, updated_at = now()
WHERE tld IN ('.cloud', '.online');

INSERT INTO domain_tld_configs (
	tld, enabled, requires_documents, min_sld_length, min_years, max_years,
	markup_type, markup_value, rounding_unit, display_order
)
VALUES
	('.web.id',    true,  false, 3, 1, 5, 'flat', 15000, 1000, 45),
	('.ai.id',     true,  false, 3, 1, 5, 'flat', 25000, 1000, 48),
	('.xyz',       true,  false, 3, 1, 5, 'flat', 25000, 1000, 55),
	('.best',      true,  false, 3, 1, 5, 'flat', 25000, 1000, 62),
	('.beauty',    true,  false, 3, 1, 5, 'flat', 25000, 1000, 64),
	('.fans',      true,  false, 3, 1, 5, 'flat', 25000, 1000, 66),
	('.jp.net',    true,  false, 3, 1, 5, 'flat', 25000, 1000, 68),
	('.ac.id',     false, true,  3, 1, 5, 'flat', 20000, 1000, 110),
	('.ponpes.id', false, true,  3, 1, 5, 'flat', 20000, 1000, 120),
	('.net.id',    false, true,  3, 1, 5, 'flat', 25000, 1000, 130)
ON CONFLICT (tld) DO NOTHING;
