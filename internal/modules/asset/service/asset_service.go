package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/asset/domain"
	"zyad.cloud/internal/modules/asset/repository"
	"zyad.cloud/internal/platform/storage"
)

var (
	ErrInvalidMimeType = errors.New("invalid mime type")
	ErrFileTooLarge    = errors.New("file too large")
	ErrEmptyFile       = errors.New("file is empty")
	ErrStorageRequired = errors.New("asset storage is not configured")
	ErrQuotaExceeded   = errors.New("tenant storage quota exceeded")
	// ErrStorageReadUnsupported: provider storage tidak bisa membaca object privat.
	ErrStorageReadUnsupported = errors.New("storage provider cannot read objects")
	// ErrInvalidObjectClass: class tujuan ubah akses bukan public/private.
	ErrInvalidObjectClass = errors.New("invalid object class")
	// ErrStorageDeleteFailed: object public lama gagal dihapus sehingga
	// pemindahan ke private dibatalkan (file tidak boleh tetap terbuka).
	ErrStorageDeleteFailed = errors.New("storage object delete failed")
	// ErrAccessChangeNotAllowed: hanya file unggahan manual yang boleh dibuat
	// publik; file otomatis (quotation, invoice, email, CRM) tetap privat.
	ErrAccessChangeNotAllowed = errors.New("access change not allowed for this file")
	// ErrAccessChangeConflict: compare-and-swap UpdateLocation meleset karena
	// request lain sudah memindahkan/menghapus object yang sama.
	ErrAccessChangeConflict = errors.New("access change conflicts with a concurrent change")
	// ErrAccessStateUncertain: object public lama gagal dihapus DAN row gagal
	// dikembalikan, jadi status akses file tidak pasti (butuh pembersihan manual).
	ErrAccessStateUncertain = errors.New("access state uncertain after failed revert")
)

// MaxObjectSizeBytes: batas per-file. Sama seperti landing media untuk saat
// ini (10MB) — dokumen KTP/legal pada umumnya jauh di bawah ini.
const MaxObjectSizeBytes = 10 * 1024 * 1024

const assetStorageNamespace = "tenant-storage"

// featureStorageMaxBytes adalah feature key entitlement untuk kuota storage
// tenant — konvensi sama seperti feature key lain di codebase ini (string
// lokal, bukan enum terpusat; lihat "users.invite_user" di membership_service.go).
const featureStorageMaxBytes = "storage.max_bytes"
const storageLimitKeyBytes = "limit"

// legacyObjectMimeTypes: daftar default untuk pemanggil yang tidak opt-in ke
// ExpandedTypes (mis. lampiran CRM), dicocokkan ke MIME dari header.
var legacyObjectMimeTypes = map[string]bool{
	"image/jpeg":      true,
	"image/png":       true,
	"image/webp":      true,
	"application/pdf": true,
}

type assetService struct {
	assetRepo         repository.AssetRepository
	landingMediaRepo  LandingMediaSumRepository
	objectStorage     storage.ObjectStorage
	entitlementFinder EntitlementFinder
	logger            *slog.Logger
	publicBaseURL     string
}

type AssetServiceOption func(*assetService)

func WithAssetObjectStorage(objectStorage storage.ObjectStorage) AssetServiceOption {
	return func(s *assetService) {
		s.objectStorage = objectStorage
	}
}

func WithAssetEntitlementFinder(finder EntitlementFinder) AssetServiceOption {
	return func(s *assetService) {
		s.entitlementFinder = finder
	}
}

func WithAssetLogger(logger *slog.Logger) AssetServiceOption {
	return func(s *assetService) {
		s.logger = logger
	}
}

// WithAssetPublicBaseURL mengisi basis URL untuk PublicURL item berkelas public.
func WithAssetPublicBaseURL(baseURL string) AssetServiceOption {
	return func(s *assetService) {
		s.publicBaseURL = strings.TrimSuffix(strings.TrimSpace(baseURL), "/")
	}
}

