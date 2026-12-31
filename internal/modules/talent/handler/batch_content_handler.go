package handler

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/talent/dto"
	"zyad.cloud/internal/modules/talent/service"
)

const maxMaterialMultipartBytes int64 = 25 * 1024 * 1024 // PDF (20MB) + thumbnail (3MB) + form fields

func parseMaterialMultipart(c *gin.Context) (service.UpsertBatchMaterialInput, error) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxMaterialMultipartBytes)
	sortOrder, _ := strconv.Atoi(strings.TrimSpace(c.PostForm("sort_order")))
	isPublished := true
	if rawPub := strings.TrimSpace(c.PostForm("is_published")); rawPub != "" {
		isPublished = rawPub == "true" || rawPub == "1"
	}

	in := service.UpsertBatchMaterialInput{
		WeekLabel:       c.PostForm("week_label"),
		Phase:           c.PostForm("phase"),
		Title:           c.PostForm("title"),
		Description:     c.PostForm("description"),
		RoleScope:       c.PostForm("role_scope"),
		DurationLabel:   c.PostForm("duration_label"),
		VideoURL:        c.PostForm("video_url"),
		SortOrder:       sortOrder,
		IsPublished:     isPublished,
		RemovePDF:       c.PostForm("remove_pdf") == "true",
		RemoveThumbnail: c.PostForm("remove_thumbnail") == "true",
	}

	if pdfHeader, err := c.FormFile("pdf_file"); err == nil && pdfHeader != nil {
		f, openErr := pdfHeader.Open()
		if openErr != nil {
			return in, coreerrors.New("VALIDATION_ERROR", "gagal membaca file PDF", http.StatusUnprocessableEntity)
		}
		defer f.Close()
		data, readErr := io.ReadAll(io.LimitReader(f, 20*1024*1024+1))
		if readErr != nil {
			return in, coreerrors.New("VALIDATION_ERROR", "gagal membaca isi file PDF", http.StatusUnprocessableEntity)
		}
		in.PDFFileName = pdfHeader.Filename
		in.PDFContent = data
	}

	if thumbHeader, err := c.FormFile("thumbnail_file"); err == nil && thumbHeader != nil {
		f, openErr := thumbHeader.Open()
		if openErr != nil {
			return in, coreerrors.New("VALIDATION_ERROR", "gagal membaca file thumbnail", http.StatusUnprocessableEntity)
		}
		defer f.Close()
		data, readErr := io.ReadAll(io.LimitReader(f, 3*1024*1024+1))
		if readErr != nil {
			return in, coreerrors.New("VALIDATION_ERROR", "gagal membaca isi file thumbnail", http.StatusUnprocessableEntity)
		}
		in.ThumbnailFileName = thumbHeader.Filename
		in.ThumbnailContent = data
	}

	return in, nil
}

// --- Super Admin Batch Control Endpoints ---

func (h *Handler) GetAdminBatchControl(c *gin.Context) {
	user, _ := middleware.AuthenticatedUserFromContext(c)
	res, err := h.svc.GetAdminBatchControl(c.Request.Context(), user.ID, c.Param("id"))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "batch control center", res)
}

func (h *Handler) CreateAdminBatchMaterial(c *gin.Context) {
	user, _ := middleware.AuthenticatedUserFromContext(c)
	in, err := parseMaterialMultipart(c)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	res, err := h.svc.CreateBatchMaterial(c.Request.Context(), c.Param("id"), user.ID, in)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.Created(c, "materi kurikulum berhasil ditambahkan", res)
}

func (h *Handler) UpdateAdminBatchMaterial(c *gin.Context) {
	in, err := parseMaterialMultipart(c)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	res, err := h.svc.UpdateBatchMaterial(c.Request.Context(), c.Param("materialId"), in)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "materi kurikulum diperbarui", res)
}

func (h *Handler) DeleteAdminBatchMaterial(c *gin.Context) {
	if err := h.svc.DeleteBatchMaterial(c.Request.Context(), c.Param("materialId")); err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "materi kurikulum dihapus", gin.H{"deleted": true})
}

