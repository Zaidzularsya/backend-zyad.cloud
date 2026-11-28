package region

// Sentinel errors of the region module live in region/domain (ErrRegionNotDistrict,
// mapped by consumers to 422 REGION_INVALID) so service and repository can share them
// without importing this root package.