func NewAssetService(
	assetRepo repository.AssetRepository,
	landingMediaRepo LandingMediaSumRepository,
	options ...AssetServiceOption,
) AssetService {
	service := &assetService{
		assetRepo:        assetRepo,
		landingMediaRepo: landingMediaRepo,
		logger:           slog.Default(),
	}
	for _, option := range options {
		option(service)
	}
	return service
}

func (s *assetService) UploadObject(
	ctx context.Context,
	scope coretenant.Scope,
	params UploadObjectParams,
	content io.Reader,
) (domain.AssetObject, error) {
	if params.SizeBytes > MaxObjectSizeBytes {
		return domain.AssetObject{}, ErrFileTooLarge
	}
	var mimeLower string
	if params.AllowedMimeTypes != nil {
		// Pemanggil modul lain (mis. mailbox) membawa allow-list sendiri.
		mimeLower = strings.ToLower(params.MimeType)
		if !params.AllowedMimeTypes[mimeLower] {
			return domain.AssetObject{}, ErrInvalidMimeType
		}
	} else {
		if params.SizeBytes <= 0 {
			return domain.AssetObject{}, ErrEmptyFile
		}
		if params.ExpandedTypes {
			// Header MIME dari browser tidak dipercaya; tipe ditentukan ekstensi.
			derived, ok := domain.MimeForFilename(params.Filename)
			if !ok {
				return domain.AssetObject{}, ErrInvalidMimeType
			}
			mimeLower = derived
		} else {
			mimeLower = strings.ToLower(params.MimeType)
			if !legacyObjectMimeTypes[mimeLower] {
				return domain.AssetObject{}, ErrInvalidMimeType
			}
		}
	}
	if s.objectStorage == nil {
		return domain.AssetObject{}, ErrStorageRequired
	}
	if content == nil {
		return domain.AssetObject{}, errors.New("object content is required")
	}

	if err := s.checkQuota(ctx, scope, params.SizeBytes); err != nil {
		return domain.AssetObject{}, err
	}

	class := params.Class
	if !class.IsValid() {
		class = domain.ObjectClassPrivate
	}

	key, err := storage.NewRandomObjectKey(storage.ObjectKeyInput{
		Scope:     scope,
		Class:     storage.ObjectClass(class),
		Namespace: assetStorageNamespace,
		Filename:  params.Filename,
		Extension: path.Ext(params.Filename),
	})
	if err != nil {
		return domain.AssetObject{}, err
	}

	limited := io.LimitReader(content, MaxObjectSizeBytes+1)
	if err := s.objectStorage.Put(ctx, key, limited, mimeLower, params.SizeBytes); err != nil {
		return domain.AssetObject{}, err
	}

	object, err := s.assetRepo.Create(ctx, scope, repository.CreateAssetObjectParams{
		StorageKey: key,
		Filename:   params.Filename,
		MimeType:   mimeLower,
		SizeBytes:  params.SizeBytes,
		Class:      class,
		Label:      params.Label,
		CreatedBy:  params.CreatedBy,
	})
	if err != nil {
		// Row gagal dibuat — bersihkan file agar tidak yatim.
		_ = s.objectStorage.Delete(ctx, key)
		return domain.AssetObject{}, err
	}
	return s.decorate(object), nil
}

func (s *assetService) ListObjects(ctx context.Context, scope coretenant.Scope) ([]domain.AssetObject, error) {
	objects, err := s.assetRepo.List(ctx, scope)
	if err != nil {
		return nil, err
	}
	for i := range objects {
		objects[i] = s.decorate(objects[i])
	}
	return objects, nil
}

const (
	defaultListPerPage = 30
	maxListPerPage     = 100
)

func (s *assetService) ListObjectsPage(ctx context.Context, scope coretenant.Scope, params ListObjectsParams) (ListPageResult, error) {
	page := params.Page
	if page < 1 {
		page = 1
	}
	perPage := params.PerPage
	if perPage <= 0 {
		perPage = defaultListPerPage
	}
	if perPage > maxListPerPage {
		perPage = maxListPerPage
	}
	category := params.Category
	// Kategori tak dikenal diabaikan, bukan error, supaya query string lama/typo tetap menampilkan daftar.
	if !category.IsValid() {
		category = ""
	}
	objects, total, err := s.assetRepo.ListPage(ctx, scope, repository.ListFilter{
		Search:   params.Search,
		Category: category,
		Sort:     params.Sort,
		Order:    params.Order,
		Limit:    perPage,
		Offset:   (page - 1) * perPage,
	})
	if err != nil {
		return ListPageResult{}, err
	}
	for i := range objects {
		objects[i] = s.decorate(objects[i])
	}
	return ListPageResult{Items: objects, Total: total, Page: page, PerPage: perPage}, nil
}

