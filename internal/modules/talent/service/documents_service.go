package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/modules/talent/domain"
	"zyad.cloud/internal/modules/talent/dto"
	"zyad.cloud/internal/modules/talent/repository"
	"zyad.cloud/internal/platform/storage"
)

const (
	maxTalentDocBytes int64 = 5 * 1024 * 1024 // 5 MB per document
	maxTalentDocCount       = 20
)

var allowedTalentDocMIME = map[string]string{
	"application/pdf": ".pdf",
	"image/jpeg":      ".jpg",
	"image/png":       ".png",
	"image/webp":      ".webp",
}

type DocumentStorage interface {
	storage.ObjectStorage
	storage.PrivateObjectReader
}

type UploadDocumentInput struct {
	DocType  string
	Title    string
	FileName string
	Content  []byte
}

func (s *Service) SetDocumentStorage(store DocumentStorage) {
	s.docStorage = store
}

func toDocumentResponse(d domain.Document) dto.TalentDocumentResponse {
	return dto.TalentDocumentResponse{
		ID:          d.ID,
		DocType:     string(d.DocType),
		Title:       d.Title,
		FileName:    d.FileName,
		ContentType: d.ContentType,
		FileSize:    d.FileSize,
		CreatedAt:   d.CreatedAt,
	}
}

func (s *Service) ListMyDocuments(ctx context.Context, userID string) ([]dto.TalentDocumentResponse, error) {
	docs, err := s.repo.ListDocumentsByUser(ctx, userID)
	if err != nil {
		return nil, coreerrors.Wrap("TALENT_DOCS_LIST_FAILED", "gagal memuat daftar dokumen", http.StatusInternalServerError, err)
	}
	out := make([]dto.TalentDocumentResponse, 0, len(docs))
	for _, d := range docs {
		out = append(out, toDocumentResponse(d))
	}
	return out, nil
}

func (s *Service) UploadMyDocument(ctx context.Context, userID string, in UploadDocumentInput) (dto.TalentDocumentResponse, error) {
	if s.docStorage == nil {
		return dto.TalentDocumentResponse{}, coreerrors.New("STORAGE_UNAVAILABLE", "penyimpanan dokumen belum dikonfigurasi", http.StatusServiceUnavailable)
	}

	docType := domain.DocumentType(strings.TrimSpace(in.DocType))
	if !docType.Valid() {
		return dto.TalentDocumentResponse{}, coreerrors.New("VALIDATION_ERROR", "jenis dokumen tidak valid (pilih ktp, cv, certificate, portfolio, atau other)", http.StatusUnprocessableEntity)
	}
	if len(in.Content) == 0 {
		return dto.TalentDocumentResponse{}, coreerrors.New("VALIDATION_ERROR", "file dokumen tidak boleh kosong", http.StatusUnprocessableEntity)
	}
	if int64(len(in.Content)) > maxTalentDocBytes {
		return dto.TalentDocumentResponse{}, coreerrors.New("VALIDATION_ERROR", "ukuran file maksimal 5 MB", http.StatusRequestEntityTooLarge)
	}

	existing, err := s.repo.ListDocumentsByUser(ctx, userID)
	if err != nil {
		return dto.TalentDocumentResponse{}, coreerrors.Wrap("TALENT_DOCS_LIST_FAILED", "gagal memeriksa jumlah dokumen", http.StatusInternalServerError, err)
	}
	if len(existing) >= maxTalentDocCount {
		return dto.TalentDocumentResponse{}, coreerrors.New("VALIDATION_ERROR", "batas maksimal 20 dokumen tercapai; hapus dokumen lama terlebih dahulu", http.StatusUnprocessableEntity)
	}

	detectedMIME := http.DetectContentType(in.Content)
	// Strip optional parameters (e.g. "; charset=utf-8")
	if idx := strings.Index(detectedMIME, ";"); idx >= 0 {
		detectedMIME = strings.TrimSpace(detectedMIME[:idx])
	}
	ext, ok := allowedTalentDocMIME[detectedMIME]
	if !ok {
		return dto.TalentDocumentResponse{}, coreerrors.New("VALIDATION_ERROR", "format file harus PDF, JPG, PNG, atau WEBP", http.StatusUnprocessableEntity)
	}

	cleanName := strings.TrimSpace(filepath.Base(in.FileName))
	if cleanName == "" || cleanName == "." || cleanName == "/" {
		cleanName = string(docType) + ext
	}
	if len(cleanName) > 200 {
		cleanName = cleanName[:200]
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = cleanName
	}
	if len(title) > 150 {
		title = title[:150]
	}

	var rnd [16]byte
	_, _ = rand.Read(rnd[:])
	objectKey := fmt.Sprintf("private/talent-docs/%s/%s%s", userID, hex.EncodeToString(rnd[:]), ext)
	size := int64(len(in.Content))
	if err := s.docStorage.Put(ctx, objectKey, bytes.NewReader(in.Content), detectedMIME, size); err != nil {
		return dto.TalentDocumentResponse{}, coreerrors.Wrap("TALENT_DOC_UPLOAD_FAILED", "gagal mengunggah file dokumen", http.StatusInternalServerError, err)
	}

	saved, err := s.repo.CreateDocument(ctx, domain.Document{
		UserID:      userID,
		DocType:     docType,
		Title:       title,
		FileName:    cleanName,
		ContentType: detectedMIME,
		FileSize:    size,
		ObjectKey:   objectKey,
	})
	if err != nil {
		_ = s.docStorage.Delete(ctx, objectKey)
		return dto.TalentDocumentResponse{}, coreerrors.Wrap("TALENT_DOC_SAVE_FAILED", "gagal menyimpan metadata dokumen", http.StatusInternalServerError, err)
	}
	return toDocumentResponse(saved), nil
}

func (s *Service) DownloadMyDocument(ctx context.Context, userID, docID string) (io.ReadCloser, string, string, error) {
	if s.docStorage == nil {
		return nil, "", "", coreerrors.New("STORAGE_UNAVAILABLE", "penyimpanan dokumen belum dikonfigurasi", http.StatusServiceUnavailable)
	}
	doc, err := s.repo.FindDocumentByIDAndUser(ctx, docID, userID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, "", "", coreerrors.New("NOT_FOUND", "dokumen tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return nil, "", "", coreerrors.Wrap("TALENT_DOC_LOOKUP_FAILED", "gagal memuat dokumen", http.StatusInternalServerError, err)
	}
	rc, ct, err := s.docStorage.Open(ctx, doc.ObjectKey)
	if err != nil {
		return nil, "", "", coreerrors.Wrap("TALENT_DOC_READ_FAILED", "gagal membaca file dokumen", http.StatusInternalServerError, err)
	}
	if ct == "" {
		ct = doc.ContentType
	}
	return rc, ct, doc.FileName, nil
}

func (s *Service) DeleteMyDocument(ctx context.Context, userID, docID string) error {
	deleted, err := s.repo.DeleteDocument(ctx, docID, userID)
	if errors.Is(err, repository.ErrNotFound) {
		return coreerrors.New("NOT_FOUND", "dokumen tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return coreerrors.Wrap("TALENT_DOC_DELETE_FAILED", "gagal menghapus dokumen", http.StatusInternalServerError, err)
	}
	if s.docStorage != nil && deleted.ObjectKey != "" {
		_ = s.docStorage.Delete(ctx, deleted.ObjectKey)
	}
	return nil
}