func (h *Handler) DownloadAdminMaterialPDF(c *gin.Context) {
	rc, ct, fileName, err := h.svc.OpenMaterialPDF(c.Request.Context(), c.Param("materialId"))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	defer rc.Close()
	safeName := strings.ReplaceAll(strings.ReplaceAll(fileName, `"`, ""), "\n", "")
	c.Header("Content-Type", ct)
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeName))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Status(http.StatusOK)
	_, _ = io.Copy(c.Writer, rc)
}

func (h *Handler) GetAdminMaterialThumbnail(c *gin.Context) {
	rc, ct, err := h.svc.OpenMaterialThumbnail(c.Request.Context(), c.Param("materialId"))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	defer rc.Close()
	c.Header("Content-Type", ct)
	c.Header("Cache-Control", "private, max-age=300")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Status(http.StatusOK)
	_, _ = io.Copy(c.Writer, rc)
}

func (h *Handler) CreateAdminBatchTask(c *gin.Context) {
	user, _ := middleware.AuthenticatedUserFromContext(c)
	var req dto.UpsertBatchTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	res, err := h.svc.CreateBatchTask(c.Request.Context(), c.Param("id"), user.ID, req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.Created(c, "tugas/proyek berhasil dibuat", res)
}

func (h *Handler) UpdateAdminBatchTask(c *gin.Context) {
	var req dto.UpsertBatchTaskRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	res, err := h.svc.UpdateBatchTask(c.Request.Context(), c.Param("taskId"), req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "tugas/proyek diperbarui", res)
}

func (h *Handler) DeleteAdminBatchTask(c *gin.Context) {
	if err := h.svc.DeleteBatchTask(c.Request.Context(), c.Param("taskId")); err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "tugas/proyek dihapus", gin.H{"deleted": true})
}

func (h *Handler) CreateAdminBatchAnnouncement(c *gin.Context) {
	user, _ := middleware.AuthenticatedUserFromContext(c)
	var req dto.UpsertBatchAnnouncementRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	res, err := h.svc.CreateBatchAnnouncement(c.Request.Context(), c.Param("id"), user.ID, req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.Created(c, "pengumuman berhasil dibuat", res)
}

func (h *Handler) UpdateAdminBatchAnnouncement(c *gin.Context) {
	var req dto.UpsertBatchAnnouncementRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	res, err := h.svc.UpdateBatchAnnouncement(c.Request.Context(), c.Param("announcementId"), req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "pengumuman diperbarui", res)
}

func (h *Handler) DeleteAdminBatchAnnouncement(c *gin.Context) {
	if err := h.svc.DeleteBatchAnnouncement(c.Request.Context(), c.Param("announcementId")); err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "pengumuman dihapus", gin.H{"deleted": true})
}

func (h *Handler) CreateAdminForumComment(c *gin.Context) {
	user, _ := middleware.AuthenticatedUserFromContext(c)
	var req dto.CreateForumCommentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	res, err := h.svc.CreateForumComment(c.Request.Context(), user.ID, c.Param("announcementId"), true, req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.Created(c, "balasan mentor ditambahkan", res)
}

func (h *Handler) DeleteAdminForumComment(c *gin.Context) {
	user, _ := middleware.AuthenticatedUserFromContext(c)
	if err := h.svc.DeleteForumComment(c.Request.Context(), user.ID, c.Param("commentId"), true); err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "komentar dihapus", gin.H{"deleted": true})
}

func (h *Handler) ToggleAdminAnnouncementLike(c *gin.Context) {
	user, _ := middleware.AuthenticatedUserFromContext(c)
	res, err := h.svc.ToggleAnnouncementLike(c.Request.Context(), user.ID, c.Param("announcementId"), true)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "status suka diperbarui", res)
}

func (h *Handler) ToggleAdminAnnouncementBookmark(c *gin.Context) {
	user, _ := middleware.AuthenticatedUserFromContext(c)
	res, err := h.svc.ToggleAnnouncementBookmark(c.Request.Context(), user.ID, c.Param("announcementId"), true)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "status simpanan diperbarui", res)
}

func (h *Handler) ToggleAdminCommentLike(c *gin.Context) {
	user, _ := middleware.AuthenticatedUserFromContext(c)
	res, err := h.svc.ToggleCommentLike(c.Request.Context(), user.ID, c.Param("commentId"), true)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "status suka komentar diperbarui", res)
}