// decorate mengisi field turunan (bukan kolom DB). PublicURL hanya untuk class
// public: route /public/media menolak key non-public, jadi URL private percuma.
func (s *assetService) decorate(o domain.AssetObject) domain.AssetObject {
	o.Category = domain.CategoryForMime(o.MimeType)
	o.Origin = domain.OriginFromLabel(o.Label)
	if o.Class == domain.ObjectClassPublic && s.publicBaseURL != "" {
		o.PublicURL = s.publicBaseURL + "/public/media/" + o.StorageKey
	}
	return o
}

func (s *assetService) DeleteObject(ctx context.Context, scope coretenant.Scope, id string) error {
	// Get memastikan object ada & milik tenant sebelum soft-delete.
	if _, err := s.assetRepo.Get(ctx, scope, id); err != nil {
		return err
	}
	// Key yang dihapus dari storage adalah key milik row saat soft-delete,
	// bukan hasil Get: ChangeAccess bersamaan bisa memindahkan key di antaranya.
	deletedKey, err := s.assetRepo.Delete(ctx, scope, id)
	if err != nil {
		return err
	}
	if s.objectStorage != nil && deletedKey != "" {
		// Best-effort: row sudah terhapus, file yatim tidak fatal.
		_ = s.objectStorage.Delete(ctx, deletedKey)
	}
	return nil
}

// DownloadURL: presign polos tanpa memaksa Content-Disposition. Dipakai modul
// lain (CRM, email) yang perilakunya tidak boleh berubah; hanya handler
// Storage > Files yang memakai DownloadURLAs.
func (s *assetService) DownloadURL(ctx context.Context, scope coretenant.Scope, id string) (DownloadResult, error) {
	object, err := s.assetRepo.Get(ctx, scope, id)
	if err != nil {
		return DownloadResult{}, err
	}
	if s.objectStorage == nil {
		return DownloadResult{}, ErrStorageRequired
	}
	presigner, ok := s.objectStorage.(storage.PresignedStorage)
	if !ok {
		return DownloadResult{}, storage.ErrPresignUnsupported
	}
	presigned, err := presigner.PresignGet(ctx, object.StorageKey)
	if err != nil {
		return DownloadResult{}, err
	}
	return downloadResult(object.StorageKey, presigned), nil
}

func (s *assetService) DownloadURLAs(ctx context.Context, scope coretenant.Scope, id string, d Disposition) (DownloadResult, error) {
	object, err := s.assetRepo.Get(ctx, scope, id)
	if err != nil {
		return DownloadResult{}, err
	}
	if s.objectStorage == nil {
		return DownloadResult{}, ErrStorageRequired
	}
	var presigned storage.PresignedResult
	if named, ok := s.objectStorage.(storage.NamedPresigner); ok {
		presigned, err = named.PresignGetAs(ctx, object.StorageKey, object.Filename, d == DispositionInline)
	} else if presigner, ok := s.objectStorage.(storage.PresignedStorage); ok {
		presigned, err = presigner.PresignGet(ctx, object.StorageKey)
	} else {
		return DownloadResult{}, storage.ErrPresignUnsupported
	}
	if err != nil {
		return DownloadResult{}, err
	}
	return downloadResult(object.StorageKey, presigned), nil
}

func downloadResult(key string, presigned storage.PresignedResult) DownloadResult {
	return DownloadResult{
		ObjectKey:   key,
		DownloadURL: presigned.URL,
		Method:      presigned.Method,
		ExpiresAt:   presigned.ExpiresAt,
	}
}

