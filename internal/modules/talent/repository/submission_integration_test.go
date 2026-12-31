//go:build integration

package repository_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/talent/domain"
	"zyad.cloud/internal/modules/talent/repository"
	"zyad.cloud/internal/platform/database/testutil"
)

func TestSubmissionReviewLifecycle(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx := context.Background()
	repo := repository.NewPostgresRepository(db)

	exec := func(q string, args ...any) string {
		t.Helper()
		var id string
		if err := db.QueryRow(ctx, q, args...).Scan(&id); err != nil {
			t.Fatalf("setup: %v", err)
		}
		return id
	}
	suffix := time.Now().UTC().Format("20060102150405.000000")
	slug := "it-" + time.Now().UTC().Format("20060102150405")
	userID := exec(`INSERT INTO users (email, name) VALUES ($1, 'Peserta Uji') RETURNING id`, "it-"+suffix+"@example.test")
	batchID := exec(`INSERT INTO talent_batches (slug, title, status, capacity) VALUES ($1, 'Uji', 'open', 5) RETURNING id`, slug)
	t.Cleanup(func() {
		_, _ = db.Exec(ctx, `DELETE FROM talent_batches WHERE id = $1`, batchID)
		_, _ = db.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID)
	})
	if _, err := repo.UpsertApplication(ctx, domain.Application{
		BatchID: batchID, UserID: userID, FullName: "Peserta Uji", Email: "it@example.test", WhatsApp: "6281200000000",
		City: "Bandung", Background: "student", RoleInterest: domain.RoleQA, WeeklyHours: 10,
		Motivation: "uji", ExpectedRateAmount: 100000, ExpectedRateUnit: domain.RateUnitPerProject,
		IsAge18Plus: true, ConsentSelectionData: true, Status: domain.StatusRegistered,
	}); err != nil {
		t.Fatalf("application: %v", err)
	}

	// Only people whose status opens the class phase are expected to hand in class work.
	if _, err := db.Exec(ctx, `UPDATE talent_applications SET status = 'accepted' WHERE batch_id = $1`, batchID); err != nil {
		t.Fatal(err)
	}

	newTask := func(role domain.BatchRoleScope) domain.BatchTask {
		task, err := repo.CreateBatchTask(ctx, domain.BatchTask{
			BatchID: batchID, Kind: domain.TaskKindQuestionnaire, Title: "Kuis", Phase: domain.PhaseClass, RoleScope: role, IsPublished: true,
			Questions: []domain.QuestionnaireQuestion{{Question: "Q", Type: domain.QuestionText, Points: 10}},
			Config:    domain.TaskConfig{ScoringMode: domain.ScoringManual, Layout: domain.LayoutStep},
		})
		if err != nil {
			t.Fatalf("task: %v", err)
		}
		return task
	}
	task := newTask(domain.RoleScopeQA)
	other := newTask(domain.RoleScopeSolutionEngineer)
	if task.Questions[0].ID != "q1" || task.Config.Layout != domain.LayoutStep {
		t.Fatalf("config or id lost: %+v", task)
	}

	sub, err := repo.UpsertTaskSubmission(ctx, domain.TaskSubmission{
		TaskID: task.ID, BatchID: batchID, UserID: userID, Status: domain.SubmissionStatusDraft,
		AnswerMap: domain.AnswerMap{"q1": {"x"}},
	})
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	score := 80
	review := domain.SubmissionReview{SubmissionID: sub.ID, Status: domain.SubmissionStatusGraded, Score: &score, ExpectedUpdatedAt: sub.UpdatedAt, ReviewedAt: time.Now()}
	if _, err := repo.ReviewTaskSubmission(ctx, review, domain.AuditContext{}); !errors.Is(err, repository.ErrSubmissionDraft) {
		t.Fatalf("draft must not be graded: %v", err)
	}

	stale := sub.UpdatedAt
	now := time.Now().UTC()
	sub.Status, sub.SubmittedAt = domain.SubmissionStatusSubmitted, &now
	if sub, err = repo.UpsertTaskSubmission(ctx, sub); err != nil {
		t.Fatalf("submit: %v", err)
	}
	review.ExpectedUpdatedAt = stale
	if _, err := repo.ReviewTaskSubmission(ctx, review, domain.AuditContext{}); !errors.Is(err, repository.ErrSubmissionStale) {
		t.Fatalf("stale review must fail: %v", err)
	}
	review.ExpectedUpdatedAt = sub.UpdatedAt
	graded, err := repo.ReviewTaskSubmission(ctx, review, domain.AuditContext{ActorUserID: userID})
	if err != nil || graded.Score == nil || *graded.Score != 80 {
		t.Fatalf("grade: %+v %v", graded, err)
	}
	if _, err := repo.UpsertTaskSubmission(ctx, sub); !errors.Is(err, repository.ErrAlreadyGraded) {
		t.Fatalf("graded work must not be overwritten: %v", err)
	}

	var audits int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE event = 'talent_submission_reviewed' AND target_id = $1`, sub.ID).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audit rows = %d, %v", audits, err)
	}

	progress, err := repo.ListTaskProgress(ctx, batchID)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range progress {
		want := domain.TaskProgress{TaskID: task.ID, Target: 1, Graded: 1}
		if p.TaskID == other.ID {
			want = domain.TaskProgress{TaskID: other.ID}
		}
		if p != want {
			t.Fatalf("progress = %+v, want %+v", p, want)
		}
	}
	people, err := repo.ListTaskRespondents(ctx, task.ID)
	if err != nil || len(people) != 1 || people[0].Submission == nil {
		t.Fatalf("respondents: %+v %v", people, err)
	}
	if err := repo.DeleteBatchTask(ctx, task.ID); !errors.Is(err, repository.ErrTaskHasSubmissions) {
		t.Fatalf("delete must be refused: %v", err)
	}
	if err := repo.DeleteBatchTask(ctx, other.ID); err != nil {
		t.Fatalf("empty task: %v", err)
	}
}
