package service

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/modules/talent/domain"
	"zyad.cloud/internal/modules/talent/dto"
	"zyad.cloud/internal/modules/talent/repository"
)

// maxSpecSection caps the free-text sections stored in the task config.
const maxSpecSection = 4000

// prepareTaskContent validates kind-specific content. An omitted config keeps the stored one.
func prepareTaskContent(kind domain.BatchTaskKind, req *dto.UpsertBatchTaskRequest, current domain.TaskConfig, published bool) (domain.TaskConfig, error) {
	cfg := current
	if req.Config != nil {
		cfg = *req.Config
	}
	if kind == domain.TaskKindQuestionnaire {
		cfg.Constraints, cfg.Architecture = "", ""
		if err := domain.ValidateQuestionnaire(req.Questions, &cfg, published); err != nil {
			return domain.TaskConfig{}, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity)
		}
		return cfg, nil
	}
	req.Questions = nil
	cfg = domain.TaskConfig{
		Constraints:  strings.TrimSpace(cfg.Constraints),
		Architecture: strings.TrimSpace(cfg.Architecture),
	}
	if len(cfg.Constraints) > maxSpecSection || len(cfg.Architecture) > maxSpecSection {
		return domain.TaskConfig{}, coreerrors.New("VALIDATION_ERROR", "batasan teknis dan arsitektur maksimal 4000 karakter", http.StatusUnprocessableEntity)
	}
	return cfg, nil
}

func toTalentTaskResponse(t domain.BatchTask) dto.BatchTaskResponse {
	t.Questions = domain.PublicQuestions(t.Questions)
	return toTaskResponse(t)
}

// toTalentSubmissionResponse hides scores until the review is final; before that they
// would reveal which keyed answers are right.
func toTalentSubmissionResponse(s domain.TaskSubmission) dto.TaskSubmissionResponse {
	if s.Status != domain.SubmissionStatusGraded {
		s.QuestionScores, s.Score = nil, nil
	}
	return toTaskSubmissionResponse(s)
}

func cleanQuestionnaireAnswers(qs []domain.QuestionnaireQuestion, req dto.UpsertMyTaskSubmissionRequest, final bool) (domain.AnswerMap, error) {
	in := req.AnswerMap
	if in == nil {
		in = make(domain.AnswerMap, len(req.Answers))
		for i, a := range req.Answers {
			if i < len(qs) {
				in[qs[i].ID] = []string{a}
			}
		}
	}
	return domain.CleanAnswers(qs, in, final)
}

func positionalAnswers(qs []domain.QuestionnaireQuestion, answers domain.AnswerMap) []string {
	out := make([]string, len(qs))
	for i, q := range qs {
		out[i] = strings.Join(answers[q.ID], ", ")
	}
	return out
}

func applyAutoScore(task domain.BatchTask, s *domain.TaskSubmission) {
	if task.Config.ScoringMode != domain.ScoringAuto && task.Config.ScoringMode != domain.ScoringManual {
		return
	}
	scores, earned, max := domain.AutoScore(task.Questions, s.AnswerMap)
	s.QuestionScores = scores
	// Manual mode keeps the keyed results as a starting point for the mentor.
	if task.Config.ScoringMode == domain.ScoringManual || max == 0 {
		return
	}
	score := domain.Percent(earned, max)
	s.Score = &score
	s.Status = domain.SubmissionStatusGraded
	s.GradedAt = s.SubmittedAt
}