func (s *assetService) GetUsage(ctx context.Context, scope coretenant.Scope) (StorageUsage, error) {
	used, err := s.usedBytes(ctx, scope)
	if err != nil {
		return StorageUsage{}, err
	}
	limit := s.effectiveLimitBytes(ctx, scope.OrganizationID())
	return StorageUsage{UsedBytes: used, LimitBytes: limit}, nil
}

func (s *assetService) GetSummary(ctx context.Context, scope coretenant.Scope) (Summary, error) {
	used, err := s.usedBytes(ctx, scope)
	if err != nil {
		return Summary{}, err
	}
	totals, err := s.assetRepo.MimeTotals(ctx, scope)
	if err != nil {
		return Summary{}, err
	}

	// Urutan tetap dan kelima kategori selalu ada agar UI tidak perlu
	// menambal kategori kosong.
	categories := []CategorySummary{
		{Key: domain.CategoryDocument},
		{Key: domain.CategoryImage},
		{Key: domain.CategoryVideo},
		{Key: domain.CategoryAudio},
		{Key: domain.CategoryArchive},
	}
	for _, total := range totals {
		key := domain.CategoryForMime(total.MimeType)
		for i := range categories {
			if categories[i].Key == key {
				categories[i].Count += total.Count
				categories[i].SizeBytes += total.SizeBytes
				break
			}
		}
	}

	summary := Summary{
		UsedBytes:  used,
		LimitBytes: s.effectiveLimitBytes(ctx, scope.OrganizationID()),
		Categories: categories,
	}
	if s.landingMediaRepo != nil {
		count, size, err := s.landingMediaRepo.CountAndSumSizeBytes(ctx, scope)
		if err != nil {
			return Summary{}, err
		}
		summary.LandingMedia = LandingMediaSummary{Count: count, SizeBytes: size}
	}
	return summary, nil
}

// usedBytes menjumlahkan pemakaian lintas 2 tabel: asset_objects (modul ini)
// dan landing_media_assets (modul landing) — disengaja, storage tenant
// dihitung gabungan terlepas dari lewat modul mana file itu diunggah.
func (s *assetService) usedBytes(ctx context.Context, scope coretenant.Scope) (int64, error) {
	assetTotal, err := s.assetRepo.SumSizeBytes(ctx, scope)
	if err != nil {
		return 0, err
	}
	if s.landingMediaRepo == nil {
		return assetTotal, nil
	}
	landingTotal, err := s.landingMediaRepo.SumSizeBytes(ctx, scope)
	if err != nil {
		return 0, err
	}
	return assetTotal + landingTotal, nil
}

func (s *assetService) checkQuota(ctx context.Context, scope coretenant.Scope, additionalBytes int64) error {
	limit := s.effectiveLimitBytes(ctx, scope.OrganizationID())
	if limit == nil {
		return nil
	}
	used, err := s.usedBytes(ctx, scope)
	if err != nil {
		return err
	}
	if used+additionalBytes > *limit {
		return ErrQuotaExceeded
	}
	return nil
}

// effectiveLimitBytes membaca limit storage.max_bytes yang berlaku. Tidak
// ada entitlement row / error pencarian dianggap "belum diset" (unlimited),
// bukan ditolak keras — lihat komentar EntitlementFinder di asset_contract.go.
func (s *assetService) effectiveLimitBytes(ctx context.Context, organizationID string) *int64 {
	if s.entitlementFinder == nil {
		return nil
	}
	entitlement, err := s.entitlementFinder.FindEffective(ctx, organizationID, featureStorageMaxBytes, time.Now())
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			s.logger.Warn("asset: gagal baca entitlement storage.max_bytes, dianggap unlimited",
				"organization_id", organizationID, "error", err)
		}
		return nil
	}
	limit, err := extractLimit(entitlement.Limits, storageLimitKeyBytes)
	if err != nil {
		s.logger.Warn("asset: limit storage.max_bytes tidak valid, dianggap unlimited",
			"organization_id", organizationID, "error", err)
		return nil
	}
	return limit
}

