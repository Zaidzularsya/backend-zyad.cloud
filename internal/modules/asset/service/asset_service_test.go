package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/asset/domain"
	"zyad.cloud/internal/modules/asset/repository"
	organizationmodel "zyad.cloud/internal/modules/organization/model"
	"zyad.cloud/internal/platform/storage"
)

const assetServiceOrganizationID = "11111111-1111-1111-1111-111111111111"

func mustAssetScope(t *testing.T) coretenant.Scope {
	t.Helper()
	scope, err := ScopeForOrganization(assetServiceOrganizationID)
	if err != nil {
		t.Fatalf("ScopeForOrganization() error = %v", err)
	}
	return scope
}

type assetRepoStub struct {
	createCalled bool
	createParams repository.CreateAssetObjectParams
	createResult domain.AssetObject
	createErr    error
	getResult    domain.AssetObject
	getErr       error
	deleteCalled bool
	deleteErr    error
	// deleteKey adalah storage_key yang dikembalikan repository.Delete.
	deleteKey    string
	sumSizeBytes int64
	sumSizeErr   error

	listPageResult []domain.AssetObject
	listPageTotal  int64
	listPageErr    error
	listPageFilter repository.ListFilter

	mimeTotals    []repository.MimeTotal
	mimeTotalsErr error

	updateLocationCalls []updateLocationCall
	updateLocationErr   error
	// updateLocationErrs, bila diisi, dipakai per panggilan (urut) menggantikan updateLocationErr.
	updateLocationErrs []error
	onUpdateLocation   func()
}

type updateLocationCall struct {
	ID          string
	Class       domain.ObjectClass
	StorageKey  string
	ExpectedOld string
}

func (s *assetRepoStub) ListPage(_ context.Context, _ coretenant.Scope, f repository.ListFilter) ([]domain.AssetObject, int64, error) {
	s.listPageFilter = f
	return s.listPageResult, s.listPageTotal, s.listPageErr
}

func (s *assetRepoStub) MimeTotals(context.Context, coretenant.Scope) ([]repository.MimeTotal, error) {
	return s.mimeTotals, s.mimeTotalsErr
}

func (s *assetRepoStub) UpdateLocation(_ context.Context, _ coretenant.Scope, id string, class domain.ObjectClass, storageKey, expectedOldKey string) error {
	s.updateLocationCalls = append(s.updateLocationCalls, updateLocationCall{ID: id, Class: class, StorageKey: storageKey, ExpectedOld: expectedOldKey})
	if s.onUpdateLocation != nil {
		s.onUpdateLocation()
	}
	if n := len(s.updateLocationCalls); n <= len(s.updateLocationErrs) {
		return s.updateLocationErrs[n-1]
	}
	return s.updateLocationErr
}

func (s *assetRepoStub) Create(_ context.Context, _ coretenant.Scope, params repository.CreateAssetObjectParams) (domain.AssetObject, error) {
	s.createCalled = true
	s.createParams = params
	if s.createErr != nil {
		return domain.AssetObject{}, s.createErr
	}
	return s.createResult, nil
}

func (s *assetRepoStub) Get(context.Context, coretenant.Scope, string) (domain.AssetObject, error) {
	return s.getResult, s.getErr
}

func (s *assetRepoStub) List(context.Context, coretenant.Scope) ([]domain.AssetObject, error) {
	return nil, nil
}

func (s *assetRepoStub) Delete(context.Context, coretenant.Scope, string) (string, error) {
	s.deleteCalled = true
	return s.deleteKey, s.deleteErr
}

func (s *assetRepoStub) SumSizeBytes(context.Context, coretenant.Scope) (int64, error) {
	return s.sumSizeBytes, s.sumSizeErr
}

type landingMediaSumStub struct {
	total int64
	count int64
	err   error
}

func (s *landingMediaSumStub) CountAndSumSizeBytes(context.Context, coretenant.Scope) (int64, int64, error) {
	return s.count, s.total, s.err
}

func (s *landingMediaSumStub) SumSizeBytes(context.Context, coretenant.Scope) (int64, error) {
	return s.total, s.err
}

type entitlementFinderStub struct {
	entitlement organizationmodel.Entitlement
	err         error
}

func (s *entitlementFinderStub) FindEffective(context.Context, string, string, time.Time) (organizationmodel.Entitlement, error) {
	return s.entitlement, s.err
}

type objectStoragePutStub struct {
	putCalled    bool
	deleteCalled bool
	putErr       error
}

func (s *objectStoragePutStub) Put(context.Context, string, io.Reader, string, int64) error {
	s.putCalled = true
	return s.putErr
}

func (s *objectStoragePutStub) Delete(context.Context, string) error {
	s.deleteCalled = true
	return nil
}

func TestAssetServiceUploadObjectAllowsWhenNoQuotaConfigured(t *testing.T) {
	repo := &assetRepoStub{createResult: domain.AssetObject{ID: "asset-1"}}
	store := &objectStoragePutStub{}
	finder := &entitlementFinderStub{err: pgx.ErrNoRows}
	svc := NewAssetService(repo, &landingMediaSumStub{}, WithAssetObjectStorage(store), WithAssetEntitlementFinder(finder))

	_, err := svc.UploadObject(context.Background(), mustAssetScope(t), UploadObjectParams{
		Filename:  "ktp.png",
		MimeType:  "image/png",
		SizeBytes: 1024,
		Class:     domain.ObjectClassPrivate,
	}, bytes.NewReader(make([]byte, 1024)))
	if err != nil {
		t.Fatalf("UploadObject() error = %v, want nil when no entitlement row exists (unlimited)", err)
	}
	if !repo.createCalled || !store.putCalled {
		t.Fatal("UploadObject() should persist and store the object when quota allows")
	}
}