func (h *Handler) CreateAdminBatchSchedule(c *gin.Context) {
	user, _ := middleware.AuthenticatedUserFromContext(c)
	var req dto.UpsertBatchScheduleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	res, err := h.svc.CreateBatchSchedule(c.Request.Context(), c.Param("id"), user.ID, req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.Created(c, "jadwal periode berhasil ditambahkan", res)
}

func (h *Handler) UpdateAdminBatchSchedule(c *gin.Context) {
	var req dto.UpsertBatchScheduleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	res, err := h.svc.UpdateBatchSchedule(c.Request.Context(), c.Param("scheduleId"), req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "jadwal periode diperbarui", res)
}

func (h *Handler) DeleteAdminBatchSchedule(c *gin.Context) {
	if err := h.svc.DeleteBatchSchedule(c.Request.Context(), c.Param("scheduleId")); err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "jadwal periode dihapus", gin.H{"deleted": true})
}

// --- Talent Self-Service Read & Download Endpoints ---

func (h *Handler) GetMyBatchContent(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	res, err := h.svc.GetMyBatchContent(c.Request.Context(), user.ID, c.Param("batchId"))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "konten batch bootcamp", res)
}

func (h *Handler) UpsertMyTaskSubmission(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	var req dto.UpsertMyTaskSubmissionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	res, err := h.svc.UpsertMyTaskSubmission(c.Request.Context(), user.ID, c.Param("taskId"), req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "pengumpulan tugas tersimpan", res)
}

func (h *Handler) CreateMyForumPost(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	var req dto.CreateTalentForumPostRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	res, err := h.svc.CreateMyForumPost(c.Request.Context(), user.ID, c.Param("batchId"), req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.Created(c, "kiriman forum dipublikasikan", res)
}

func (h *Handler) DeleteMyForumPost(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	if err := h.svc.DeleteMyForumPost(c.Request.Context(), user.ID, c.Param("postId")); err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "kiriman dihapus", gin.H{"deleted": true})
}

func (h *Handler) CreateMyForumComment(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	var req dto.CreateForumCommentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity))
		return
	}
	res, err := h.svc.CreateForumComment(c.Request.Context(), user.ID, c.Param("postId"), false, req)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.Created(c, "komentar ditambahkan", res)
}

func (h *Handler) DeleteMyForumComment(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	if err := h.svc.DeleteForumComment(c.Request.Context(), user.ID, c.Param("commentId"), false); err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "komentar dihapus", gin.H{"deleted": true})
}

func (h *Handler) ToggleMyForumPostLike(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	res, err := h.svc.ToggleAnnouncementLike(c.Request.Context(), user.ID, c.Param("postId"), false)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "status suka diperbarui", res)
}

func (h *Handler) ToggleMyForumPostBookmark(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	res, err := h.svc.ToggleAnnouncementBookmark(c.Request.Context(), user.ID, c.Param("postId"), false)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "status simpanan diperbarui", res)
}

func (h *Handler) ToggleMyForumCommentLike(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	res, err := h.svc.ToggleCommentLike(c.Request.Context(), user.ID, c.Param("commentId"), false)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "status suka komentar diperbarui", res)
}

func (h *Handler) DownloadMyMaterialPDF(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	rc, ct, fileName, err := h.svc.OpenMyMaterialPDF(c.Request.Context(), user.ID, c.Param("materialId"))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	defer rc.Close()
	safeName := strings.ReplaceAll(strings.ReplaceAll(fileName, `"`, ""), "\n", "")
	c.Header("Content-Type", ct)
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeName))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Status(http.StatusOK)
	_, _ = io.Copy(c.Writer, rc)
}

func (h *Handler) GetMyMaterialThumbnail(c *gin.Context) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authentication required", http.StatusUnauthorized))
		return
	}
	rc, ct, err := h.svc.OpenMyMaterialThumbnail(c.Request.Context(), user.ID, c.Param("materialId"))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	defer rc.Close()
	c.Header("Content-Type", ct)
	c.Header("Cache-Control", "private, max-age=300")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Status(http.StatusOK)
	_, _ = io.Copy(c.Writer, rc)
}