// ScopeForOrganization membangun coretenant.Scope langsung dari organization
// ID mentah — dipakai endpoint platform (super admin) yang perlu baca usage
// storage tenant LAIN, bukan tenant milik pemanggil sendiri. Field
// slug/type/status di bawah cuma placeholder (pola sama seperti
// delivery_service.go's processDelivery) — coretenant.Scope yang jadi
// keluarannya cuma pernah menyimpan organizationID + dataPlacement, jadi
// nilai placeholder ini tidak pernah dipakai lagi setelahnya.
func ScopeForOrganization(organizationID string) (coretenant.Scope, error) {
	tc, err := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
		OrganizationID:     organizationID,
		OrganizationSlug:   "platform-lookup",
		OrganizationType:   coretenant.OrganizationTypeCustomer,
		OrganizationStatus: coretenant.OrganizationStatusActive,
		ResolutionSource:   coretenant.ResolutionSourceInternal,
		DataPlacement:      coretenant.DataPlacementShared,
		IsPlatformOperator: true,
	})
	if err != nil {
		return coretenant.Scope{}, err
	}
	return coretenant.NewScope(tc)
}

// extractLimit meniru guardLimit di subscription_guard_service.go (unexported
// di sana, jadi disalin di sini) — mengambil nilai numerik dari limits map.
func extractLimit(limits map[string]any, key string) (*int64, error) {
	if limits == nil {
		return nil, nil
	}
	value, exists := limits[key]
	if !exists || value == nil {
		return nil, nil
	}
	var limit int64
	switch typed := value.(type) {
	case int:
		limit = int64(typed)
	case int32:
		limit = int64(typed)
	case int64:
		limit = typed
	case float64:
		if math.Trunc(typed) != typed || typed > math.MaxInt64 {
			return nil, errors.New("entitlement limit is invalid")
		}
		limit = int64(typed)
	default:
		return nil, errors.New("entitlement limit has unexpected type")
	}
	return &limit, nil
}

// OpenObject membaca isi object privat milik tenant lewat backend (tanpa URL
// publik/presigned). Pemanggil wajib menutup reader.
func (s *assetService) OpenObject(ctx context.Context, scope coretenant.Scope, id string) (io.ReadCloser, domain.AssetObject, error) {
	object, err := s.assetRepo.Get(ctx, scope, id)
	if err != nil {
		return nil, domain.AssetObject{}, err
	}
	if err := storage.ValidateObjectOwnership(scope, object.StorageKey); err != nil {
		return nil, domain.AssetObject{}, err
	}
	reader, ok := s.objectStorage.(storage.PrivateObjectReader)
	if !ok {
		return nil, domain.AssetObject{}, ErrStorageReadUnsupported
	}
	rc, _, err := reader.Open(ctx, object.StorageKey)
	if err != nil {
		return nil, domain.AssetObject{}, err
	}
	return rc, object, nil
}