func TestAssetServiceUploadObjectRejectsWhenOverQuota(t *testing.T) {
	repo := &assetRepoStub{sumSizeBytes: 900}
	store := &objectStoragePutStub{}
	finder := &entitlementFinderStub{entitlement: organizationmodel.Entitlement{
		Limits: map[string]any{"limit": int64(1000)},
	}}
	svc := NewAssetService(repo, &landingMediaSumStub{total: 50}, WithAssetObjectStorage(store), WithAssetEntitlementFinder(finder))

	_, err := svc.UploadObject(context.Background(), mustAssetScope(t), UploadObjectParams{
		Filename:  "big.pdf",
		MimeType:  "application/pdf",
		SizeBytes: 200, // 900 (asset) + 50 (landing) + 200 = 1150 > 1000 limit
		Class:     domain.ObjectClassPrivate,
	}, bytes.NewReader(make([]byte, 200)))
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("UploadObject() error = %v, want %v", err, ErrQuotaExceeded)
	}
	if repo.createCalled || store.putCalled {
		t.Fatal("UploadObject() must not persist or store the object when quota is exceeded")
	}
}

func TestAssetServiceUploadObjectAllowsWhenWithinQuota(t *testing.T) {
	repo := &assetRepoStub{sumSizeBytes: 500, createResult: domain.AssetObject{ID: "asset-1"}}
	store := &objectStoragePutStub{}
	finder := &entitlementFinderStub{entitlement: organizationmodel.Entitlement{
		Limits: map[string]any{"limit": int64(1000)},
	}}
	svc := NewAssetService(repo, &landingMediaSumStub{total: 100}, WithAssetObjectStorage(store), WithAssetEntitlementFinder(finder))

	_, err := svc.UploadObject(context.Background(), mustAssetScope(t), UploadObjectParams{
		Filename:  "small.pdf",
		MimeType:  "application/pdf",
		SizeBytes: 200, // 500 + 100 + 200 = 800 <= 1000
		Class:     domain.ObjectClassPrivate,
	}, bytes.NewReader(make([]byte, 200)))
	if err != nil {
		t.Fatalf("UploadObject() error = %v, want nil when usage stays within limit", err)
	}
	if !repo.createCalled || !store.putCalled {
		t.Fatal("UploadObject() should persist and store the object when quota allows")
	}
}

func TestAssetServiceUploadObjectRejectsInvalidMimeType(t *testing.T) {
	repo := &assetRepoStub{}
	store := &objectStoragePutStub{}
	svc := NewAssetService(repo, &landingMediaSumStub{}, WithAssetObjectStorage(store))

	_, err := svc.UploadObject(context.Background(), mustAssetScope(t), UploadObjectParams{
		Filename:  "malware.exe",
		MimeType:  "application/x-msdownload",
		SizeBytes: 10,
	}, bytes.NewReader(make([]byte, 10)))
	if !errors.Is(err, ErrInvalidMimeType) {
		t.Fatalf("UploadObject() error = %v, want %v", err, ErrInvalidMimeType)
	}
	if repo.createCalled || store.putCalled {
		t.Fatal("UploadObject() must not reach storage/repo for a disallowed mime type")
	}
}

func TestAssetServiceUploadObjectHonorsAllowedMimeTypesOverride(t *testing.T) {
	docx := "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	allowed := map[string]bool{docx: true}

	repo := &assetRepoStub{createResult: domain.AssetObject{ID: "asset-1"}}
	svc := NewAssetService(repo, &landingMediaSumStub{}, WithAssetObjectStorage(&objectStoragePutStub{}))
	if _, err := svc.UploadObject(context.Background(), mustAssetScope(t), UploadObjectParams{
		Filename: "offer.docx", MimeType: docx, SizeBytes: 10, AllowedMimeTypes: allowed,
	}, bytes.NewReader(make([]byte, 10))); err != nil {
		t.Fatalf("UploadObject(docx, override) error = %v, want nil", err)
	}

	// The override replaces the default list rather than extending it.
	_, err := svc.UploadObject(context.Background(), mustAssetScope(t), UploadObjectParams{
		Filename: "photo.png", MimeType: "image/png", SizeBytes: 10, AllowedMimeTypes: allowed,
	}, bytes.NewReader(make([]byte, 10)))
	if !errors.Is(err, ErrInvalidMimeType) {
		t.Fatalf("UploadObject(png, override) error = %v, want %v", err, ErrInvalidMimeType)
	}
}

func TestAssetServiceUploadObjectRejectsFileTooLarge(t *testing.T) {
	repo := &assetRepoStub{}
	store := &objectStoragePutStub{}
	svc := NewAssetService(repo, &landingMediaSumStub{}, WithAssetObjectStorage(store))

	_, err := svc.UploadObject(context.Background(), mustAssetScope(t), UploadObjectParams{
		Filename:  "huge.png",
		MimeType:  "image/png",
		SizeBytes: MaxObjectSizeBytes + 1,
	}, bytes.NewReader(make([]byte, 10)))
	if !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("UploadObject() error = %v, want %v", err, ErrFileTooLarge)
	}
	if repo.createCalled || store.putCalled {
		t.Fatal("UploadObject() must not reach storage/repo for an oversized file")
	}
}

func TestAssetServiceGetUsageSumsAcrossBothTables(t *testing.T) {
	repo := &assetRepoStub{sumSizeBytes: 300}
	finder := &entitlementFinderStub{entitlement: organizationmodel.Entitlement{
		Limits: map[string]any{"limit": int64(1000)},
	}}
	svc := NewAssetService(repo, &landingMediaSumStub{total: 700}, WithAssetEntitlementFinder(finder))

	usage, err := svc.GetUsage(context.Background(), mustAssetScope(t))
	if err != nil {
		t.Fatalf("GetUsage() error = %v", err)
	}
	if usage.UsedBytes != 1000 {
		t.Fatalf("GetUsage().UsedBytes = %d, want 1000 (300 asset + 700 landing)", usage.UsedBytes)
	}
	if usage.LimitBytes == nil || *usage.LimitBytes != 1000 {
		t.Fatalf("GetUsage().LimitBytes = %#v, want 1000", usage.LimitBytes)
	}
}

var _ storage.ObjectStorage = (*objectStoragePutStub)(nil)

type objectStorageReadStub struct {
	objectStoragePutStub
	content string
}

func (s *objectStorageReadStub) Open(context.Context, string) (io.ReadCloser, string, error) {
	return io.NopCloser(strings.NewReader(s.content)), "application/pdf", nil
}

