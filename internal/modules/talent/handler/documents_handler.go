package handler

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/talent/service"
)

const maxMultipartUploadBytes int64 = 5*1024*1024 + 4096

func (h *Handler) ListMyDocuments(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	docs, err := h.svc.ListMyDocuments(c.Request.Context(), user.ID)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "talent documents", docs)
}

func (h *Handler) UploadMyDocument(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxMultipartUploadBytes)
	fileHeader, err := c.FormFile("file")
	if err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", "pilih file dokumen (maksimal 5 MB, format PDF/JPG/PNG/WEBP)", http.StatusUnprocessableEntity))
		return
	}
	f, err := fileHeader.Open()
	if err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", "gagal membaca file yang diunggah", http.StatusUnprocessableEntity))
		return
	}
	defer f.Close()

	content, err := io.ReadAll(io.LimitReader(f, 5*1024*1024+1))
	if err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", "gagal membaca isi file", http.StatusUnprocessableEntity))
		return
	}

	doc, err := h.svc.UploadMyDocument(c.Request.Context(), user.ID, service.UploadDocumentInput{
		DocType:  c.PostForm("doc_type"),
		Title:    c.PostForm("title"),
		FileName: fileHeader.Filename,
		Content:  content,
	})
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.Created(c, "dokumen berhasil diunggah", doc)
}

func (h *Handler) DownloadMyDocument(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	rc, contentType, fileName, err := h.svc.DownloadMyDocument(c.Request.Context(), user.ID, c.Param("id"))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	defer rc.Close()

	safeName := strings.ReplaceAll(strings.ReplaceAll(fileName, `"`, ""), "\n", "")
	c.Header("Content-Type", contentType)
	c.Header("Content-Disposition", fmt.Sprintf(`inline; filename="%s"`, safeName))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Status(http.StatusOK)
	_, _ = io.Copy(c.Writer, rc)
}

func (h *Handler) DeleteMyDocument(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	if err := h.svc.DeleteMyDocument(c.Request.Context(), user.ID, c.Param("id")); err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "dokumen berhasil dihapus", gin.H{"deleted": true})
}
