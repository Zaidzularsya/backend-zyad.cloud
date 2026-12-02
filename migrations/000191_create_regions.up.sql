-- Regions: Indonesian administrative reference data (province > regency > district), keyed by the
-- dotted Kemendagri code (32, 32.16, 32.16.04). Used for tenant service areas and user district.
--
-- RLS exception: regions is intentionally a GLOBAL table WITHOUT apply_organization_rls. It is public
-- reference data shared by every tenant and read before any organization context exists
-- (public region search/resolve endpoints), so it has no organization_id column.

CREATE TABLE IF NOT EXISTS regions (
	code varchar(13) PRIMARY KEY,
	parent_code varchar(13) REFERENCES regions(code),
	level varchar(10) NOT NULL,
	regency_kind varchar(10),
	name varchar(150) NOT NULL,
	name_normalized varchar(150) NOT NULL,
	dataset_version varchar(60) NOT NULL,
	active boolean NOT NULL DEFAULT true,
	CONSTRAINT regions_level_check CHECK (level IN ('province', 'regency', 'district')),
	CONSTRAINT regions_regency_kind_check CHECK (regency_kind IS NULL OR regency_kind IN ('kabupaten', 'kota')),
	CONSTRAINT regions_regency_kind_level_check CHECK ((level = 'regency') = (regency_kind IS NOT NULL)),
	CONSTRAINT regions_parent_level_check CHECK ((level = 'province') = (parent_code IS NULL))
);

CREATE INDEX IF NOT EXISTS idx_regions_parent_code ON regions (parent_code);
CREATE INDEX IF NOT EXISTS idx_regions_level_name_normalized ON regions (level, name_normalized);
