DROP INDEX IF EXISTS idx_user_profiles_region_code;

ALTER TABLE user_profiles
	DROP CONSTRAINT IF EXISTS user_profiles_region_pair_check,
	DROP CONSTRAINT IF EXISTS user_profiles_region_source_check,
	DROP CONSTRAINT IF EXISTS fk_user_profiles_region_code;

ALTER TABLE user_profiles
	DROP COLUMN IF EXISTS region_source,
	DROP COLUMN IF EXISTS region_code;
