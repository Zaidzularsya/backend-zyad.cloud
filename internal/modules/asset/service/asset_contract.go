package service

import (
	"context"
	"io"
	"time"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/asset/domain"
	organizationmodel "zyad.cloud/internal/modules/organization/model"
)

type UploadObjectParams struct {
	Filename  string
	MimeType  string
	SizeBytes int64
	Class     domain.ObjectClass
	Label     string
	CreatedBy string
	// AllowedMimeTypes menggantikan daftar default (berbasis ekstensi, lihat
	// domain.MimeForFilename) untuk pemanggil yang butuh tipe lain, mis.
	// lampiran email. Key lowercase; nil = daftar default.
	AllowedMimeTypes map[string]bool
	// ExpandedTypes (opt-in) memakai daftar tipe luas berbasis ekstensi
	// (domain.MimeForFilename) alih-alih daftar lama JPG/PNG/WEBP/PDF berbasis
	// header. Hanya endpoint unggah Storage > Files yang menyalakannya; lampiran
	// CRM, email, quotation, dan invoice tetap memakai daftar lama. Diabaikan
	// bila AllowedMimeTypes terisi.
	ExpandedTypes bool
}

type DownloadResult struct {
	ObjectKey   string    `json:"object_key"`
	DownloadURL string    `json:"download_url"`
	Method      string    `json:"method"`
	ExpiresAt   time.Time `json:"expires_at"`
}

type StorageUsage struct {
	UsedBytes  int64  `json:"used_bytes"`
	LimitBytes *int64 `json:"limit_bytes,omitempty"`
}

type CategorySummary struct {
	Key       domain.Category `json:"key"`
	Count     int64           `json:"count"`
	SizeBytes int64           `json:"size_bytes"`
}

type LandingMediaSummary struct {
	Count     int64 `json:"count"`
	SizeBytes int64 `json:"size_bytes"`
}

// Summary: UsedBytes gabungan (sama dengan GetUsage); Categories hanya
// menghitung asset_objects, media landing dilaporkan terpisah.
type Summary struct {
	UsedBytes    int64               `json:"used_bytes"`
	LimitBytes   *int64              `json:"limit_bytes,omitempty"`
	Categories   []CategorySummary   `json:"categories"`
	LandingMedia LandingMediaSummary `json:"landing_media"`
}

type ListObjectsParams struct {
	Search   string
	Category domain.Category
	Sort     string
	Order    string
	Page     int
	PerPage  int
}

type ListPageResult struct {
	Items []domain.AssetObject
	Total int64
	// Page/PerPage adalah nilai yang benar-benar dipakai setelah normalisasi.
	Page    int
	PerPage int
}

// Disposition menentukan apakah unduhan disimpan (attachment) atau ditampilkan
// di browser (inline, mis. pratinjau).
type Disposition string

const (
	DispositionAttachment Disposition = "attachment"
	DispositionInline     Disposition = "inline"
)

type AssetService interface {
	UploadObject(ctx context.Context, scope coretenant.Scope, params UploadObjectParams, content io.Reader) (domain.AssetObject, error)
	ListObjects(ctx context.Context, scope coretenant.Scope) ([]domain.AssetObject, error)
	// ListObjectsPage: Page/PerPage dinormalisasi (default 30, maks 100).
	ListObjectsPage(ctx context.Context, scope coretenant.Scope, params ListObjectsParams) (ListPageResult, error)
	DeleteObject(ctx context.Context, scope coretenant.Scope, id string) error
	DownloadURL(ctx context.Context, scope coretenant.Scope, id string) (DownloadResult, error)
	DownloadURLAs(ctx context.Context, scope coretenant.Scope, id string, d Disposition) (DownloadResult, error)
	// GetUsage menjumlahkan pemakaian storage tenant gabungan (asset_objects +
	// landing_media_assets) dan, kalau tersedia, limit kuotanya.
	GetUsage(ctx context.Context, scope coretenant.Scope) (StorageUsage, error)
	// GetSummary merekap pemakaian per kategori file plus media landing.
	GetSummary(ctx context.Context, scope coretenant.Scope) (Summary, error)
	// OpenObject membaca isi object privat setelah kepemilikan tenant divalidasi.
	OpenObject(ctx context.Context, scope coretenant.Scope, id string) (io.ReadCloser, domain.AssetObject, error)
	// ChangeAccess memindahkan object manual antara class public dan private.
	// Idempoten bila class sudah sama.
	ChangeAccess(ctx context.Context, scope coretenant.Scope, id string, class domain.ObjectClass) (domain.AssetObject, error)
}

// LandingMediaSumRepository adalah subset kecil dari
// landing/repository.MediaRepository — dipakai supaya modul asset tidak perlu
// import seluruh repository landing, cukup kemampuan hitung total ukurannya.
type LandingMediaSumRepository interface {
	SumSizeBytes(context.Context, coretenant.Scope) (int64, error)
	CountAndSumSizeBytes(context.Context, coretenant.Scope) (count, sizeBytes int64, err error)
}

// EntitlementFinder adalah subset kecil dari
// organizationrepo.EntitlementRepository — dipakai baik untuk cek kuota
// sebelum upload maupun untuk endpoint platform yang menampilkan limit ke
// super admin.
//
// Storage TIDAK memakai pola AssetQuotaGuard/EntitlementGuard penuh
// seperti landing.max_pages (yang mewajibkan subscription aktif + entitlement
// row, gagal keras kalau tidak ada) — feature key storage.max_bytes ini baru,
// belum ada di plan manapun, jadi kalau dipaksa lewat RequireQuotaValue,
// SEMUA tenant langsung tidak bisa upload sama sekali sejak hari pertama
// deploy. Sebagai gantinya: tidak ada entitlement row = dianggap unlimited
// (sama seperti perilaku hari ini, yang memang tidak ada kuota storage sama
// sekali). Super admin baru membatasi kalau memang men-set limit lewat
// PATCH /platform/organizations/:id/entitlements.
type EntitlementFinder interface {
	FindEffective(ctx context.Context, organizationID string, featureKey string, at time.Time) (organizationmodel.Entitlement, error)
}