// ChangeAccess memindahkan object ke key space class baru (segmen class ada di
// key, jadi ubah akses = salin ke key baru). Urutan dijaga supaya kegagalan di
// tengah tidak pernah membuat row menunjuk ke object yang tidak ada.
func (s *assetService) ChangeAccess(ctx context.Context, scope coretenant.Scope, id string, class domain.ObjectClass) (domain.AssetObject, error) {
	if !class.IsValid() {
		return domain.AssetObject{}, ErrInvalidObjectClass
	}
	object, err := s.assetRepo.Get(ctx, scope, id)
	if err != nil {
		return domain.AssetObject{}, err
	}
	if object.Class == class {
		return s.decorate(object), nil
	}
	if domain.OriginFromLabel(object.Label) != domain.OriginManual {
		return domain.AssetObject{}, ErrAccessChangeNotAllowed
	}
	// Row yang dimanipulasi tidak boleh membuat object tenant lain ikut tersalin ke public.
	if err := storage.ValidateObjectOwnership(scope, object.StorageKey); err != nil {
		return domain.AssetObject{}, err
	}
	reader, ok := s.objectStorage.(storage.PrivateObjectReader)
	if !ok {
		return domain.AssetObject{}, ErrStorageReadUnsupported
	}

	newKey, err := storage.NewRandomObjectKey(storage.ObjectKeyInput{
		Scope:     scope,
		Class:     storage.ObjectClass(class),
		Namespace: assetStorageNamespace,
		Filename:  object.Filename,
		Extension: path.Ext(object.Filename),
	})
	if err != nil {
		return domain.AssetObject{}, err
	}

	rc, _, err := reader.Open(ctx, object.StorageKey)
	if err != nil {
		return domain.AssetObject{}, err
	}
	putErr := s.objectStorage.Put(ctx, newKey, rc, object.MimeType, object.SizeBytes)
	_ = rc.Close()
	if putErr != nil {
		// Put bisa gagal setelah sebagian tertulis; buang salinan baru.
		s.cleanupDelete(ctx, id, newKey)
		return domain.AssetObject{}, putErr
	}

	oldKey, oldClass := object.StorageKey, object.Class
	if err := s.assetRepo.UpdateLocation(ctx, scope, id, class, newKey, oldKey); err != nil {
		// Row masih menunjuk key lama (atau sudah dipindah request lain: CAS
		// miss); salinan baru dibuang agar tidak yatim.
		s.cleanupDelete(ctx, id, newKey)
		if errors.Is(err, pgx.ErrNoRows) {
			// Object sudah dipastikan ada lewat Get di atas, jadi miss = perubahan bersamaan.
			return domain.AssetObject{}, errors.Join(ErrAccessChangeConflict, err)
		}
		return domain.AssetObject{}, err
	}

	if delErr := s.deleteDetached(ctx, oldKey); delErr != nil {
		if oldClass != domain.ObjectClassPublic {
			// Object private lama yang yatim tidak terekspos; cukup dicatat.
			s.logger.Warn("asset: gagal hapus object lama setelah ubah akses",
				"object_id", id, "storage_key", oldKey, "error", delErr)
		} else {
			// Object public lama masih bisa diakses lewat URL publik: jangan
			// laporkan private. Kembalikan row ke key lama (object-nya masih ada).
			return domain.AssetObject{}, s.revertLocation(ctx, scope, id, oldClass, oldKey, newKey, delErr)
		}
	}
	object.Class = class
	object.StorageKey = newKey
	object.PublicURL = ""
	object.UpdatedAt = time.Now().UTC()
	return s.decorate(object), nil
}

// changeAccessCleanupTimeout membatasi pembersihan storage yang dijalankan
// lepas dari request (klien putus tidak boleh membatalkan pembersihan).
const changeAccessCleanupTimeout = 10 * time.Second

func (s *assetService) deleteDetached(ctx context.Context, key string) error {
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), changeAccessCleanupTimeout)
	defer cancel()
	return s.objectStorage.Delete(dctx, key)
}

// cleanupDelete menghapus salinan baru secara best effort.
func (s *assetService) cleanupDelete(ctx context.Context, id, key string) {
	if err := s.deleteDetached(ctx, key); err != nil {
		s.logger.Warn("asset: gagal hapus salinan object saat membatalkan ubah akses",
			"object_id", id, "storage_key", key, "error", err)
	}
}

// revertLocation mengembalikan row ke key/class lama setelah object public lama
// gagal dihapus, lalu membuang salinan baru. Selalu mengembalikan error.
func (s *assetService) revertLocation(ctx context.Context, scope coretenant.Scope, id string, oldClass domain.ObjectClass, oldKey, newKey string, delErr error) error {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), changeAccessCleanupTimeout)
	defer cancel()
	if err := s.assetRepo.UpdateLocation(rctx, scope, id, oldClass, oldKey, newKey); err != nil {
		// Row kini private di key baru sementara object public lama masih ada:
		// butuh pembersihan manual.
		s.logger.Error("asset: gagal revert lokasi setelah object public lama gagal dihapus",
			"object_id", id, "old_storage_key", oldKey, "new_storage_key", newKey,
			"delete_error", delErr, "error", err)
		return errors.Join(ErrStorageDeleteFailed, ErrAccessStateUncertain, delErr, err)
	}
	s.cleanupDelete(ctx, id, newKey)
	return errors.Join(ErrStorageDeleteFailed, delErr)
}