func TestOpenObjectReadsOwnedPrivateObject(t *testing.T) {
	own := "organizations/" + assetServiceOrganizationID + "/private/tenant-storage/q.pdf"
	repo := &assetRepoStub{getResult: domain.AssetObject{ID: "a1", StorageKey: own}}
	svc := NewAssetService(repo, &landingMediaSumStub{}, WithAssetObjectStorage(&objectStorageReadStub{content: "%PDF"}))
	rc, obj, err := svc.OpenObject(context.Background(), mustAssetScope(t), "a1")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	if string(b) != "%PDF" || obj.ID != "a1" {
		t.Fatalf("content=%q obj=%+v", b, obj)
	}
}

func TestOpenObjectRejectsForeignKeyAndUnreadableStorage(t *testing.T) {
	foreign := "organizations/22222222-2222-2222-2222-222222222222/private/tenant-storage/q.pdf"
	svc := NewAssetService(&assetRepoStub{getResult: domain.AssetObject{ID: "a1", StorageKey: foreign}}, &landingMediaSumStub{},
		WithAssetObjectStorage(&objectStorageReadStub{content: "x"}))
	if _, _, err := svc.OpenObject(context.Background(), mustAssetScope(t), "a1"); err == nil {
		t.Fatal("foreign object key must be rejected")
	}
	own := "organizations/" + assetServiceOrganizationID + "/private/tenant-storage/q.pdf"
	svc = NewAssetService(&assetRepoStub{getResult: domain.AssetObject{ID: "a1", StorageKey: own}}, &landingMediaSumStub{},
		WithAssetObjectStorage(&objectStoragePutStub{}))
	if _, _, err := svc.OpenObject(context.Background(), mustAssetScope(t), "a1"); !errors.Is(err, ErrStorageReadUnsupported) {
		t.Fatalf("err = %v, want ErrStorageReadUnsupported", err)
	}
}

func uploadWith(t *testing.T, p UploadObjectParams) (*assetRepoStub, *objectStoragePutStub, error) {
	t.Helper()
	repo := &assetRepoStub{createResult: domain.AssetObject{ID: "asset-1"}}
	store := &objectStoragePutStub{}
	svc := NewAssetService(repo, &landingMediaSumStub{}, WithAssetObjectStorage(store))
	if p.SizeBytes == 0 && p.Filename != "" {
		p.SizeBytes = 10
	}
	_, err := svc.UploadObject(context.Background(), mustAssetScope(t), p, bytes.NewReader(make([]byte, 10)))
	return repo, store, err
}

func TestUploadObject_AcceptsExpandedTypes(t *testing.T) {
	cases := map[string]string{
		"song.mp3":   "audio/mpeg",
		"clip.mp4":   "video/mp4",
		"sheet.xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		"pack.zip":   "application/zip",
		"SCAN.PDF":   "application/pdf",
	}
	for name, want := range cases {
		repo, store, err := uploadWith(t, UploadObjectParams{Filename: name, MimeType: "application/octet-stream", ExpandedTypes: true})
		if err != nil {
			t.Fatalf("%s: error = %v", name, err)
		}
		if !repo.createCalled || !store.putCalled {
			t.Fatalf("%s: must be stored", name)
		}
		if repo.createParams.MimeType != want {
			t.Fatalf("%s: mime = %q, want %q", name, repo.createParams.MimeType, want)
		}
	}
}

func TestUploadObject_RejectsSvgHtmlExe(t *testing.T) {
	for _, name := range []string{"a.svg", "a.html", "a.js", "a.exe"} {
		// Header palsu image/png tidak boleh meloloskan ekstensi terlarang.
		repo, store, err := uploadWith(t, UploadObjectParams{Filename: name, MimeType: "image/png", ExpandedTypes: true})
		if !errors.Is(err, ErrInvalidMimeType) {
			t.Fatalf("%s: error = %v, want ErrInvalidMimeType", name, err)
		}
		if repo.createCalled || store.putCalled {
			t.Fatalf("%s: must not reach storage/repo", name)
		}
	}
}

func TestUploadObject_RejectsNoExtension(t *testing.T) {
	_, _, err := uploadWith(t, UploadObjectParams{Filename: "README", MimeType: "application/pdf", ExpandedTypes: true})
	if !errors.Is(err, ErrInvalidMimeType) {
		t.Fatalf("error = %v, want ErrInvalidMimeType", err)
	}
}

func TestUploadObject_CustomAllowListUnchanged(t *testing.T) {
	repo, _, err := uploadWith(t, UploadObjectParams{
		Filename: "attachment", MimeType: "text/csv",
		AllowedMimeTypes: map[string]bool{"text/csv": true},
	})
	if err != nil {
		t.Fatalf("error = %v, want nil", err)
	}
	if repo.createParams.MimeType != "text/csv" {
		t.Fatalf("mime = %q, want text/csv", repo.createParams.MimeType)
	}
}

func TestUploadObject_RejectsEmptyFile(t *testing.T) {
	repo := &assetRepoStub{}
	store := &objectStoragePutStub{}
	svc := NewAssetService(repo, &landingMediaSumStub{}, WithAssetObjectStorage(store))
	_, err := svc.UploadObject(context.Background(), mustAssetScope(t), UploadObjectParams{
		Filename: "empty.pdf", MimeType: "application/pdf", SizeBytes: 0, ExpandedTypes: true,
	}, bytes.NewReader(nil))
	if !errors.Is(err, ErrEmptyFile) {
		t.Fatalf("error = %v, want ErrEmptyFile", err)
	}
	if repo.createCalled || store.putCalled {
		t.Fatal("must not reach storage/repo")
	}
}