func (s *Service) loadTaskResponses(ctx context.Context, taskID string) (domain.BatchTask, []domain.TaskRespondent, error) {
	task, err := s.repo.FindBatchTaskByID(ctx, taskID)
	if errors.Is(err, repository.ErrNotFound) {
		return domain.BatchTask{}, nil, coreerrors.New("NOT_FOUND", "tugas/proyek tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return domain.BatchTask{}, nil, coreerrors.Wrap("TASK_LOOKUP_FAILED", "gagal memuat tugas/proyek", http.StatusInternalServerError, err)
	}
	people, err := s.repo.ListTaskRespondents(ctx, taskID)
	if err != nil {
		return domain.BatchTask{}, nil, coreerrors.Wrap("TALENT_RESPONSES_FAILED", "gagal memuat respons peserta", http.StatusInternalServerError, err)
	}
	return task, people, nil
}

func (s *Service) GetTaskResponses(ctx context.Context, taskID string) (dto.TaskResponsesResponse, error) {
	task, people, err := s.loadTaskResponses(ctx, taskID)
	if err != nil {
		return dto.TaskResponsesResponse{}, err
	}
	res := dto.TaskResponsesResponse{
		Task:        toTaskResponse(task),
		Respondents: make([]dto.TaskRespondentResponse, 0, len(people)),
	}
	for _, p := range people {
		item := dto.TaskRespondentResponse{
			UserID: p.UserID, FullName: p.FullName, Email: p.Email,
			RoleInterest: p.RoleInterest, ApplicationStatus: string(p.ApplicationStatus),
		}
		if p.Submission != nil {
			sub := *p.Submission
			if sub.Status == domain.SubmissionStatusDraft {
				// Unsent work is the talent's own; admins only see that it was started.
				sub = domain.TaskSubmission{
					ID: sub.ID, TaskID: sub.TaskID, BatchID: sub.BatchID, Status: sub.Status,
					CreatedAt: sub.CreatedAt, UpdatedAt: sub.UpdatedAt,
				}
			}
			r := toTaskSubmissionResponse(sub)
			item.Submission = &r
		}
		res.Respondents = append(res.Respondents, item)
	}
	return res, nil
}

func (s *Service) ExportTaskResponsesCSV(ctx context.Context, taskID string, audit domain.AuditContext) ([]byte, error) {
	task, people, err := s.loadTaskResponses(ctx, taskID)
	if err != nil {
		return nil, err
	}
	header := []string{"Nama", "Email", "Peran", "Status", "Nilai", "Dikirim (UTC)", "Catatan Mentor"}
	isQuestionnaire := task.Kind == domain.TaskKindQuestionnaire
	if isQuestionnaire {
		for _, q := range task.Questions {
			header = append(header, domain.SanitizeCSVCell(q.Question))
		}
	} else {
		header = append(header, "Tautan Hasil", "Tautan Demo", "Catatan Peserta")
	}

	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write(header); err != nil {
		return nil, err
	}
	for _, p := range people {
		sub := domain.TaskSubmission{Status: "not_started"}
		if p.Submission != nil {
			sub = *p.Submission
			if sub.Status == domain.SubmissionStatusDraft {
				sub = domain.TaskSubmission{Status: sub.Status}
			}
		}
		score, sent := "", ""
		if sub.Score != nil {
			score = strconv.Itoa(*sub.Score)
		}
		if sub.SubmittedAt != nil {
			sent = sub.SubmittedAt.UTC().Format(time.RFC3339)
		}
		row := []string{
			domain.SanitizeCSVCell(p.FullName), domain.SanitizeCSVCell(p.Email), p.RoleInterest,
			string(sub.Status), score, sent, domain.SanitizeCSVCell(sub.MentorFeedback),
		}
		if isQuestionnaire {
			for _, q := range task.Questions {
				row = append(row, domain.SanitizeCSVCell(strings.Join(sub.AnswerMap[q.ID], " | ")))
			}
		} else {
			row = append(row, domain.SanitizeCSVCell(sub.SubmissionURL),
				domain.SanitizeCSVCell(sub.DemoURL), domain.SanitizeCSVCell(sub.Notes))
		}
		if err := w.Write(row); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	if err := s.repo.LogTaskResponsesExport(ctx, taskID, len(people), audit); err != nil {
		return nil, coreerrors.Wrap("TALENT_EXPORT_FAILED", "gagal mencatat ekspor respons", http.StatusInternalServerError, err)
	}
	return buf.Bytes(), nil
}

func (s *Service) ReviewTaskSubmission(ctx context.Context, submissionID string, req dto.ReviewSubmissionRequest, audit domain.AuditContext) (dto.TaskSubmissionResponse, error) {
	in := domain.SubmissionReview{
		SubmissionID:      submissionID,
		Status:            domain.TaskSubmissionStatus(req.Status),
		Feedback:          strings.TrimSpace(req.MentorFeedback),
		ExpectedUpdatedAt: req.UpdatedAt,
		ReviewedAt:        s.now().UTC(),
	}
	switch in.Status {
	case domain.SubmissionStatusRevision:
		if in.Feedback == "" {
			return dto.TaskSubmissionResponse{}, coreerrors.New("VALIDATION_ERROR", "tulis catatan supaya peserta tahu apa yang perlu diperbaiki", http.StatusUnprocessableEntity)
		}
	case domain.SubmissionStatusGraded:
		in.Score = req.Score
		if req.QuestionScores != nil {
			scores, total, err := s.scoreFromQuestions(ctx, submissionID, req.QuestionScores)
			if err != nil {
				return dto.TaskSubmissionResponse{}, err
			}
			in.QuestionScores, in.Score = scores, &total
		}
		if in.Score == nil || *in.Score < 0 || *in.Score > 100 {
			return dto.TaskSubmissionResponse{}, coreerrors.New("VALIDATION_ERROR", "nilai 0 sampai 100 wajib diisi", http.StatusUnprocessableEntity)
		}
	default:
		return dto.TaskSubmissionResponse{}, coreerrors.New("VALIDATION_ERROR", "keputusan harus graded atau revision_requested", http.StatusUnprocessableEntity)
	}

	saved, err := s.repo.ReviewTaskSubmission(ctx, in, audit)
	switch {
	case errors.Is(err, repository.ErrNotFound):
		return dto.TaskSubmissionResponse{}, coreerrors.New("NOT_FOUND", "pengumpulan tidak ditemukan", http.StatusNotFound)
	case errors.Is(err, repository.ErrSubmissionDraft):
		return dto.TaskSubmissionResponse{}, coreerrors.New("SUBMISSION_NOT_SENT", "peserta belum mengirim pekerjaan ini", http.StatusConflict)
	case errors.Is(err, repository.ErrSubmissionStale):
		return dto.TaskSubmissionResponse{}, coreerrors.New("SUBMISSION_CHANGED", "pengumpulan ini berubah sejak Anda membukanya. Muat ulang lalu nilai lagi", http.StatusConflict)
	case err != nil:
		return dto.TaskSubmissionResponse{}, coreerrors.Wrap("SUBMISSION_REVIEW_FAILED", "gagal menyimpan penilaian", http.StatusInternalServerError, err)
	}
	return toTaskSubmissionResponse(saved), nil
}

func (s *Service) scoreFromQuestions(ctx context.Context, submissionID string, given map[string]int) (map[string]int, int, error) {
	sub, err := s.repo.FindTaskSubmissionByID(ctx, submissionID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, 0, coreerrors.New("NOT_FOUND", "pengumpulan tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return nil, 0, coreerrors.Wrap("SUBMISSION_LOOKUP_FAILED", "gagal memuat pengumpulan", http.StatusInternalServerError, err)
	}
	task, err := s.repo.FindBatchTaskByID(ctx, sub.TaskID)
	if err != nil {
		return nil, 0, coreerrors.Wrap("TASK_LOOKUP_FAILED", "gagal memuat tugas/proyek", http.StatusInternalServerError, err)
	}
	scores, total, err := domain.ManualScore(task.Questions, sub.AnswerMap, given)
	if err != nil {
		return nil, 0, coreerrors.New("VALIDATION_ERROR", err.Error(), http.StatusUnprocessableEntity)
	}
	return scores, total, nil
}
