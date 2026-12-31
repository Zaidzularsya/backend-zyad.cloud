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
	"net/url"
	"path/filepath"
	"strings"
	"time"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/modules/talent/domain"
	"zyad.cloud/internal/modules/talent/dto"
	"zyad.cloud/internal/modules/talent/repository"
)

const (
	maxMaterialPDFBytes       int64 = 20 * 1024 * 1024 // 20 MB PDF
	maxMaterialThumbnailBytes int64 = 3 * 1024 * 1024  // 3 MB thumbnail
)

var allowedThumbnailMIME = map[string]string{
	"image/jpeg": ".jpg",
	"image/png":  ".png",
	"image/webp": ".webp",
}

type UpsertBatchMaterialInput struct {
	WeekLabel         string
	Phase             string
	Title             string
	Description       string
	RoleScope         string
	DurationLabel     string
	VideoURL          string
	SortOrder         int
	IsPublished       bool
	PDFFileName       string
	PDFContent        []byte
	ThumbnailFileName string
	ThumbnailContent  []byte
	RemovePDF         bool
	RemoveThumbnail   bool
}

func toMaterialResponse(m domain.BatchMaterial) dto.BatchMaterialResponse {
	return dto.BatchMaterialResponse{
		ID:            m.ID,
		BatchID:       m.BatchID,
		WeekLabel:     m.WeekLabel,
		Phase:         string(m.Phase),
		Title:         m.Title,
		Description:   m.Description,
		RoleScope:     string(m.RoleScope),
		DurationLabel: m.DurationLabel,
		VideoURL:      m.VideoURL,
		HasPDF:        m.PDFObjectKey != "",
		PDFFileName:   m.PDFFileName,
		PDFFileSize:   m.PDFFileSize,
		HasThumbnail:  m.ThumbnailObjectKey != "",
		SortOrder:     m.SortOrder,
		IsPublished:   m.IsPublished,
		CreatedAt:     m.CreatedAt,
		UpdatedAt:     m.UpdatedAt,
	}
}

func toTaskResponse(t domain.BatchTask) dto.BatchTaskResponse {
	qs := t.Questions
	if qs == nil {
		qs = make([]domain.QuestionnaireQuestion, 0)
	}
	return dto.BatchTaskResponse{
		ID:            t.ID,
		BatchID:       t.BatchID,
		Kind:          string(t.Kind),
		StageLabel:    t.StageLabel,
		Phase:         string(t.Phase),
		Title:         t.Title,
		Description:   t.Description,
		RoleScope:     string(t.RoleScope),
		Deliverable:   t.Deliverable,
		QACriteria:    t.QACriteria,
		Questions:     qs,
		Config:        t.Config,
		WeightPercent: t.WeightPercent,
		DueAt:         t.DueAt,
		SortOrder:     t.SortOrder,
		IsPublished:   t.IsPublished,
		CreatedAt:     t.CreatedAt,
		UpdatedAt:     t.UpdatedAt,
	}
}

func toAnnouncementCommentResponse(c domain.BatchAnnouncementComment) dto.BatchAnnouncementCommentResponse {
	return dto.BatchAnnouncementCommentResponse{
		ID:             c.ID,
		AnnouncementID: c.AnnouncementID,
		BatchID:        c.BatchID,
		UserID:         c.UserID,
		AuthorName:     c.AuthorName,
		AuthorRole:     c.AuthorRole,
		IsMentor:       c.IsMentor,
		Body:           c.Body,
		LikesCount:     c.LikesCount,
		LikedByMe:      c.LikedByMe,
		CreatedAt:      c.CreatedAt,
		UpdatedAt:      c.UpdatedAt,
	}
}

func toAnnouncementResponse(a domain.BatchAnnouncement) dto.BatchAnnouncementResponse {
	tags := a.Tags
	if tags == nil {
		tags = make([]string, 0)
	}
	cat := string(a.Category)
	if cat == "" {
		cat = string(domain.ForumCategoryPengumuman)
	}
	authorName := strings.TrimSpace(a.AuthorName)
	if authorName == "" {
		authorName = "Tim Mentor Zyad Talent"
	}
	authorRole := strings.TrimSpace(a.AuthorRole)
	if authorRole == "" && a.IsMentor {
		authorRole = "Super Admin & Mentor"
	}
	comments := make([]dto.BatchAnnouncementCommentResponse, 0, len(a.Comments))
	for _, cm := range a.Comments {
		comments = append(comments, toAnnouncementCommentResponse(cm))
	}
	return dto.BatchAnnouncementResponse{
		ID:             a.ID,
		BatchID:        a.BatchID,
		Category:       cat,
		AuthorName:     authorName,
		AuthorRole:     authorRole,
		IsMentor:       a.IsMentor,
		Title:          a.Title,
		Body:           a.Body,
		CodeSnippet:    a.CodeSnippet,
		CodeLang:       a.CodeLang,
		Tags:           tags,
		IsPinned:       a.IsPinned,
		IsPublished:    a.IsPublished,
		LikesCount:     a.LikesCount,
		LikedByMe:      a.LikedByMe,
		BookmarkedByMe: a.BookmarkedByMe,
		Comments:       comments,
		CreatedBy:      a.CreatedBy,
		CreatedAt:      a.CreatedAt,
		UpdatedAt:      a.UpdatedAt,
	}
}

func normalizeForumTags(raw []string, fallback string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		t := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(item, "#")))
		if len(t) < 2 || len(t) > 40 {
			continue
		}
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
		if len(out) >= 6 {
			break
		}
	}
	if len(out) == 0 && fallback != "" {
		out = append(out, fallback)
	}
	return out
}

func toScheduleResponse(sc domain.BatchSchedule) dto.BatchScheduleResponse {
	return dto.BatchScheduleResponse{
		ID:          sc.ID,
		BatchID:     sc.BatchID,
		PhaseKind:   string(sc.PhaseKind),
		CustomLabel: sc.CustomLabel,
		Title:       sc.Title,
		Description: sc.Description,
		StartsAt:    sc.StartsAt,
		EndsAt:      sc.EndsAt,
		SortOrder:   sc.SortOrder,
		IsPublished: sc.IsPublished,
		CreatedAt:   sc.CreatedAt,
		UpdatedAt:   sc.UpdatedAt,
	}
}

func toTaskSubmissionResponse(s domain.TaskSubmission) dto.TaskSubmissionResponse {
	answers := s.Answers
	if answers == nil {
		answers = make([]string, 0)
	}
	checks := s.QAChecks
	if checks == nil {
		checks = make([]bool, 0)
	}
	return dto.TaskSubmissionResponse{
		ID:             s.ID,
		TaskID:         s.TaskID,
		BatchID:        s.BatchID,
		Status:         string(s.Status),
		SubmissionURL:  s.SubmissionURL,
		DemoURL:        s.DemoURL,
		Notes:          s.Notes,
		Answers:        answers,
		AnswerMap:      s.AnswerMap,
		QuestionScores: s.QuestionScores,
		QAChecks:       checks,
		Score:          s.Score,
		MentorFeedback: s.MentorFeedback,
		SubmittedAt:    s.SubmittedAt,
		GradedAt:       s.GradedAt,
		CreatedAt:      s.CreatedAt,
		UpdatedAt:      s.UpdatedAt,
	}
}

func normalizeOptionalHTTPURL(raw, fieldLabel string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", coreerrors.New("VALIDATION_ERROR", fieldLabel+" harus berupa URL https:// atau http:// yang valid", http.StatusUnprocessableEntity)
	}
	return v, nil
}

