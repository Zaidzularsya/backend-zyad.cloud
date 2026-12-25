DELETE FROM domain_tld_configs
WHERE tld IN ('.web.id', '.ai.id', '.xyz', '.best', '.beauty', '.fans', '.jp.net', '.ac.id', '.ponpes.id', '.net.id');

UPDATE domain_tld_configs
SET enabled = true, updated_at = now()
WHERE tld IN ('.cloud', '.online');