// Jalur legacy (CRM, dll): tanpa ExpandedTypes, hanya JPG/PNG/WEBP/PDF dari header MIME.
func TestUploadObject_LegacyPathKeepsFourTypesFromHeader(t *testing.T) {
	for _, name := range []string{"clip.mp4", "pack.zip", "sheet.xlsx", "song.mp3"} {
		mime := map[string]string{"clip.mp4": "video/mp4", "pack.zip": "application/zip",
			"sheet.xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "song.mp3": "audio/mpeg"}[name]
		repo, store, err := uploadWith(t, UploadObjectParams{Filename: name, MimeType: mime})
		if !errors.Is(err, ErrInvalidMimeType) {
			t.Fatalf("%s: error = %v, want ErrInvalidMimeType", name, err)
		}
		if repo.createCalled || store.putCalled {
			t.Fatalf("%s: must not reach storage/repo", name)
		}
	}
	// Tanpa ekstensi tetap lolos selama header MIME-nya image/jpeg.
	repo, _, err := uploadWith(t, UploadObjectParams{Filename: "camera-upload", MimeType: "image/jpeg"})
	if err != nil {
		t.Fatalf("extensionless image/jpeg: error = %v, want nil", err)
	}
	if repo.createParams.MimeType != "image/jpeg" {
		t.Fatalf("mime = %q, want image/jpeg", repo.createParams.MimeType)
	}
	// Nama file tidak dipercaya di jalur legacy: header menentukan.
	if _, _, err := uploadWith(t, UploadObjectParams{Filename: "x.pdf", MimeType: "application/zip"}); !errors.Is(err, ErrInvalidMimeType) {
		t.Fatalf("zip header: error = %v, want ErrInvalidMimeType", err)
	}
}

func TestUploadObject_LegacyPathRejectsEmptyFile(t *testing.T) {
	svc := NewAssetService(&assetRepoStub{}, &landingMediaSumStub{}, WithAssetObjectStorage(&objectStoragePutStub{}))
	_, err := svc.UploadObject(context.Background(), mustAssetScope(t), UploadObjectParams{
		Filename: "a.png", MimeType: "image/png", SizeBytes: 0,
	}, bytes.NewReader(nil))
	if !errors.Is(err, ErrEmptyFile) {
		t.Fatalf("error = %v, want ErrEmptyFile", err)
	}
}

func TestUploadObject_ReturnsDecoratedObject(t *testing.T) {
	repo := &assetRepoStub{createResult: domain.AssetObject{
		ID: "a1", StorageKey: "organizations/o/public/x.png", MimeType: "image/png",
		Class: domain.ObjectClassPublic, Label: "crm_lead:1",
	}}
	svc := NewAssetService(repo, &landingMediaSumStub{}, WithAssetObjectStorage(&objectStoragePutStub{}),
		WithAssetPublicBaseURL(" https://cdn.test/ "))
	got, err := svc.UploadObject(context.Background(), mustAssetScope(t), UploadObjectParams{
		Filename: "x.png", MimeType: "image/png", SizeBytes: 10, Class: domain.ObjectClassPublic, ExpandedTypes: true,
	}, bytes.NewReader(make([]byte, 10)))
	if err != nil {
		t.Fatal(err)
	}
	if got.Category != domain.CategoryImage || got.Origin != domain.OriginCRMLead ||
		got.PublicURL != "https://cdn.test/public/media/organizations/o/public/x.png" {
		t.Fatalf("not decorated: %+v", got)
	}
}

func TestDeleteObject_RemovesKeyReturnedByRepositoryDelete(t *testing.T) {
	repo := &assetRepoStub{
		getResult: domain.AssetObject{ID: "a1", StorageKey: "K_old"},
		deleteKey: "K_new",
	}
	store := &objectStorageMoveStub{}
	svc := NewAssetService(repo, &landingMediaSumStub{}, WithAssetObjectStorage(store))
	if err := svc.DeleteObject(context.Background(), mustAssetScope(t), "a1"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(store.deleteKeys, []string{"K_new"}) {
		t.Fatalf("storage delete keys = %v, want [K_new]", store.deleteKeys)
	}
}

func TestGetSummary_GroupsMimeIntoCategories(t *testing.T) {
	repo := &assetRepoStub{mimeTotals: []repository.MimeTotal{
		{MimeType: "application/pdf", Count: 2, SizeBytes: 20},
		{MimeType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document", Count: 1, SizeBytes: 5},
		{MimeType: "image/png", Count: 3, SizeBytes: 30},
		{MimeType: "video/mp4", Count: 1, SizeBytes: 100},
		{MimeType: "audio/mpeg", Count: 4, SizeBytes: 40},
		{MimeType: "application/zip", Count: 5, SizeBytes: 50},
	}}
	svc := NewAssetService(repo, &landingMediaSumStub{})

	got, err := svc.GetSummary(context.Background(), mustAssetScope(t))
	if err != nil {
		t.Fatalf("GetSummary() error = %v", err)
	}
	want := []CategorySummary{
		{Key: domain.CategoryDocument, Count: 3, SizeBytes: 25},
		{Key: domain.CategoryImage, Count: 3, SizeBytes: 30},
		{Key: domain.CategoryVideo, Count: 1, SizeBytes: 100},
		{Key: domain.CategoryAudio, Count: 4, SizeBytes: 40},
		{Key: domain.CategoryArchive, Count: 5, SizeBytes: 50},
	}
	if !reflect.DeepEqual(got.Categories, want) {
		t.Fatalf("Categories = %+v, want %+v", got.Categories, want)
	}
}

func TestGetSummary_AlwaysFiveCategoriesInOrder(t *testing.T) {
	svc := NewAssetService(&assetRepoStub{}, &landingMediaSumStub{})

	got, err := svc.GetSummary(context.Background(), mustAssetScope(t))
	if err != nil {
		t.Fatalf("GetSummary() error = %v", err)
	}
	keys := []domain.Category{domain.CategoryDocument, domain.CategoryImage, domain.CategoryVideo, domain.CategoryAudio, domain.CategoryArchive}
	if len(got.Categories) != len(keys) {
		t.Fatalf("len(Categories) = %d, want %d", len(got.Categories), len(keys))
	}
	for i, k := range keys {
		c := got.Categories[i]
		if c.Key != k || c.Count != 0 || c.SizeBytes != 0 {
			t.Fatalf("Categories[%d] = %+v, want zero %s", i, c, k)
		}
	}
}

func TestGetSummary_UsedBytesMatchesUsage(t *testing.T) {
	repo := &assetRepoStub{sumSizeBytes: 100}
	finder := &entitlementFinderStub{entitlement: organizationmodel.Entitlement{
		Limits: map[string]any{"limit": int64(1000)},
	}}
	svc := NewAssetService(repo, &landingMediaSumStub{total: 40, count: 2}, WithAssetEntitlementFinder(finder))

	got, err := svc.GetSummary(context.Background(), mustAssetScope(t))
	if err != nil {
		t.Fatalf("GetSummary() error = %v", err)
	}
	usage, err := svc.GetUsage(context.Background(), mustAssetScope(t))
	if err != nil {
		t.Fatalf("GetUsage() error = %v", err)
	}
	if got.UsedBytes != 140 || got.UsedBytes != usage.UsedBytes {
		t.Fatalf("UsedBytes = %d, usage = %d, want 140", got.UsedBytes, usage.UsedBytes)
	}
	if got.LimitBytes == nil || *got.LimitBytes != 1000 {
		t.Fatalf("LimitBytes = %v, want 1000", got.LimitBytes)
	}
	if got.LandingMedia.Count != 2 || got.LandingMedia.SizeBytes != 40 {
		t.Fatalf("LandingMedia = %+v, want {2 40}", got.LandingMedia)
	}
}

func TestListObjectsPage_NormalizesPaging(t *testing.T) {
	cases := []struct {
		name                   string
		page, perPage          int
		wantLimit, wantOffset  int
		category, wantCategory domain.Category
	}{
		{"defaults", 0, 0, 30, 0, "", ""},
		{"cap", 1, 500, 100, 0, "", ""},
		{"page 3", 3, 20, 20, 40, domain.CategoryImage, domain.CategoryImage},
		{"invalid category", 1, 10, 10, 0, "bogus", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &assetRepoStub{}
			svc := NewAssetService(repo, &landingMediaSumStub{})
			_, err := svc.ListObjectsPage(context.Background(), mustAssetScope(t), ListObjectsParams{
				Search: "x", Sort: "name", Order: "asc", Category: tc.category, Page: tc.page, PerPage: tc.perPage,
			})
			if err != nil {
				t.Fatalf("ListObjectsPage() error = %v", err)
			}
			f := repo.listPageFilter
			if f.Limit != tc.wantLimit || f.Offset != tc.wantOffset || f.Category != tc.wantCategory {
				t.Fatalf("filter = %+v, want limit %d offset %d category %q", f, tc.wantLimit, tc.wantOffset, tc.wantCategory)
			}
			if f.Search != "x" || f.Sort != "name" || f.Order != "asc" {
				t.Fatalf("filter passthrough broken: %+v", f)
			}
		})
	}
}

func TestListObjectsPage_DecoratesCategoryAndOrigin(t *testing.T) {
	repo := &assetRepoStub{
		listPageResult: []domain.AssetObject{{ID: "a1", MimeType: "application/pdf", Label: "crm_lead:abc", Class: domain.ObjectClassPrivate}},
		listPageTotal:  7,
	}
	svc := NewAssetService(repo, &landingMediaSumStub{})
	got, err := svc.ListObjectsPage(context.Background(), mustAssetScope(t), ListObjectsParams{})
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if got.Total != 7 || len(got.Items) != 1 {
		t.Fatalf("result = %+v", got)
	}
	if got.Items[0].Origin != domain.Origin("crm_lead") || got.Items[0].Category != domain.CategoryDocument {
		t.Fatalf("item = %+v", got.Items[0])
	}
}

func TestListObjectsPage_PublicURLOnlyForPublicClass(t *testing.T) {
	repo := &assetRepoStub{listPageResult: []domain.AssetObject{
		{ID: "pub", StorageKey: "organizations/o/public/tenant-storage/a.png", MimeType: "image/png", Class: domain.ObjectClassPublic},
		{ID: "priv", StorageKey: "organizations/o/private/tenant-storage/b.png", MimeType: "image/png", Class: domain.ObjectClassPrivate},
	}}
	svc := NewAssetService(repo, &landingMediaSumStub{}, WithAssetPublicBaseURL("https://x.test/"))
	got, err := svc.ListObjectsPage(context.Background(), mustAssetScope(t), ListObjectsParams{})
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if want := "https://x.test/public/media/organizations/o/public/tenant-storage/a.png"; got.Items[0].PublicURL != want {
		t.Fatalf("public url = %q, want %q", got.Items[0].PublicURL, want)
	}
	if got.Items[1].PublicURL != "" {
		t.Fatalf("private item must not have PublicURL, got %q", got.Items[1].PublicURL)
	}
}

type presignPlainStub struct {
	objectStoragePutStub
	gotKey string
}

func (s *presignPlainStub) PresignPut(context.Context, string, string, int64) (storage.PresignedResult, error) {
	return storage.PresignedResult{}, nil
}

func (s *presignPlainStub) PresignGet(_ context.Context, key string) (storage.PresignedResult, error) {
	s.gotKey = key
	return storage.PresignedResult{URL: "https://plain.test/x", Method: "GET"}, nil
}

type presignNamedStub struct {
	presignPlainStub
	gotName   string
	gotInline bool
}

func (s *presignNamedStub) PresignGetAs(_ context.Context, key, filename string, inline bool) (storage.PresignedResult, error) {
	s.gotKey, s.gotName, s.gotInline = key, filename, inline
	return storage.PresignedResult{URL: "https://named.test/x", Method: "GET"}, nil
}

func TestDownloadURLAs_UsesNamedPresignerWhenAvailable(t *testing.T) {
	key := "organizations/" + assetServiceOrganizationID + "/private/tenant-storage/q.pdf"
	repo := &assetRepoStub{getResult: domain.AssetObject{ID: "a1", StorageKey: key, Filename: "Laporan Q3.pdf"}}
	st := &presignNamedStub{}
	svc := NewAssetService(repo, &landingMediaSumStub{}, WithAssetObjectStorage(st))

	res, err := svc.DownloadURLAs(context.Background(), mustAssetScope(t), "a1", DispositionInline)
	if err != nil {
		t.Fatal(err)
	}
	if res.DownloadURL != "https://named.test/x" || st.gotName != "Laporan Q3.pdf" || !st.gotInline || st.gotKey != key {
		t.Fatalf("res=%+v stub=%+v", res, st)
	}
	// DownloadURL (dipakai CRM/email) = presign polos, tanpa Content-Disposition paksa.
	st.gotName, st.gotInline = "", false
	res, err = svc.DownloadURL(context.Background(), mustAssetScope(t), "a1")
	if err != nil {
		t.Fatal(err)
	}
	if res.DownloadURL != "https://plain.test/x" || st.gotName != "" {
		t.Fatalf("DownloadURL must be plain presign: res=%+v name=%q", res, st.gotName)
	}
}

func TestDownloadURL_FallsBackToPlainPresign(t *testing.T) {
	repo := &assetRepoStub{getResult: domain.AssetObject{ID: "a1", StorageKey: "k", Filename: "f.pdf"}}
	st := &presignPlainStub{}
	svc := NewAssetService(repo, &landingMediaSumStub{}, WithAssetObjectStorage(st))
	res, err := svc.DownloadURL(context.Background(), mustAssetScope(t), "a1")
	if err != nil {
		t.Fatal(err)
	}
	if res.DownloadURL != "https://plain.test/x" || st.gotKey != "k" {
		t.Fatalf("res=%+v", res)
	}
	svc2 := NewAssetService(repo, &landingMediaSumStub{}, WithAssetObjectStorage(&objectStoragePutStub{}))
	if _, err := svc2.DownloadURL(context.Background(), mustAssetScope(t), "a1"); !errors.Is(err, storage.ErrPresignUnsupported) {
		t.Fatalf("err = %v", err)
	}
}

// objectStorageMoveStub mencatat semua panggilan Open/Put/Delete untuk tes ChangeAccess.
type objectStorageMoveStub struct {
	content    string
	openKeys   []string
	putKeys    []string
	putBodies  []string
	putMimes   []string
	putSizes   []int64
	putErr     error
	deleteKeys []string
	// deleteErrs memetakan key -> error untuk Delete.
	deleteErrs map[string]error
	// deleteCtxErrs mencatat ctx.Err() saat Delete dipanggil.
	deleteCtxErrs []error
}

func (s *objectStorageMoveStub) Open(_ context.Context, key string) (io.ReadCloser, string, error) {
	s.openKeys = append(s.openKeys, key)
	return io.NopCloser(strings.NewReader(s.content)), "application/octet-stream", nil
}

func (s *objectStorageMoveStub) Put(_ context.Context, key string, r io.Reader, mime string, size int64) error {
	s.putKeys = append(s.putKeys, key)
	b, _ := io.ReadAll(r)
	s.putBodies = append(s.putBodies, string(b))
	s.putMimes = append(s.putMimes, mime)
	s.putSizes = append(s.putSizes, size)
	return s.putErr
}

func (s *objectStorageMoveStub) Delete(ctx context.Context, key string) error {
	s.deleteKeys = append(s.deleteKeys, key)
	s.deleteCtxErrs = append(s.deleteCtxErrs, ctx.Err())
	return s.deleteErrs[key]
}

func (s *objectStorageMoveStub) storageCalls() int {
	return len(s.openKeys) + len(s.putKeys) + len(s.deleteKeys)
}

func changeAccessFixture(class domain.ObjectClass, label string) (*assetRepoStub, *objectStorageMoveStub, AssetService, domain.AssetObject) {
	oldKey := "organizations/" + assetServiceOrganizationID + "/" + string(class) + "/tenant-storage/old.pdf"
	obj := domain.AssetObject{
		ID: "a1", StorageKey: oldKey, Filename: "laporan.pdf", MimeType: "application/pdf",
		SizeBytes: 4, Class: class, Label: label,
	}
	repo := &assetRepoStub{getResult: obj}
	store := &objectStorageMoveStub{content: "%PDF"}
	svc := NewAssetService(repo, &landingMediaSumStub{}, WithAssetObjectStorage(store),
		WithAssetPublicBaseURL("https://api.example.test"))
	return repo, store, svc, obj
}

func TestChangeAccess_MovesObjectAndUpdatesRow(t *testing.T) {
	repo, store, svc, old := changeAccessFixture(domain.ObjectClassPrivate, "")
	got, err := svc.ChangeAccess(context.Background(), mustAssetScope(t), "a1", domain.ObjectClassPublic)
	if err != nil {
		t.Fatalf("ChangeAccess() error = %v", err)
	}
	if len(store.openKeys) != 1 || store.openKeys[0] != old.StorageKey {
		t.Fatalf("open keys = %v, want [%s]", store.openKeys, old.StorageKey)
	}
	if len(store.putKeys) != 1 {
		t.Fatalf("put calls = %d, want 1", len(store.putKeys))
	}
	newKey := store.putKeys[0]
	wantPrefix := "organizations/" + assetServiceOrganizationID + "/public/tenant-storage/"
	if !strings.HasPrefix(newKey, wantPrefix) || !strings.Contains(newKey, "/public/") || newKey == old.StorageKey {
		t.Fatalf("new key = %q, want prefix %q", newKey, wantPrefix)
	}
	if !strings.HasSuffix(newKey, ".pdf") {
		t.Fatalf("new key = %q, want .pdf extension", newKey)
	}
	if store.putBodies[0] != "%PDF" || store.putMimes[0] != old.MimeType || store.putSizes[0] != old.SizeBytes {
		t.Fatalf("put body=%q mime=%q size=%d", store.putBodies[0], store.putMimes[0], store.putSizes[0])
	}
	if len(repo.updateLocationCalls) != 1 {
		t.Fatalf("UpdateLocation calls = %d, want 1", len(repo.updateLocationCalls))
	}
	call := repo.updateLocationCalls[0]
	if call.ID != "a1" || call.Class != domain.ObjectClassPublic || call.StorageKey != newKey || call.ExpectedOld != old.StorageKey {
		t.Fatalf("UpdateLocation call = %+v", call)
	}
	if !reflect.DeepEqual(store.deleteKeys, []string{old.StorageKey}) {
		t.Fatalf("delete keys = %v, want only old key", store.deleteKeys)
	}
	if got.StorageKey != newKey || got.Class != domain.ObjectClassPublic {
		t.Fatalf("returned object = %+v", got)
	}
	if got.PublicURL != "https://api.example.test/public/media/"+newKey {
		t.Fatalf("PublicURL = %q", got.PublicURL)
	}
	if got.Origin != domain.OriginManual || got.Category == "" {
		t.Fatalf("object not decorated: %+v", got)
	}
}

func TestChangeAccess_PublicToPrivate(t *testing.T) {
	repo, store, svc, old := changeAccessFixture(domain.ObjectClassPublic, "brosur")
	got, err := svc.ChangeAccess(context.Background(), mustAssetScope(t), "a1", domain.ObjectClassPrivate)
	if err != nil {
		t.Fatalf("ChangeAccess() error = %v", err)
	}
	newKey := store.putKeys[0]
	if !strings.Contains(newKey, "/private/tenant-storage/") {
		t.Fatalf("new key = %q, want private segment", newKey)
	}
	if repo.updateLocationCalls[0].Class != domain.ObjectClassPrivate || repo.updateLocationCalls[0].StorageKey != newKey {
		t.Fatalf("UpdateLocation call = %+v", repo.updateLocationCalls[0])
	}
	if !reflect.DeepEqual(store.deleteKeys, []string{old.StorageKey}) {
		t.Fatalf("delete keys = %v", store.deleteKeys)
	}
	if got.PublicURL != "" || got.Class != domain.ObjectClassPrivate || got.StorageKey != newKey {
		t.Fatalf("returned object = %+v", got)
	}
}

func TestChangeAccess_NoopWhenSameClass(t *testing.T) {
	repo, store, svc, old := changeAccessFixture(domain.ObjectClassPublic, "")
	got, err := svc.ChangeAccess(context.Background(), mustAssetScope(t), "a1", domain.ObjectClassPublic)
	if err != nil {
		t.Fatalf("ChangeAccess() error = %v", err)
	}
	if store.storageCalls() != 0 || len(repo.updateLocationCalls) != 0 {
		t.Fatalf("no-op expected: storage calls=%d updates=%d", store.storageCalls(), len(repo.updateLocationCalls))
	}
	if got.StorageKey != old.StorageKey || got.PublicURL == "" {
		t.Fatalf("returned object = %+v", got)
	}
}

func TestChangeAccess_RejectsNonManualOrigin(t *testing.T) {
	for _, label := range []string{"invoice", "mail_message:x", "crm_lead:abc", "quotation"} {
		repo, store, svc, _ := changeAccessFixture(domain.ObjectClassPrivate, label)
		_, err := svc.ChangeAccess(context.Background(), mustAssetScope(t), "a1", domain.ObjectClassPublic)
		if !errors.Is(err, ErrAccessChangeNotAllowed) {
			t.Fatalf("label %q: err = %v, want ErrAccessChangeNotAllowed", label, err)
		}
		if store.storageCalls() != 0 || len(repo.updateLocationCalls) != 0 {
			t.Fatalf("label %q: storage/repo must not be touched", label)
		}
	}
}

func TestChangeAccess_RollsBackNewKeyWhenUpdateFails(t *testing.T) {
	repo, store, svc, old := changeAccessFixture(domain.ObjectClassPrivate, "")
	updateErr := errors.New("db down")
	repo.updateLocationErr = updateErr
	_, err := svc.ChangeAccess(context.Background(), mustAssetScope(t), "a1", domain.ObjectClassPublic)
	if !errors.Is(err, updateErr) {
		t.Fatalf("err = %v, want %v", err, updateErr)
	}
	if len(store.putKeys) != 1 {
		t.Fatalf("put calls = %d", len(store.putKeys))
	}
	if !reflect.DeepEqual(store.deleteKeys, []string{store.putKeys[0]}) {
		t.Fatalf("delete keys = %v, want only new key %q (old %q must stay)", store.deleteKeys, store.putKeys[0], old.StorageKey)
	}
}

func TestChangeAccess_PutFailureLeavesRowAndOldObject(t *testing.T) {
	repo, store, svc, _ := changeAccessFixture(domain.ObjectClassPrivate, "")
	putErr := errors.New("s3 down")
	store.putErr = putErr
	_, err := svc.ChangeAccess(context.Background(), mustAssetScope(t), "a1", domain.ObjectClassPublic)
	if !errors.Is(err, putErr) {
		t.Fatalf("err = %v, want %v", err, putErr)
	}
	if len(repo.updateLocationCalls) != 0 {
		t.Fatal("UpdateLocation must not be called when Put fails")
	}
	// Hanya salinan baru (yang mungkin tertulis sebagian) yang dibuang.
	if !reflect.DeepEqual(store.deleteKeys, []string{store.putKeys[0]}) {
		t.Fatalf("delete keys = %v, want only new key %q", store.deleteKeys, store.putKeys[0])
	}
}

func TestChangeAccess_InvalidClass(t *testing.T) {
	for _, class := range []domain.ObjectClass{"", "temp", "secret"} {
		repo, store, svc, _ := changeAccessFixture(domain.ObjectClassPrivate, "")
		_, err := svc.ChangeAccess(context.Background(), mustAssetScope(t), "a1", class)
		if !errors.Is(err, ErrInvalidObjectClass) {
			t.Fatalf("class %q: err = %v, want ErrInvalidObjectClass", class, err)
		}
		if store.storageCalls() != 0 || len(repo.updateLocationCalls) != 0 {
			t.Fatalf("class %q: nothing must be touched", class)
		}
	}
}

func TestChangeAccess_RejectsForeignKeyAndUnreadableStorage(t *testing.T) {
	foreign := "organizations/22222222-2222-2222-2222-222222222222/private/tenant-storage/q.pdf"
	repo := &assetRepoStub{getResult: domain.AssetObject{ID: "a1", StorageKey: foreign, Filename: "q.pdf",
		MimeType: "application/pdf", SizeBytes: 4, Class: domain.ObjectClassPrivate}}
	store := &objectStorageMoveStub{content: "%PDF"}
	svc := NewAssetService(repo, &landingMediaSumStub{}, WithAssetObjectStorage(store))
	if _, err := svc.ChangeAccess(context.Background(), mustAssetScope(t), "a1", domain.ObjectClassPublic); err == nil {
		t.Fatal("foreign object key must be rejected")
	}
	if store.storageCalls() != 0 || len(repo.updateLocationCalls) != 0 {
		t.Fatal("foreign key: nothing must be touched")
	}

	repo2, _, _, _ := changeAccessFixture(domain.ObjectClassPrivate, "")
	svc2 := NewAssetService(repo2, &landingMediaSumStub{}, WithAssetObjectStorage(&objectStoragePutStub{}))
	if _, err := svc2.ChangeAccess(context.Background(), mustAssetScope(t), "a1", domain.ObjectClassPublic); !errors.Is(err, ErrStorageReadUnsupported) {
		t.Fatalf("err = %v, want ErrStorageReadUnsupported", err)
	}
}

func TestChangeAccess_RevertsWhenOldPublicKeyDeleteFails(t *testing.T) {
	repo, store, svc, old := changeAccessFixture(domain.ObjectClassPublic, "")
	delErr := errors.New("s3 delete failed")
	store.deleteErrs = map[string]error{old.StorageKey: delErr}
	_, err := svc.ChangeAccess(context.Background(), mustAssetScope(t), "a1", domain.ObjectClassPrivate)
	if !errors.Is(err, ErrStorageDeleteFailed) || !errors.Is(err, delErr) {
		t.Fatalf("err = %v, want ErrStorageDeleteFailed wrapping %v", err, delErr)
	}
	if errors.Is(err, ErrAccessStateUncertain) {
		t.Fatal("clean revert must not be reported as uncertain state")
	}
	newKey := store.putKeys[0]
	if len(repo.updateLocationCalls) != 2 {
		t.Fatalf("UpdateLocation calls = %+v, want 2 (move + revert)", repo.updateLocationCalls)
	}
	revert := repo.updateLocationCalls[1]
	if revert.Class != domain.ObjectClassPublic || revert.StorageKey != old.StorageKey || revert.ExpectedOld != newKey {
		t.Fatalf("revert call = %+v, want back to old key/class with expected new key", revert)
	}
	if !reflect.DeepEqual(store.deleteKeys, []string{old.StorageKey, newKey}) {
		t.Fatalf("delete keys = %v, want [old, new]", store.deleteKeys)
	}
}

func TestChangeAccess_OldPrivateKeyDeleteFailureIsLogOnly(t *testing.T) {
	repo, store, svc, old := changeAccessFixture(domain.ObjectClassPrivate, "")
	store.deleteErrs = map[string]error{old.StorageKey: errors.New("s3 delete failed")}
	got, err := svc.ChangeAccess(context.Background(), mustAssetScope(t), "a1", domain.ObjectClassPublic)
	if err != nil {
		t.Fatalf("ChangeAccess() error = %v, want nil (private orphan not exposed)", err)
	}
	if len(repo.updateLocationCalls) != 1 || got.StorageKey != store.putKeys[0] {
		t.Fatalf("updates=%+v got=%+v", repo.updateLocationCalls, got)
	}
}

func TestChangeAccess_CASMissDeletesNewKeyOnly(t *testing.T) {
	repo, store, svc, old := changeAccessFixture(domain.ObjectClassPrivate, "")
	repo.updateLocationErr = pgx.ErrNoRows
	_, err := svc.ChangeAccess(context.Background(), mustAssetScope(t), "a1", domain.ObjectClassPublic)
	if !errors.Is(err, ErrAccessChangeConflict) || !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("err = %v, want ErrAccessChangeConflict wrapping pgx.ErrNoRows", err)
	}
	if repo.updateLocationCalls[0].ExpectedOld != old.StorageKey {
		t.Fatalf("expected old key = %q, want %q", repo.updateLocationCalls[0].ExpectedOld, old.StorageKey)
	}
	if !reflect.DeepEqual(store.deleteKeys, []string{store.putKeys[0]}) {
		t.Fatalf("delete keys = %v, want only new key", store.deleteKeys)
	}
}

func TestChangeAccess_CleanupSurvivesCanceledRequest(t *testing.T) {
	repo, store, svc, _ := changeAccessFixture(domain.ObjectClassPrivate, "")
	ctx, cancel := context.WithCancel(context.Background())
	// Klien putus tepat saat update DB gagal: rollback hapus key baru tetap harus jalan.
	repo.updateLocationErr = errors.New("db down")
	repo.onUpdateLocation = cancel
	_, _ = svc.ChangeAccess(ctx, mustAssetScope(t), "a1", domain.ObjectClassPublic)
	if len(store.deleteCtxErrs) != 1 || store.deleteCtxErrs[0] != nil {
		t.Fatalf("cleanup delete ctx errs = %v, want detached (nil)", store.deleteCtxErrs)
	}
}

func TestChangeAccess_RevertFailureKeepsNewKey(t *testing.T) {
	repo, store, svc, old := changeAccessFixture(domain.ObjectClassPublic, "")
	store.deleteErrs = map[string]error{old.StorageKey: errors.New("s3 delete failed")}
	revertErr := errors.New("db down")
	repo.updateLocationErrs = []error{nil, revertErr}
	_, err := svc.ChangeAccess(context.Background(), mustAssetScope(t), "a1", domain.ObjectClassPrivate)
	if !errors.Is(err, ErrStorageDeleteFailed) || !errors.Is(err, revertErr) || !errors.Is(err, ErrAccessStateUncertain) {
		t.Fatalf("err = %v, want ErrStorageDeleteFailed, ErrAccessStateUncertain and revert error", err)
	}
	// Row tetap menunjuk key baru, jadi key baru tidak boleh dihapus.
	if !reflect.DeepEqual(store.deleteKeys, []string{old.StorageKey}) {
		t.Fatalf("delete keys = %v, want only old key attempt", store.deleteKeys)
	}
}