func randomHex16() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Service) GetAdminBatchControl(ctx context.Context, actorUserID, batchID string) (dto.AdminBatchControlResponse, error) {
	batches, err := s.repo.ListBatches(ctx)
	if err != nil {
		return dto.AdminBatchControlResponse{}, coreerrors.Wrap("TALENT_BATCH_LOOKUP_FAILED", "gagal memuat batch", http.StatusInternalServerError, err)
	}
	var found *domain.Batch
	for i := range batches {
		if batches[i].ID == batchID {
			found = &batches[i]
			break
		}
	}
	if found == nil {
		return dto.AdminBatchControlResponse{}, coreerrors.New("TALENT_BATCH_NOT_FOUND", "batch tidak ditemukan", http.StatusNotFound)
	}

	materials, err := s.repo.ListBatchMaterials(ctx, batchID, false)
	if err != nil {
		return dto.AdminBatchControlResponse{}, coreerrors.Wrap("TALENT_MATERIALS_FAILED", "gagal memuat materi batch", http.StatusInternalServerError, err)
	}
	tasks, err := s.repo.ListBatchTasks(ctx, batchID, false)
	if err != nil {
		return dto.AdminBatchControlResponse{}, coreerrors.Wrap("TALENT_TASKS_FAILED", "gagal memuat tugas batch", http.StatusInternalServerError, err)
	}
	announcements, err := s.repo.ListBatchAnnouncements(ctx, batchID, false, actorUserID)
	if err != nil {
		return dto.AdminBatchControlResponse{}, coreerrors.Wrap("TALENT_ANNOUNCEMENTS_FAILED", "gagal memuat pengumuman batch", http.StatusInternalServerError, err)
	}
	schedules, err := s.repo.ListBatchSchedules(ctx, batchID, false)
	if err != nil {
		return dto.AdminBatchControlResponse{}, coreerrors.Wrap("TALENT_SCHEDULES_FAILED", "gagal memuat jadwal batch", http.StatusInternalServerError, err)
	}

	res := dto.AdminBatchControlResponse{
		Batch:         toAdminBatch(*found, s.now().UTC()),
		Materials:     make([]dto.BatchMaterialResponse, 0, len(materials)),
		Tasks:         make([]dto.BatchTaskResponse, 0, len(tasks)),
		Announcements: make([]dto.BatchAnnouncementResponse, 0, len(announcements)),
		Schedules:     make([]dto.BatchScheduleResponse, 0, len(schedules)),
	}
	for _, m := range materials {
		res.Materials = append(res.Materials, toMaterialResponse(m))
	}
	progress, err := s.repo.ListTaskProgress(ctx, batchID)
	if err != nil {
		return dto.AdminBatchControlResponse{}, coreerrors.Wrap("TALENT_TASK_PROGRESS_FAILED", "gagal memuat progres pengumpulan", http.StatusInternalServerError, err)
	}
	res.TaskProgress = make([]dto.TaskProgressResponse, 0, len(progress))
	for _, p := range progress {
		res.TaskProgress = append(res.TaskProgress, dto.TaskProgressResponse{
			TaskID: p.TaskID, Target: p.Target, Draft: p.Draft,
			Submitted: p.Submitted, RevisionRequested: p.Revision, Graded: p.Graded,
		})
	}
	for _, t := range tasks {
		res.Tasks = append(res.Tasks, toTaskResponse(t))
	}
	for _, a := range announcements {
		res.Announcements = append(res.Announcements, toAnnouncementResponse(a))
	}
	for _, sc := range schedules {
		res.Schedules = append(res.Schedules, toScheduleResponse(sc))
	}
	return res, nil
}

// participantAccess returns what the participant's status opens in this batch.
func (s *Service) participantAccess(ctx context.Context, userID, batchID string) (domain.ParticipantAccess, error) {
	app, err := s.repo.FindApplicationByUserAndBatch(ctx, userID, batchID)
	if errors.Is(err, repository.ErrNotFound) {
		return domain.ParticipantAccess{}, coreerrors.New("TALENT_NOT_ENROLLED", "daftar pada batch ini terlebih dahulu untuk membuka isinya", http.StatusForbidden)
	}
	if err != nil {
		return domain.ParticipantAccess{}, coreerrors.Wrap("TALENT_APP_LOOKUP_FAILED", "gagal memeriksa keanggotaan batch", http.StatusInternalServerError, err)
	}
	return app.Status.Access(), nil
}

// parseProgramPhase falls back when an older client does not send the phase.
func parseProgramPhase(raw string, fallback domain.ProgramPhase) (domain.ProgramPhase, error) {
	p := domain.ProgramPhase(strings.TrimSpace(raw))
	if p == "" {
		return fallback, nil
	}
	if !p.Valid() {
		return "", coreerrors.New("VALIDATION_ERROR", "bagian program harus selection, class, atau project", http.StatusUnprocessableEntity)
	}
	return p, nil
}

