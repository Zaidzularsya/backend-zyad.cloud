-- User district (social stage 2): the kecamatan a user says they live in. Free to change, NULL when
-- unset. Only the code is stored; region_source records how it was chosen (gps = resolved from the
-- device's reverse-geocoded place names, manual = picked by hand). Coordinates are never stored.
-- Only active district-level codes are accepted; that rule is enforced by the region service.
ALTER TABLE user_profiles
	ADD COLUMN IF NOT EXISTS region_code varchar(13) NULL,
	ADD COLUMN IF NOT EXISTS region_source varchar(10) NULL;

ALTER TABLE user_profiles
	ADD CONSTRAINT fk_user_profiles_region_code
		FOREIGN KEY (region_code) REFERENCES regions(code),
	ADD CONSTRAINT user_profiles_region_source_check
		CHECK (region_source IS NULL OR region_source IN ('gps', 'manual')),
	ADD CONSTRAINT user_profiles_region_pair_check
		CHECK ((region_code IS NULL) = (region_source IS NULL));

CREATE INDEX IF NOT EXISTS idx_user_profiles_region_code
	ON user_profiles (region_code) WHERE region_code IS NOT NULL;
