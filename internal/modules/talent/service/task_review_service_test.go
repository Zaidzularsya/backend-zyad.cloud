package service

import (
	"context"
	"strings"
	"testing"
	"time"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/modules/talent/domain"
	"zyad.cloud/internal/modules/talent/dto"
)

func quizRepo(mode string) *fakeRepo {
	repo := newFakeRepo()
	repo.appsByUser["u1:batch-1"] = domain.Application{ID: "app-1", BatchID: "batch-1", UserID: "u1", Status: domain.StatusAccepted}
	repo.tasksByID = map[string]domain.BatchTask{"quiz": {
		ID: "quiz", BatchID: "batch-1", Phase: domain.PhaseClass, Kind: domain.TaskKindQuestionnaire, Title: "Kuis", IsPublished: true,
		Config: domain.TaskConfig{ScoringMode: mode},
		Questions: []domain.QuestionnaireQuestion{
			{ID: "a", Question: "HTTP 404?", Type: domain.QuestionSingleChoice, Required: true, Options: []string{"Tidak ditemukan", "Sukses"}, Correct: []string{"Tidak ditemukan"}, Points: 10},
			{ID: "b", Question: "Jelaskan", Type: domain.QuestionTextarea, Points: 10, Rubric: "Menyebut sebab"},
		},
	}}
	return repo
}

func submitQuiz(t *testing.T, repo *fakeRepo) dto.TaskSubmissionResponse {
	t.Helper()
	res, err := New(repo, nil, "").UpsertMyTaskSubmission(context.Background(), "u1", "quiz", dto.UpsertMyTaskSubmissionRequest{
		Status: "submitted", AnswerMap: domain.AnswerMap{"a": {"Tidak ditemukan"}, "b": {"alasan"}},
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	return res
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), code) {
		if ae, ok := err.(*coreerrors.AppError); ok && ae.Code == code {
			return
		}
		t.Fatalf("want %s, got %v", code, err)
	}
}

func TestQuestionnaireScoringModes(t *testing.T) {
	auto := submitQuiz(t, quizRepo(domain.ScoringAuto))
	if auto.Status != "graded" || auto.Score == nil || *auto.Score != 100 {
		t.Fatalf("auto mode grades keyed questions only: %+v", auto)
	}

	repo := quizRepo(domain.ScoringManual)
	manual := submitQuiz(t, repo)
	if manual.Status != "submitted" || manual.QuestionScores != nil {
		t.Fatalf("talent must not see key results before review: %+v", manual)
	}
	for _, s := range repo.submissions {
		if s.QuestionScores["a"] != 10 {
			t.Fatalf("mentor needs the keyed result as starting point: %+v", s)
		}
	}

	if none := submitQuiz(t, quizRepo("")); none.Status != "submitted" || none.Score != nil {
		t.Fatalf("no scoring: %+v", none)
	}
}

func TestClosedQuestionnaireRejectsAnswers(t *testing.T) {
	repo := quizRepo("")
	task := repo.tasksByID["quiz"]
	task.Config.Closed = true
	repo.tasksByID["quiz"] = task
	_, err := New(repo, nil, "").UpsertMyTaskSubmission(context.Background(), "u1", "quiz", dto.UpsertMyTaskSubmissionRequest{Status: "draft"})
	wantCode(t, err, "TASK_CLOSED")
}

func TestReviewRules(t *testing.T) {
	ctx := context.Background()
	repo := newFakeRepo()
	svc := New(repo, nil, "")
	now := time.Now()
	_, err := svc.ReviewTaskSubmission(ctx, "s1", dto.ReviewSubmissionRequest{Status: "graded", UpdatedAt: now}, domain.AuditContext{})
	wantCode(t, err, "VALIDATION_ERROR")
	_, err = svc.ReviewTaskSubmission(ctx, "s1", dto.ReviewSubmissionRequest{Status: "revision_requested", UpdatedAt: now}, domain.AuditContext{})
	wantCode(t, err, "VALIDATION_ERROR")

	score := 80
	if _, err := svc.ReviewTaskSubmission(ctx, "s1", dto.ReviewSubmissionRequest{Status: "revision_requested", Score: &score, MentorFeedback: "perbaiki", UpdatedAt: now}, domain.AuditContext{}); err != nil {
		t.Fatal(err)
	}
	if repo.reviews[0].Score != nil {
		t.Fatal("a revision request must clear the score")
	}
}

func TestResponsesHideDraftContentAndExportIsSafe(t *testing.T) {
	repo := quizRepo("")
	repo.respondents = []domain.TaskRespondent{
		{FullName: "=cmd()", Submission: &domain.TaskSubmission{Status: domain.SubmissionStatusSubmitted, AnswerMap: domain.AnswerMap{"b": {"+1"}}}},
		{FullName: "Draf", Submission: &domain.TaskSubmission{Status: domain.SubmissionStatusDraft, AnswerMap: domain.AnswerMap{"b": {"belum dikirim"}}, Notes: "privat"}},
		{FullName: "Belum"},
	}
	svc := New(repo, nil, "")
	res, err := svc.GetTaskResponses(context.Background(), "quiz")
	if err != nil {
		t.Fatal(err)
	}
	if d := res.Respondents[1].Submission; d.Notes != "" || len(d.AnswerMap) != 0 {
		t.Fatalf("draft content leaked: %+v", d)
	}
	csv, err := svc.ExportTaskResponsesCSV(context.Background(), "quiz", domain.AuditContext{ActorUserID: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	out := string(csv)
	if strings.Contains(out, "belum dikirim") || strings.Contains(out, "\n=cmd") || len(repo.exportedAudits) != 1 {
		t.Fatalf("unsafe export:\n%s", out)
	}
}