func (s *Service) GetMyBatchContent(ctx context.Context, userID, batchID string) (dto.BatchContentBundleResponse, error) {
	batch, err := s.repo.FindBatchByID(ctx, batchID)
	if errors.Is(err, repository.ErrNotFound) {
		return dto.BatchContentBundleResponse{}, coreerrors.New("TALENT_BATCH_NOT_FOUND", "batch tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.BatchContentBundleResponse{}, coreerrors.Wrap("TALENT_BATCH_LOOKUP_FAILED", "gagal memuat batch", http.StatusInternalServerError, err)
	}

	access, err := s.participantAccess(ctx, userID, batchID)
	if err != nil {
		return dto.BatchContentBundleResponse{}, err
	}

	materials, err := s.repo.ListBatchMaterials(ctx, batchID, true)
	if err != nil {
		return dto.BatchContentBundleResponse{}, coreerrors.Wrap("TALENT_MATERIALS_FAILED", "gagal memuat materi", http.StatusInternalServerError, err)
	}
	tasks, err := s.repo.ListBatchTasks(ctx, batchID, true)
	if err != nil {
		return dto.BatchContentBundleResponse{}, coreerrors.Wrap("TALENT_TASKS_FAILED", "gagal memuat tugas", http.StatusInternalServerError, err)
	}
	announcements, err := s.repo.ListBatchAnnouncements(ctx, batchID, true, userID)
	if err != nil {
		return dto.BatchContentBundleResponse{}, coreerrors.Wrap("TALENT_ANNOUNCEMENTS_FAILED", "gagal memuat pengumuman", http.StatusInternalServerError, err)
	}
	schedules, err := s.repo.ListBatchSchedules(ctx, batchID, true)
	if err != nil {
		return dto.BatchContentBundleResponse{}, coreerrors.Wrap("TALENT_SCHEDULES_FAILED", "gagal memuat jadwal", http.StatusInternalServerError, err)
	}
	submissions, err := s.repo.ListTaskSubmissionsByBatchAndUser(ctx, batchID, userID)
	if err != nil {
		return dto.BatchContentBundleResponse{}, coreerrors.Wrap("TALENT_SUBMISSIONS_FAILED", "gagal memuat status pengumpulan tugas", http.StatusInternalServerError, err)
	}

	res := dto.BatchContentBundleResponse{
		Batch:         toPublicBatch(batch, s.now().UTC()),
		Materials:     make([]dto.BatchMaterialResponse, 0, len(materials)),
		Tasks:         make([]dto.BatchTaskResponse, 0, len(tasks)),
		Announcements: make([]dto.BatchAnnouncementResponse, 0, len(announcements)),
		Schedules:     make([]dto.BatchScheduleResponse, 0, len(schedules)),
		Submissions:   make([]dto.TaskSubmissionResponse, 0, len(submissions)),
	}
	// Work somebody already handed in stays readable, whatever their status is now.
	submitted := make(map[string]bool, len(submissions))
	for _, sub := range submissions {
		submitted[sub.TaskID] = true
	}
	for _, m := range materials {
		if access.CanOpenMaterial(m.Phase) {
			res.Materials = append(res.Materials, toMaterialResponse(m))
		}
	}
	for _, t := range tasks {
		if access.CanOpenTask(t.Phase) || submitted[t.ID] {
			res.Tasks = append(res.Tasks, toTalentTaskResponse(t))
		}
	}
	for _, a := range announcements {
		if access.Forum == domain.ForumOfficialOnly {
			if a.Category != domain.ForumCategoryPengumuman {
				continue
			}
			a.Comments = nil
		}
		res.Announcements = append(res.Announcements, toAnnouncementResponse(a))
	}
	for _, sc := range schedules {
		res.Schedules = append(res.Schedules, toScheduleResponse(sc))
	}
	for _, sub := range submissions {
		res.Submissions = append(res.Submissions, toTalentSubmissionResponse(sub))
	}
	return res, nil
}

func (s *Service) storeMaterialFiles(ctx context.Context, batchID string, in UpsertBatchMaterialInput, target *domain.BatchMaterial) ([]string, error) {
	var uploadedKeys []string

	if len(in.PDFContent) > 0 {
		if s.docStorage == nil {
			return nil, coreerrors.New("STORAGE_UNAVAILABLE", "penyimpanan file belum dikonfigurasi", http.StatusServiceUnavailable)
		}
		if int64(len(in.PDFContent)) > maxMaterialPDFBytes {
			return nil, coreerrors.New("VALIDATION_ERROR", "ukuran file PDF materi maksimal 20 MB", http.StatusRequestEntityTooLarge)
		}
		mime := http.DetectContentType(in.PDFContent)
		if !strings.HasPrefix(mime, "application/pdf") {
			return nil, coreerrors.New("VALIDATION_ERROR", "file materi harus berformat PDF", http.StatusUnprocessableEntity)
		}
		key := fmt.Sprintf("private/talent-materials/%s/%s.pdf", batchID, randomHex16())
		if err := s.docStorage.Put(ctx, key, bytes.NewReader(in.PDFContent), "application/pdf", int64(len(in.PDFContent))); err != nil {
			return nil, coreerrors.Wrap("MATERIAL_PDF_UPLOAD_FAILED", "gagal mengunggah file PDF", http.StatusInternalServerError, err)
		}
		uploadedKeys = append(uploadedKeys, key)
		cleanName := strings.TrimSpace(filepath.Base(in.PDFFileName))
		if cleanName == "" || cleanName == "." || cleanName == "/" {
			cleanName = "materi.pdf"
		}
		target.PDFFileName = cleanName
		target.PDFObjectKey = key
		target.PDFFileSize = int64(len(in.PDFContent))
	} else if in.RemovePDF {
		target.PDFFileName = ""
		target.PDFObjectKey = ""
		target.PDFFileSize = 0
	}

	if len(in.ThumbnailContent) > 0 {
		if s.docStorage == nil {
			return uploadedKeys, coreerrors.New("STORAGE_UNAVAILABLE", "penyimpanan file belum dikonfigurasi", http.StatusServiceUnavailable)
		}
		if int64(len(in.ThumbnailContent)) > maxMaterialThumbnailBytes {
			return uploadedKeys, coreerrors.New("VALIDATION_ERROR", "ukuran thumbnail maksimal 3 MB", http.StatusRequestEntityTooLarge)
		}
		mime := http.DetectContentType(in.ThumbnailContent)
		if idx := strings.Index(mime, ";"); idx >= 0 {
			mime = strings.TrimSpace(mime[:idx])
		}
		ext, ok := allowedThumbnailMIME[mime]
		if !ok {
			return uploadedKeys, coreerrors.New("VALIDATION_ERROR", "thumbnail harus berformat JPG, PNG, atau WEBP", http.StatusUnprocessableEntity)
		}
		key := fmt.Sprintf("private/talent-materials/%s/thumb-%s%s", batchID, randomHex16(), ext)
		if err := s.docStorage.Put(ctx, key, bytes.NewReader(in.ThumbnailContent), mime, int64(len(in.ThumbnailContent))); err != nil {
			return uploadedKeys, coreerrors.Wrap("MATERIAL_THUMB_UPLOAD_FAILED", "gagal mengunggah thumbnail", http.StatusInternalServerError, err)
		}
		uploadedKeys = append(uploadedKeys, key)
		target.ThumbnailObjectKey = key
		target.ThumbnailContentType = mime
	} else if in.RemoveThumbnail {
		target.ThumbnailObjectKey = ""
		target.ThumbnailContentType = ""
	}

	return uploadedKeys, nil
}

func (s *Service) CreateBatchMaterial(ctx context.Context, batchID, actorUserID string, in UpsertBatchMaterialInput) (dto.BatchMaterialResponse, error) {
	if _, err := s.repo.FindBatchByID(ctx, batchID); errors.Is(err, repository.ErrNotFound) {
		return dto.BatchMaterialResponse{}, coreerrors.New("TALENT_BATCH_NOT_FOUND", "batch tidak ditemukan", http.StatusNotFound)
	} else if err != nil {
		return dto.BatchMaterialResponse{}, coreerrors.Wrap("TALENT_BATCH_LOOKUP_FAILED", "gagal memuat batch", http.StatusInternalServerError, err)
	}

	title := strings.TrimSpace(in.Title)
	if title == "" {
		return dto.BatchMaterialResponse{}, coreerrors.New("VALIDATION_ERROR", "judul materi wajib diisi", http.StatusUnprocessableEntity)
	}
	role := domain.BatchRoleScope(strings.TrimSpace(in.RoleScope))
	if role == "" {
		role = domain.RoleScopeAll
	}
	if !role.Valid() {
		return dto.BatchMaterialResponse{}, coreerrors.New("VALIDATION_ERROR", "target peran materi tidak valid", http.StatusUnprocessableEntity)
	}
	videoURL, err := normalizeOptionalHTTPURL(in.VideoURL, "tautan video")
	if err != nil {
		return dto.BatchMaterialResponse{}, err
	}
	phase, err := parseProgramPhase(in.Phase, domain.PhaseClass)
	if err != nil {
		return dto.BatchMaterialResponse{}, err
	}

	var createdBy *string
	if actor := strings.TrimSpace(actorUserID); actor != "" {
		createdBy = &actor
	}
	item := domain.BatchMaterial{
		BatchID:       batchID,
		WeekLabel:     strings.TrimSpace(in.WeekLabel),
		Phase:         phase,
		Title:         title,
		Description:   strings.TrimSpace(in.Description),
		RoleScope:     role,
		DurationLabel: strings.TrimSpace(in.DurationLabel),
		VideoURL:      videoURL,
		SortOrder:     in.SortOrder,
		IsPublished:   in.IsPublished,
		CreatedBy:     createdBy,
	}

	uploadedKeys, err := s.storeMaterialFiles(ctx, batchID, in, &item)
	if err != nil {
		for _, k := range uploadedKeys {
			_ = s.docStorage.Delete(ctx, k)
		}
		return dto.BatchMaterialResponse{}, err
	}

	saved, err := s.repo.CreateBatchMaterial(ctx, item)
	if err != nil {
		for _, k := range uploadedKeys {
			_ = s.docStorage.Delete(ctx, k)
		}
		return dto.BatchMaterialResponse{}, coreerrors.Wrap("MATERIAL_CREATE_FAILED", "gagal menyimpan materi", http.StatusInternalServerError, err)
	}
	return toMaterialResponse(saved), nil
}

func (s *Service) UpdateBatchMaterial(ctx context.Context, materialID string, in UpsertBatchMaterialInput) (dto.BatchMaterialResponse, error) {
	current, err := s.repo.FindBatchMaterialByID(ctx, materialID)
	if errors.Is(err, repository.ErrNotFound) {
		return dto.BatchMaterialResponse{}, coreerrors.New("NOT_FOUND", "materi tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.BatchMaterialResponse{}, coreerrors.Wrap("MATERIAL_LOOKUP_FAILED", "gagal memuat materi", http.StatusInternalServerError, err)
	}

	title := strings.TrimSpace(in.Title)
	if title == "" {
		return dto.BatchMaterialResponse{}, coreerrors.New("VALIDATION_ERROR", "judul materi wajib diisi", http.StatusUnprocessableEntity)
	}
	role := domain.BatchRoleScope(strings.TrimSpace(in.RoleScope))
	if role == "" {
		role = current.RoleScope
	}
	if !role.Valid() {
		return dto.BatchMaterialResponse{}, coreerrors.New("VALIDATION_ERROR", "target peran materi tidak valid", http.StatusUnprocessableEntity)
	}
	videoURL, err := normalizeOptionalHTTPURL(in.VideoURL, "tautan video")
	if err != nil {
		return dto.BatchMaterialResponse{}, err
	}
	phase, err := parseProgramPhase(in.Phase, current.Phase)
	if err != nil {
		return dto.BatchMaterialResponse{}, err
	}

	oldPDFKey := current.PDFObjectKey
	oldThumbKey := current.ThumbnailObjectKey

	current.WeekLabel = strings.TrimSpace(in.WeekLabel)
	current.Phase = phase
	current.Title = title
	current.Description = strings.TrimSpace(in.Description)
	current.RoleScope = role
	current.DurationLabel = strings.TrimSpace(in.DurationLabel)
	current.VideoURL = videoURL
	current.SortOrder = in.SortOrder
	current.IsPublished = in.IsPublished

	uploadedKeys, err := s.storeMaterialFiles(ctx, current.BatchID, in, &current)
	if err != nil {
		for _, k := range uploadedKeys {
			_ = s.docStorage.Delete(ctx, k)
		}
		return dto.BatchMaterialResponse{}, err
	}

	saved, err := s.repo.UpdateBatchMaterial(ctx, current)
	if err != nil {
		for _, k := range uploadedKeys {
			_ = s.docStorage.Delete(ctx, k)
		}
		return dto.BatchMaterialResponse{}, coreerrors.Wrap("MATERIAL_UPDATE_FAILED", "gagal memperbarui materi", http.StatusInternalServerError, err)
	}

	if s.docStorage != nil {
		if oldPDFKey != "" && oldPDFKey != saved.PDFObjectKey {
			_ = s.docStorage.Delete(ctx, oldPDFKey)
		}
		if oldThumbKey != "" && oldThumbKey != saved.ThumbnailObjectKey {
			_ = s.docStorage.Delete(ctx, oldThumbKey)
		}
	}
	return toMaterialResponse(saved), nil
}

func (s *Service) DeleteBatchMaterial(ctx context.Context, materialID string) error {
	deleted, err := s.repo.DeleteBatchMaterial(ctx, materialID)
	if errors.Is(err, repository.ErrNotFound) {
		return coreerrors.New("NOT_FOUND", "materi tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return coreerrors.Wrap("MATERIAL_DELETE_FAILED", "gagal menghapus materi", http.StatusInternalServerError, err)
	}
	if s.docStorage != nil {
		if deleted.PDFObjectKey != "" {
			_ = s.docStorage.Delete(ctx, deleted.PDFObjectKey)
		}
		if deleted.ThumbnailObjectKey != "" {
			_ = s.docStorage.Delete(ctx, deleted.ThumbnailObjectKey)
		}
	}
	return nil
}

func (s *Service) findMaterial(ctx context.Context, materialID string) (domain.BatchMaterial, error) {
	m, err := s.repo.FindBatchMaterialByID(ctx, materialID)
	if errors.Is(err, repository.ErrNotFound) {
		return domain.BatchMaterial{}, coreerrors.New("NOT_FOUND", "materi tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return domain.BatchMaterial{}, coreerrors.Wrap("MATERIAL_LOOKUP_FAILED", "gagal memuat materi", http.StatusInternalServerError, err)
	}
	return m, nil
}

func (s *Service) findMyMaterial(ctx context.Context, userID, materialID string) (domain.BatchMaterial, error) {
	m, err := s.findMaterial(ctx, materialID)
	if err != nil {
		return domain.BatchMaterial{}, err
	}
	if !m.IsPublished {
		return domain.BatchMaterial{}, coreerrors.New("NOT_FOUND", "materi tidak ditemukan", http.StatusNotFound)
	}
	access, err := s.participantAccess(ctx, userID, m.BatchID)
	if err != nil {
		return domain.BatchMaterial{}, err
	}
	if !access.CanOpenMaterial(m.Phase) {
		return domain.BatchMaterial{}, coreerrors.New("TALENT_STATUS_NO_ACCESS", "materi ini belum terbuka untuk status Anda di batch ini", http.StatusForbidden)
	}
	return m, nil
}

// OpenMaterialPDF serves the admin console, drafts included.
func (s *Service) OpenMaterialPDF(ctx context.Context, materialID string) (io.ReadCloser, string, string, error) {
	m, err := s.findMaterial(ctx, materialID)
	if err != nil {
		return nil, "", "", err
	}
	return s.openMaterialPDF(ctx, m)
}

// OpenMyMaterialPDF serves talents: published material their status opens.
func (s *Service) OpenMyMaterialPDF(ctx context.Context, userID, materialID string) (io.ReadCloser, string, string, error) {
	m, err := s.findMyMaterial(ctx, userID, materialID)
	if err != nil {
		return nil, "", "", err
	}
	return s.openMaterialPDF(ctx, m)
}

func (s *Service) openMaterialPDF(ctx context.Context, m domain.BatchMaterial) (io.ReadCloser, string, string, error) {
	if s.docStorage == nil {
		return nil, "", "", coreerrors.New("STORAGE_UNAVAILABLE", "penyimpanan file belum dikonfigurasi", http.StatusServiceUnavailable)
	}
	if m.PDFObjectKey == "" {
		return nil, "", "", coreerrors.New("NOT_FOUND", "file PDF materi tidak ditemukan", http.StatusNotFound)
	}
	rc, ct, err := s.docStorage.Open(ctx, m.PDFObjectKey)
	if err != nil {
		return nil, "", "", coreerrors.Wrap("MATERIAL_READ_FAILED", "gagal membaca file PDF", http.StatusInternalServerError, err)
	}
	if ct == "" {
		ct = "application/pdf"
	}
	return rc, ct, m.PDFFileName, nil
}

// OpenMaterialThumbnail serves the admin console, drafts included.
func (s *Service) OpenMaterialThumbnail(ctx context.Context, materialID string) (io.ReadCloser, string, error) {
	m, err := s.findMaterial(ctx, materialID)
	if err != nil {
		return nil, "", err
	}
	return s.openMaterialThumbnail(ctx, m)
}

// OpenMyMaterialThumbnail serves talents: published material their status opens.
func (s *Service) OpenMyMaterialThumbnail(ctx context.Context, userID, materialID string) (io.ReadCloser, string, error) {
	m, err := s.findMyMaterial(ctx, userID, materialID)
	if err != nil {
		return nil, "", err
	}
	return s.openMaterialThumbnail(ctx, m)
}

func (s *Service) openMaterialThumbnail(ctx context.Context, m domain.BatchMaterial) (io.ReadCloser, string, error) {
	if s.docStorage == nil {
		return nil, "", coreerrors.New("STORAGE_UNAVAILABLE", "penyimpanan file belum dikonfigurasi", http.StatusServiceUnavailable)
	}
	if m.ThumbnailObjectKey == "" {
		return nil, "", coreerrors.New("NOT_FOUND", "thumbnail materi tidak ditemukan", http.StatusNotFound)
	}
	rc, ct, err := s.docStorage.Open(ctx, m.ThumbnailObjectKey)
	if err != nil {
		return nil, "", coreerrors.Wrap("MATERIAL_THUMB_READ_FAILED", "gagal membaca thumbnail", http.StatusInternalServerError, err)
	}
	if ct == "" {
		ct = m.ThumbnailContentType
	}
	return rc, ct, nil
}

// --- Batch Tasks ---

func (s *Service) CreateBatchTask(ctx context.Context, batchID, actorUserID string, req dto.UpsertBatchTaskRequest) (dto.BatchTaskResponse, error) {
	if _, err := s.repo.FindBatchByID(ctx, batchID); errors.Is(err, repository.ErrNotFound) {
		return dto.BatchTaskResponse{}, coreerrors.New("TALENT_BATCH_NOT_FOUND", "batch tidak ditemukan", http.StatusNotFound)
	} else if err != nil {
		return dto.BatchTaskResponse{}, coreerrors.Wrap("TALENT_BATCH_LOOKUP_FAILED", "gagal memuat batch", http.StatusInternalServerError, err)
	}

	kind := domain.BatchTaskKind(strings.TrimSpace(req.Kind))
	if !kind.Valid() {
		return dto.BatchTaskResponse{}, coreerrors.New("VALIDATION_ERROR", "tipe harus assignment, questionnaire, atau project_requirement", http.StatusUnprocessableEntity)
	}
	role := domain.BatchRoleScope(strings.TrimSpace(req.RoleScope))
	if role == "" {
		role = domain.RoleScopeAll
	}
	if !role.Valid() {
		return dto.BatchTaskResponse{}, coreerrors.New("VALIDATION_ERROR", "target peran tidak valid", http.StatusUnprocessableEntity)
	}
	isPub := true
	if req.IsPublished != nil {
		isPub = *req.IsPublished
	}
	var createdBy *string
	if actor := strings.TrimSpace(actorUserID); actor != "" {
		createdBy = &actor
	}
	defaultPhase := domain.PhaseClass
	if kind == domain.TaskKindProjectRequirement {
		defaultPhase = domain.PhaseProject
	}
	phase, err := parseProgramPhase(req.Phase, defaultPhase)
	if err != nil {
		return dto.BatchTaskResponse{}, err
	}
	cfg, err := prepareTaskContent(kind, &req, domain.TaskConfig{}, isPub)
	if err != nil {
		return dto.BatchTaskResponse{}, err
	}
	saved, err := s.repo.CreateBatchTask(ctx, domain.BatchTask{
		BatchID:       batchID,
		Kind:          kind,
		StageLabel:    strings.TrimSpace(req.StageLabel),
		Phase:         phase,
		Title:         strings.TrimSpace(req.Title),
		Description:   strings.TrimSpace(req.Description),
		RoleScope:     role,
		Deliverable:   strings.TrimSpace(req.Deliverable),
		QACriteria:    strings.TrimSpace(req.QACriteria),
		Questions:     req.Questions,
		Config:        cfg,
		WeightPercent: req.WeightPercent,
		DueAt:         req.DueAt,
		SortOrder:     req.SortOrder,
		IsPublished:   isPub,
		CreatedBy:     createdBy,
	})
	if err != nil {
		return dto.BatchTaskResponse{}, coreerrors.Wrap("TASK_CREATE_FAILED", "gagal membuat tugas/proyek", http.StatusInternalServerError, err)
	}
	return toTaskResponse(saved), nil
}

func (s *Service) UpdateBatchTask(ctx context.Context, taskID string, req dto.UpsertBatchTaskRequest) (dto.BatchTaskResponse, error) {
	current, err := s.repo.FindBatchTaskByID(ctx, taskID)
	if errors.Is(err, repository.ErrNotFound) {
		return dto.BatchTaskResponse{}, coreerrors.New("NOT_FOUND", "tugas/proyek tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.BatchTaskResponse{}, coreerrors.Wrap("TASK_LOOKUP_FAILED", "gagal memuat tugas/proyek", http.StatusInternalServerError, err)
	}
	kind := domain.BatchTaskKind(strings.TrimSpace(req.Kind))
	if !kind.Valid() {
		return dto.BatchTaskResponse{}, coreerrors.New("VALIDATION_ERROR", "tipe harus assignment, questionnaire, atau project_requirement", http.StatusUnprocessableEntity)
	}
	role := domain.BatchRoleScope(strings.TrimSpace(req.RoleScope))
	if role == "" {
		role = current.RoleScope
	}
	if !role.Valid() {
		return dto.BatchTaskResponse{}, coreerrors.New("VALIDATION_ERROR", "target peran tidak valid", http.StatusUnprocessableEntity)
	}
	isPub := current.IsPublished
	if req.IsPublished != nil {
		isPub = *req.IsPublished
	}
	phase, err := parseProgramPhase(req.Phase, current.Phase)
	if err != nil {
		return dto.BatchTaskResponse{}, err
	}
	cfg, err := prepareTaskContent(kind, &req, current.Config, isPub)
	if err != nil {
		return dto.BatchTaskResponse{}, err
	}
	hasWork, err := s.repo.TaskHasFinalSubmissions(ctx, taskID)
	if err != nil {
		return dto.BatchTaskResponse{}, coreerrors.Wrap("SUBMISSION_LOOKUP_FAILED", "gagal memeriksa pengumpulan peserta", http.StatusInternalServerError, err)
	}
	if hasWork {
		if kind != current.Kind {
			return dto.BatchTaskResponse{}, coreerrors.New("TASK_HAS_SUBMISSIONS", "tipe tidak bisa diganti karena sudah ada pengumpulan peserta", http.StatusConflict)
		}
		if err := domain.CheckQuestionsStillMatch(current.Questions, req.Questions); err != nil {
			return dto.BatchTaskResponse{}, coreerrors.New("TASK_HAS_SUBMISSIONS", err.Error(), http.StatusConflict)
		}
	}
	current.Config = cfg
	current.IsPublished = isPub
	current.Kind = kind
	current.StageLabel = strings.TrimSpace(req.StageLabel)
	current.Phase = phase
	current.Title = strings.TrimSpace(req.Title)
	current.Description = strings.TrimSpace(req.Description)
	current.RoleScope = role
	current.Deliverable = strings.TrimSpace(req.Deliverable)
	current.QACriteria = strings.TrimSpace(req.QACriteria)
	current.Questions = req.Questions
	current.WeightPercent = req.WeightPercent
	current.DueAt = req.DueAt
	current.SortOrder = req.SortOrder
	saved, err := s.repo.UpdateBatchTask(ctx, current)
	if err != nil {
		return dto.BatchTaskResponse{}, coreerrors.Wrap("TASK_UPDATE_FAILED", "gagal memperbarui tugas/proyek", http.StatusInternalServerError, err)
	}
	return toTaskResponse(saved), nil
}

func (s *Service) DeleteBatchTask(ctx context.Context, taskID string) error {
	err := s.repo.DeleteBatchTask(ctx, taskID)
	if errors.Is(err, repository.ErrNotFound) {
		return coreerrors.New("NOT_FOUND", "tugas/proyek tidak ditemukan", http.StatusNotFound)
	}
	if errors.Is(err, repository.ErrTaskHasSubmissions) {
		return coreerrors.New("TASK_HAS_SUBMISSIONS", "item ini sudah berisi pekerjaan peserta sehingga tidak bisa dihapus. Ubah menjadi draf untuk menyembunyikannya", http.StatusConflict)
	}
	if err != nil {
		return coreerrors.Wrap("TASK_DELETE_FAILED", "gagal menghapus tugas/proyek", http.StatusInternalServerError, err)
	}
	return nil
}

// --- Batch Announcements & Unified Social Feed ---

func (s *Service) resolveActorAuthor(ctx context.Context, userID, batchID string, asMentor bool) (name string, role string) {
	if asMentor {
		if n, err := s.repo.FindUserDisplayName(ctx, userID); err == nil && strings.TrimSpace(n) != "" {
			return strings.TrimSpace(n), "Super Admin & Mentor"
		}
		return "Tim Mentor Zyad Talent", "Super Admin & Mentor"
	}
	if app, err := s.repo.FindApplicationByUserAndBatch(ctx, userID, batchID); err == nil {
		r := "Solution Engineer (SA & Builder)"
		if app.RoleInterest == domain.RoleQA {
			r = "QA (Quality Assurance)"
		}
		if strings.TrimSpace(app.FullName) != "" {
			return strings.TrimSpace(app.FullName), r
		}
	}
	if n, err := s.repo.FindUserDisplayName(ctx, userID); err == nil && strings.TrimSpace(n) != "" {
		return strings.TrimSpace(n), "Peserta Bootcamp"
	}
	return "Peserta Bootcamp", "Peserta Bootcamp"
}

func (s *Service) CreateBatchAnnouncement(ctx context.Context, batchID, actorUserID string, req dto.UpsertBatchAnnouncementRequest) (dto.BatchAnnouncementResponse, error) {
	if _, err := s.repo.FindBatchByID(ctx, batchID); errors.Is(err, repository.ErrNotFound) {
		return dto.BatchAnnouncementResponse{}, coreerrors.New("TALENT_BATCH_NOT_FOUND", "batch tidak ditemukan", http.StatusNotFound)
	} else if err != nil {
		return dto.BatchAnnouncementResponse{}, coreerrors.Wrap("TALENT_BATCH_LOOKUP_FAILED", "gagal memuat batch", http.StatusInternalServerError, err)
	}
	cat := domain.ForumPostCategory(strings.TrimSpace(req.Category))
	if cat == "" {
		cat = domain.ForumCategoryPengumuman
	}
	if !cat.Valid() {
		return dto.BatchAnnouncementResponse{}, coreerrors.New("VALIDATION_ERROR", "kategori kiriman tidak valid", http.StatusUnprocessableEntity)
	}
	body := strings.TrimSpace(req.Body)
	if body == "" {
		return dto.BatchAnnouncementResponse{}, coreerrors.New("VALIDATION_ERROR", "isi kiriman wajib diisi", http.StatusUnprocessableEntity)
	}
	title := strings.TrimSpace(req.Title)
	if cat == domain.ForumCategoryPengumuman && title == "" {
		return dto.BatchAnnouncementResponse{}, coreerrors.New("VALIDATION_ERROR", "judul pengumuman wajib diisi", http.StatusUnprocessableEntity)
	}
	isPub := true
	if req.IsPublished != nil {
		isPub = *req.IsPublished
	}
	var createdBy *string
	if actor := strings.TrimSpace(actorUserID); actor != "" {
		createdBy = &actor
	}
	authorName, authorRole := s.resolveActorAuthor(ctx, actorUserID, batchID, true)
	fallbackTag := strings.ReplaceAll(string(cat), "_", "-")
	saved, err := s.repo.CreateBatchAnnouncement(ctx, domain.BatchAnnouncement{
		BatchID:     batchID,
		Category:    cat,
		AuthorName:  authorName,
		AuthorRole:  authorRole,
		IsMentor:    true,
		Title:       title,
		Body:        body,
		CodeSnippet: strings.TrimSpace(req.CodeSnippet),
		CodeLang:    strings.TrimSpace(req.CodeLang),
		Tags:        normalizeForumTags(req.Tags, fallbackTag),
		IsPinned:    req.IsPinned,
		IsPublished: isPub,
		CreatedBy:   createdBy,
	})
	if err != nil {
		return dto.BatchAnnouncementResponse{}, coreerrors.Wrap("ANNOUNCEMENT_CREATE_FAILED", "gagal membuat pengumuman", http.StatusInternalServerError, err)
	}
	return toAnnouncementResponse(saved), nil
}

func (s *Service) UpdateBatchAnnouncement(ctx context.Context, id string, req dto.UpsertBatchAnnouncementRequest) (dto.BatchAnnouncementResponse, error) {
	current, err := s.repo.FindBatchAnnouncementByID(ctx, id, "")
	if errors.Is(err, repository.ErrNotFound) {
		return dto.BatchAnnouncementResponse{}, coreerrors.New("NOT_FOUND", "pengumuman tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.BatchAnnouncementResponse{}, coreerrors.Wrap("ANNOUNCEMENT_LOOKUP_FAILED", "gagal memuat pengumuman", http.StatusInternalServerError, err)
	}
	cat := domain.ForumPostCategory(strings.TrimSpace(req.Category))
	if cat == "" {
		cat = current.Category
		if cat == "" {
			cat = domain.ForumCategoryPengumuman
		}
	}
	if !cat.Valid() {
		return dto.BatchAnnouncementResponse{}, coreerrors.New("VALIDATION_ERROR", "kategori kiriman tidak valid", http.StatusUnprocessableEntity)
	}
	body := strings.TrimSpace(req.Body)
	if body == "" {
		return dto.BatchAnnouncementResponse{}, coreerrors.New("VALIDATION_ERROR", "isi kiriman wajib diisi", http.StatusUnprocessableEntity)
	}
	title := strings.TrimSpace(req.Title)
	if cat == domain.ForumCategoryPengumuman && title == "" {
		return dto.BatchAnnouncementResponse{}, coreerrors.New("VALIDATION_ERROR", "judul pengumuman wajib diisi", http.StatusUnprocessableEntity)
	}
	isPub := current.IsPublished
	if req.IsPublished != nil {
		isPub = *req.IsPublished
	}
	tags := current.Tags
	if req.Tags != nil {
		tags = normalizeForumTags(req.Tags, strings.ReplaceAll(string(cat), "_", "-"))
	}
	saved, err := s.repo.UpdateBatchAnnouncement(ctx, domain.BatchAnnouncement{
		ID:          id,
		Category:    cat,
		Title:       title,
		Body:        body,
		CodeSnippet: strings.TrimSpace(req.CodeSnippet),
		CodeLang:    strings.TrimSpace(req.CodeLang),
		Tags:        tags,
		IsPinned:    req.IsPinned,
		IsPublished: isPub,
	})
	if errors.Is(err, repository.ErrNotFound) {
		return dto.BatchAnnouncementResponse{}, coreerrors.New("NOT_FOUND", "pengumuman tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.BatchAnnouncementResponse{}, coreerrors.Wrap("ANNOUNCEMENT_UPDATE_FAILED", "gagal memperbarui pengumuman", http.StatusInternalServerError, err)
	}
	return toAnnouncementResponse(saved), nil
}

func (s *Service) DeleteBatchAnnouncement(ctx context.Context, id string) error {
	err := s.repo.DeleteBatchAnnouncement(ctx, id)
	if errors.Is(err, repository.ErrNotFound) {
		return coreerrors.New("NOT_FOUND", "pengumuman tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return coreerrors.Wrap("ANNOUNCEMENT_DELETE_FAILED", "gagal menghapus pengumuman", http.StatusInternalServerError, err)
	}
	return nil
}

func (s *Service) ensureForumWritable(ctx context.Context, userID, batchID string) error {
	batch, err := s.repo.FindBatchByID(ctx, batchID)
	if errors.Is(err, repository.ErrNotFound) {
		return coreerrors.New("TALENT_BATCH_NOT_FOUND", "batch tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return coreerrors.Wrap("TALENT_BATCH_LOOKUP_FAILED", "gagal memuat batch", http.StatusInternalServerError, err)
	}
	if batch.Status == domain.BatchStatusClosed || batch.Status == domain.BatchStatusArchived {
		return coreerrors.New("TALENT_BATCH_CLOSED", "batch ini dalam mode arsip baca-saja", http.StatusConflict)
	}
	access, err := s.participantAccess(ctx, userID, batchID)
	if err != nil {
		return err
	}
	if access.Forum != domain.ForumWrite {
		return coreerrors.New("TALENT_STATUS_NO_ACCESS", "forum hanya bisa diikuti peserta kelas dan tim proyek", http.StatusForbidden)
	}
	return nil
}

func (s *Service) CreateMyForumPost(ctx context.Context, userID, batchID string, req dto.CreateTalentForumPostRequest) (dto.BatchAnnouncementResponse, error) {
	if err := s.ensureForumWritable(ctx, userID, batchID); err != nil {
		return dto.BatchAnnouncementResponse{}, err
	}
	cat := domain.ForumPostCategory(strings.TrimSpace(req.Category))
	if !cat.ValidForTalent() {
		return dto.BatchAnnouncementResponse{}, coreerrors.New("VALIDATION_ERROR", "kategori peserta harus diskusi, tanya_qa, atau showcase", http.StatusUnprocessableEntity)
	}
	body := strings.TrimSpace(req.Body)
	if len(body) < 10 {
		return dto.BatchAnnouncementResponse{}, coreerrors.New("VALIDATION_ERROR", "tuliskan isi diskusi minimal 10 karakter", http.StatusUnprocessableEntity)
	}
	authorName, authorRole := s.resolveActorAuthor(ctx, userID, batchID, false)
	uid := userID
	saved, err := s.repo.CreateBatchAnnouncement(ctx, domain.BatchAnnouncement{
		BatchID:     batchID,
		Category:    cat,
		AuthorName:  authorName,
		AuthorRole:  authorRole,
		IsMentor:    false,
		Title:       strings.TrimSpace(req.Title),
		Body:        body,
		CodeSnippet: strings.TrimSpace(req.CodeSnippet),
		CodeLang:    strings.TrimSpace(req.CodeLang),
		Tags:        normalizeForumTags(req.Tags, strings.ReplaceAll(string(cat), "_", "-")),
		IsPinned:    false,
		IsPublished: true,
		CreatedBy:   &uid,
	})
	if err != nil {
		return dto.BatchAnnouncementResponse{}, coreerrors.Wrap("FORUM_POST_CREATE_FAILED", "gagal mempublikasikan kiriman", http.StatusInternalServerError, err)
	}
	return toAnnouncementResponse(saved), nil
}

func (s *Service) DeleteMyForumPost(ctx context.Context, userID, postID string) error {
	post, err := s.repo.FindBatchAnnouncementByID(ctx, postID, userID)
	if errors.Is(err, repository.ErrNotFound) {
		return coreerrors.New("NOT_FOUND", "kiriman tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return coreerrors.Wrap("FORUM_POST_LOOKUP_FAILED", "gagal memuat kiriman", http.StatusInternalServerError, err)
	}
	if post.CreatedBy == nil || *post.CreatedBy != userID || post.IsMentor {
		return coreerrors.New("FORBIDDEN", "Anda hanya dapat menghapus kiriman milik sendiri", http.StatusForbidden)
	}
	return s.repo.DeleteBatchAnnouncement(ctx, postID)
}

func (s *Service) CreateForumComment(ctx context.Context, actorUserID, announcementID string, asMentor bool, req dto.CreateForumCommentRequest) (dto.BatchAnnouncementCommentResponse, error) {
	post, err := s.repo.FindBatchAnnouncementByID(ctx, announcementID, actorUserID)
	if errors.Is(err, repository.ErrNotFound) || (!asMentor && !post.IsPublished) {
		return dto.BatchAnnouncementCommentResponse{}, coreerrors.New("NOT_FOUND", "kiriman tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.BatchAnnouncementCommentResponse{}, coreerrors.Wrap("FORUM_POST_LOOKUP_FAILED", "gagal memuat kiriman", http.StatusInternalServerError, err)
	}
	if !asMentor {
		if err := s.ensureForumWritable(ctx, actorUserID, post.BatchID); err != nil {
			return dto.BatchAnnouncementCommentResponse{}, err
		}
	}
	body := strings.TrimSpace(req.Body)
	if body == "" {
		return dto.BatchAnnouncementCommentResponse{}, coreerrors.New("VALIDATION_ERROR", "isi komentar wajib diisi", http.StatusUnprocessableEntity)
	}
	authorName, authorRole := s.resolveActorAuthor(ctx, actorUserID, post.BatchID, asMentor)
	var uid *string
	if actor := strings.TrimSpace(actorUserID); actor != "" {
		uid = &actor
	}
	saved, err := s.repo.CreateBatchAnnouncementComment(ctx, domain.BatchAnnouncementComment{
		AnnouncementID: post.ID,
		BatchID:        post.BatchID,
		UserID:         uid,
		AuthorName:     authorName,
		AuthorRole:     authorRole,
		IsMentor:       asMentor,
		Body:           body,
	})
	if err != nil {
		return dto.BatchAnnouncementCommentResponse{}, coreerrors.Wrap("FORUM_COMMENT_CREATE_FAILED", "gagal mengirim komentar", http.StatusInternalServerError, err)
	}
	return toAnnouncementCommentResponse(saved), nil
}

func (s *Service) DeleteForumComment(ctx context.Context, actorUserID, commentID string, asAdmin bool) error {
	cm, err := s.repo.FindBatchAnnouncementCommentByID(ctx, commentID)
	if errors.Is(err, repository.ErrNotFound) {
		return coreerrors.New("NOT_FOUND", "komentar tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return coreerrors.Wrap("FORUM_COMMENT_LOOKUP_FAILED", "gagal memuat komentar", http.StatusInternalServerError, err)
	}
	if !asAdmin && (cm.UserID == nil || *cm.UserID != actorUserID) {
		return coreerrors.New("FORBIDDEN", "Anda hanya dapat menghapus komentar milik sendiri", http.StatusForbidden)
	}
	return s.repo.DeleteBatchAnnouncementComment(ctx, commentID)
}

func (s *Service) ToggleAnnouncementLike(ctx context.Context, userID, announcementID string, asAdmin bool) (dto.ForumToggleResponse, error) {
	post, err := s.repo.FindBatchAnnouncementByID(ctx, announcementID, userID)
	if errors.Is(err, repository.ErrNotFound) || (!asAdmin && !post.IsPublished) {
		return dto.ForumToggleResponse{}, coreerrors.New("NOT_FOUND", "kiriman tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.ForumToggleResponse{}, coreerrors.Wrap("FORUM_POST_LOOKUP_FAILED", "gagal memuat kiriman", http.StatusInternalServerError, err)
	}
	if !asAdmin {
		if err := s.ensureForumWritable(ctx, userID, post.BatchID); err != nil {
			return dto.ForumToggleResponse{}, err
		}
	}
	active, count, err := s.repo.ToggleBatchAnnouncementLike(ctx, post.ID, userID)
	if err != nil {
		return dto.ForumToggleResponse{}, coreerrors.Wrap("FORUM_LIKE_FAILED", "gagal memperbarui status suka", http.StatusInternalServerError, err)
	}
	return dto.ForumToggleResponse{Active: active, Count: count}, nil
}

func (s *Service) ToggleAnnouncementBookmark(ctx context.Context, userID, announcementID string, asAdmin bool) (dto.ForumToggleResponse, error) {
	post, err := s.repo.FindBatchAnnouncementByID(ctx, announcementID, userID)
	if errors.Is(err, repository.ErrNotFound) || (!asAdmin && !post.IsPublished) {
		return dto.ForumToggleResponse{}, coreerrors.New("NOT_FOUND", "kiriman tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.ForumToggleResponse{}, coreerrors.Wrap("FORUM_POST_LOOKUP_FAILED", "gagal memuat kiriman", http.StatusInternalServerError, err)
	}
	if !asAdmin {
		if err := s.ensureForumWritable(ctx, userID, post.BatchID); err != nil {
			return dto.ForumToggleResponse{}, err
		}
	}
	active, err := s.repo.ToggleBatchAnnouncementBookmark(ctx, post.ID, userID)
	if err != nil {
		return dto.ForumToggleResponse{}, coreerrors.Wrap("FORUM_BOOKMARK_FAILED", "gagal memperbarui simpanan", http.StatusInternalServerError, err)
	}
	return dto.ForumToggleResponse{Active: active}, nil
}

func (s *Service) ToggleCommentLike(ctx context.Context, userID, commentID string, asAdmin bool) (dto.ForumToggleResponse, error) {
	comment, err := s.repo.FindBatchAnnouncementCommentByID(ctx, commentID)
	if errors.Is(err, repository.ErrNotFound) {
		return dto.ForumToggleResponse{}, coreerrors.New("NOT_FOUND", "komentar tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.ForumToggleResponse{}, coreerrors.Wrap("FORUM_COMMENT_LOOKUP_FAILED", "gagal memuat komentar", http.StatusInternalServerError, err)
	}
	if !asAdmin {
		if err := s.ensureForumWritable(ctx, userID, comment.BatchID); err != nil {
			return dto.ForumToggleResponse{}, err
		}
	}
	active, count, err := s.repo.ToggleBatchCommentLike(ctx, commentID, userID)
	if err != nil {
		return dto.ForumToggleResponse{}, coreerrors.Wrap("FORUM_COMMENT_LIKE_FAILED", "gagal memperbarui suka komentar", http.StatusInternalServerError, err)
	}
	return dto.ForumToggleResponse{Active: active, Count: count}, nil
}

// --- Batch Schedules (Timeline & Gantt) ---

func (s *Service) syncBatchWindowFromSchedules(ctx context.Context, batchID string) error {
	schedules, err := s.repo.ListBatchSchedules(ctx, batchID, true)
	if err != nil {
		return err
	}
	var regOpens, regCloses, progStarts, progEnds *time.Time
	for i := range schedules {
		sc := schedules[i]
		start := sc.StartsAt.UTC()
		end := sc.EndsAt.UTC()
		if sc.PhaseKind == domain.SchedulePhaseRegistration {
			if regOpens == nil || start.Before(*regOpens) {
				t := start
				regOpens = &t
			}
			if regCloses == nil || end.After(*regCloses) {
				t := end
				regCloses = &t
			}
		} else {
			if progStarts == nil || start.Before(*progStarts) {
				t := start
				progStarts = &t
			}
			if progEnds == nil || end.After(*progEnds) {
				t := end
				progEnds = &t
			}
		}
	}
	return s.repo.SyncBatchWindowDates(ctx, batchID, regOpens, regCloses, progStarts, progEnds)
}

func validateScheduleRequest(req dto.UpsertBatchScheduleRequest) (domain.BatchSchedulePhaseKind, string, error) {
	phase := domain.BatchSchedulePhaseKind(strings.TrimSpace(req.PhaseKind))
	if !phase.Valid() {
		return "", "", coreerrors.New("VALIDATION_ERROR", "jenis periode tidak valid", http.StatusUnprocessableEntity)
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return "", "", coreerrors.New("VALIDATION_ERROR", "judul periode wajib diisi", http.StatusUnprocessableEntity)
	}
	if req.EndsAt.Before(req.StartsAt) {
		return "", "", coreerrors.New("VALIDATION_ERROR", "tanggal selesai tidak boleh mendahului tanggal mulai", http.StatusUnprocessableEntity)
	}
	return phase, title, nil
}

func (s *Service) CreateBatchSchedule(ctx context.Context, batchID, actorUserID string, req dto.UpsertBatchScheduleRequest) (dto.BatchScheduleResponse, error) {
	if _, err := s.repo.FindBatchByID(ctx, batchID); errors.Is(err, repository.ErrNotFound) {
		return dto.BatchScheduleResponse{}, coreerrors.New("TALENT_BATCH_NOT_FOUND", "batch tidak ditemukan", http.StatusNotFound)
	} else if err != nil {
		return dto.BatchScheduleResponse{}, coreerrors.Wrap("TALENT_BATCH_LOOKUP_FAILED", "gagal memuat batch", http.StatusInternalServerError, err)
	}
	phase, title, err := validateScheduleRequest(req)
	if err != nil {
		return dto.BatchScheduleResponse{}, err
	}
	isPub := true
	if req.IsPublished != nil {
		isPub = *req.IsPublished
	}
	var createdBy *string
	if actor := strings.TrimSpace(actorUserID); actor != "" {
		createdBy = &actor
	}
	customLabel := ""
	if phase == domain.SchedulePhaseCustom {
		customLabel = strings.TrimSpace(req.CustomLabel)
	}
	saved, err := s.repo.CreateBatchSchedule(ctx, domain.BatchSchedule{
		BatchID:     batchID,
		PhaseKind:   phase,
		CustomLabel: customLabel,
		Title:       title,
		Description: strings.TrimSpace(req.Description),
		StartsAt:    req.StartsAt.UTC(),
		EndsAt:      req.EndsAt.UTC(),
		SortOrder:   req.SortOrder,
		IsPublished: isPub,
		CreatedBy:   createdBy,
	})
	if err != nil {
		return dto.BatchScheduleResponse{}, coreerrors.Wrap("SCHEDULE_CREATE_FAILED", "gagal membuat jadwal periode", http.StatusInternalServerError, err)
	}
	if serr := s.syncBatchWindowFromSchedules(ctx, batchID); serr != nil {
		return dto.BatchScheduleResponse{}, coreerrors.Wrap("SCHEDULE_SYNC_FAILED", "jadwal tersimpan namun gagal menyinkronkan periode batch", http.StatusInternalServerError, serr)
	}
	return toScheduleResponse(saved), nil
}

func (s *Service) UpdateBatchSchedule(ctx context.Context, scheduleID string, req dto.UpsertBatchScheduleRequest) (dto.BatchScheduleResponse, error) {
	current, err := s.repo.FindBatchScheduleByID(ctx, scheduleID)
	if errors.Is(err, repository.ErrNotFound) {
		return dto.BatchScheduleResponse{}, coreerrors.New("NOT_FOUND", "jadwal periode tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.BatchScheduleResponse{}, coreerrors.Wrap("SCHEDULE_LOOKUP_FAILED", "gagal memuat jadwal periode", http.StatusInternalServerError, err)
	}
	phase, title, err := validateScheduleRequest(req)
	if err != nil {
		return dto.BatchScheduleResponse{}, err
	}
	current.PhaseKind = phase
	if phase == domain.SchedulePhaseCustom {
		current.CustomLabel = strings.TrimSpace(req.CustomLabel)
	} else {
		current.CustomLabel = ""
	}
	current.Title = title
	current.Description = strings.TrimSpace(req.Description)
	current.StartsAt = req.StartsAt.UTC()
	current.EndsAt = req.EndsAt.UTC()
	current.SortOrder = req.SortOrder
	if req.IsPublished != nil {
		current.IsPublished = *req.IsPublished
	}
	saved, err := s.repo.UpdateBatchSchedule(ctx, current)
	if err != nil {
		return dto.BatchScheduleResponse{}, coreerrors.Wrap("SCHEDULE_UPDATE_FAILED", "gagal memperbarui jadwal periode", http.StatusInternalServerError, err)
	}
	if serr := s.syncBatchWindowFromSchedules(ctx, saved.BatchID); serr != nil {
		return dto.BatchScheduleResponse{}, coreerrors.Wrap("SCHEDULE_SYNC_FAILED", "jadwal diperbarui namun gagal menyinkronkan periode batch", http.StatusInternalServerError, serr)
	}
	return toScheduleResponse(saved), nil
}

func (s *Service) DeleteBatchSchedule(ctx context.Context, scheduleID string) error {
	deleted, err := s.repo.DeleteBatchSchedule(ctx, scheduleID)
	if errors.Is(err, repository.ErrNotFound) {
		return coreerrors.New("NOT_FOUND", "jadwal periode tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return coreerrors.Wrap("SCHEDULE_DELETE_FAILED", "gagal menghapus jadwal periode", http.StatusInternalServerError, err)
	}
	if serr := s.syncBatchWindowFromSchedules(ctx, deleted.BatchID); serr != nil {
		return coreerrors.Wrap("SCHEDULE_SYNC_FAILED", "jadwal dihapus namun gagal menyinkronkan periode batch", http.StatusInternalServerError, serr)
	}
	return nil
}

// --- Talent Self-Service Task Submissions ---

func (s *Service) UpsertMyTaskSubmission(ctx context.Context, userID, taskID string, req dto.UpsertMyTaskSubmissionRequest) (dto.TaskSubmissionResponse, error) {
	status := domain.TaskSubmissionStatus(strings.TrimSpace(req.Status))
	if !status.ValidSelfService() {
		return dto.TaskSubmissionResponse{}, coreerrors.New("VALIDATION_ERROR", "status pengumpulan harus draft atau submitted", http.StatusUnprocessableEntity)
	}

	task, err := s.repo.FindBatchTaskByID(ctx, taskID)
	if errors.Is(err, repository.ErrNotFound) || !task.IsPublished {
		return dto.TaskSubmissionResponse{}, coreerrors.New("NOT_FOUND", "tugas tidak ditemukan atau belum ditayangkan", http.StatusNotFound)
	}
	if err != nil {
		return dto.TaskSubmissionResponse{}, coreerrors.Wrap("TASK_LOOKUP_FAILED", "gagal memuat tugas", http.StatusInternalServerError, err)
	}

	batch, err := s.repo.FindBatchByID(ctx, task.BatchID)
	if errors.Is(err, repository.ErrNotFound) {
		return dto.TaskSubmissionResponse{}, coreerrors.New("TALENT_BATCH_NOT_FOUND", "batch tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.TaskSubmissionResponse{}, coreerrors.Wrap("TALENT_BATCH_LOOKUP_FAILED", "gagal memuat batch", http.StatusInternalServerError, err)
	}
	if batch.Status == domain.BatchStatusClosed || batch.Status == domain.BatchStatusArchived {
		return dto.TaskSubmissionResponse{}, coreerrors.New("TALENT_BATCH_CLOSED", "batch ini sudah ditutup sehingga pengumpulan tidak dapat diubah", http.StatusConflict)
	}

	access, err := s.participantAccess(ctx, userID, task.BatchID)
	if err != nil {
		return dto.TaskSubmissionResponse{}, err
	}
	if !access.CanSubmitTask(task.Phase) {
		return dto.TaskSubmissionResponse{}, coreerrors.New("TALENT_STATUS_NO_ACCESS", "tugas ini tidak terbuka untuk status Anda di batch ini", http.StatusForbidden)
	}

	if task.Config.Closed {
		return dto.TaskSubmissionResponse{}, coreerrors.New("TASK_CLOSED", "kuesioner ini sudah ditutup", http.StatusConflict)
	}

	existing, exErr := s.repo.FindTaskSubmissionByTaskAndUser(ctx, taskID, userID)
	if exErr == nil && existing.Status == domain.SubmissionStatusGraded {
		return dto.TaskSubmissionResponse{}, coreerrors.New("TASK_ALREADY_GRADED", "pengumpulan ini sudah dinilai mentor dan tidak dapat diubah lagi", http.StatusConflict)
	}
	if exErr != nil && !errors.Is(exErr, repository.ErrNotFound) {
		return dto.TaskSubmissionResponse{}, coreerrors.Wrap("SUBMISSION_LOOKUP_FAILED", "gagal memeriksa pengumpulan sebelumnya", http.StatusInternalServerError, exErr)
	}

	subURL, err := normalizeOptionalHTTPURL(req.SubmissionURL, "tautan hasil / repositori")
	if err != nil {
		return dto.TaskSubmissionResponse{}, err
	}
	demoURL, err := normalizeOptionalHTTPURL(req.DemoURL, "tautan video / demo")
	if err != nil {
		return dto.TaskSubmissionResponse{}, err
	}

	notes := strings.TrimSpace(req.Notes)
	answers := req.Answers
	var answerMap domain.AnswerMap
	if task.Kind == domain.TaskKindQuestionnaire {
		answerMap, err = cleanQuestionnaireAnswers(task.Questions, req, status == domain.SubmissionStatusSubmitted)
		if err != nil {
			return dto.TaskSubmissionResponse{}, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity)
		}
		answers = positionalAnswers(task.Questions, answerMap)
	}
	checks := req.QAChecks
	if checks == nil {
		checks = make([]bool, 0)
	}

	if status == domain.SubmissionStatusSubmitted {
		if task.Kind != domain.TaskKindQuestionnaire && subURL == "" && demoURL == "" && notes == "" {
			return dto.TaskSubmissionResponse{}, coreerrors.New("VALIDATION_ERROR", "isi minimal tautan repositori/dokumen, tautan demo/video, atau catatan hasil sebelum mengumpulkan", http.StatusUnprocessableEntity)
		}
	}

	var submittedAt *time.Time
	if status == domain.SubmissionStatusSubmitted {
		now := s.now().UTC()
		submittedAt = &now
	}

	next := domain.TaskSubmission{
		TaskID:        taskID,
		BatchID:       task.BatchID,
		UserID:        userID,
		Status:        status,
		SubmissionURL: subURL,
		DemoURL:       demoURL,
		Notes:         notes,
		Answers:       answers,
		AnswerMap:     answerMap,
		QAChecks:      checks,
		SubmittedAt:   submittedAt,
	}
	if status == domain.SubmissionStatusSubmitted && task.Kind == domain.TaskKindQuestionnaire {
		applyAutoScore(task, &next)
	}
	saved, err := s.repo.UpsertTaskSubmission(ctx, next)
	if errors.Is(err, repository.ErrAlreadyGraded) {
		return dto.TaskSubmissionResponse{}, coreerrors.New("TASK_ALREADY_GRADED", "pengumpulan ini sudah dinilai mentor dan tidak dapat diubah lagi", http.StatusConflict)
	}
	if err != nil {
		return dto.TaskSubmissionResponse{}, coreerrors.Wrap("SUBMISSION_SAVE_FAILED", "gagal menyimpan pengumpulan tugas", http.StatusInternalServerError, err)
	}
	return toTalentSubmissionResponse(saved), nil
}
