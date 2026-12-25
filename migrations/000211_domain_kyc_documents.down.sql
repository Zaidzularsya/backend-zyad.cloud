UPDATE domain_tld_configs
SET enabled = false, requires_documents = true, updated_at = now()
WHERE tld IN ('.co.id', '.or.id', '.sch.id', '.ac.id', '.net.id');

DROP TABLE IF EXISTS domain_kyc_documents;
