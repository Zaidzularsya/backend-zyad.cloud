package domain

import "errors"

// ErrRegionNotDistrict: kode tidak ada, bukan level district, atau tidak aktif.
// Handler konsumen memetakannya ke 422 REGION_INVALID.
var ErrRegionNotDistrict = errors.New("region is not an active district")
