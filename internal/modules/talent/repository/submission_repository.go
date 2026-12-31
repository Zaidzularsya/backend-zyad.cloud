package repository

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/talent/domain"
)

const submissionCols = `s.id, s.task_id, s.batch_id, s.user_id, s.status,
	s.submission_url, s.demo_url, s.notes, s.answers, s.answer_map, s.question_scores, s.qa_checks,
	s.score, s.mentor_feedback, s.submitted_at, s.graded_at, s.created_at, s.updated_at`

// respondentCond decides who is expected to work on task t. Someone who already
// submitted stays listed even if their role or application status changed later.
var respondentCond = `((` + expectedStatusCond() + ` AND (
		t.role_scope = 'all'
		OR (t.role_scope = 'qa' AND a.role_interest = 'qa')
		OR (t.role_scope = 'solution_engineer'
			AND a.role_interest IN ('solution_engineer', 'analyst_coordinator', 'builder'))
	)) OR s.id IS NOT NULL)`

func expectedStatusCond() string {
	var parts []string
	for _, p := range []domain.ProgramPhase{domain.PhaseSelection, domain.PhaseClass, domain.PhaseProject} {
		parts = append(parts, "(t.phase = '"+string(p)+"' AND a.status IN ("+sqlList(domain.StatusesThatSubmit(p))+"))")
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

func scanTaskSubmission(row pgx.Row) (domain.TaskSubmission, error) {
	var s domain.TaskSubmission
	var status string
	var answers, answerMap, scores, checks []byte
	err := row.Scan(
		&s.ID, &s.TaskID, &s.BatchID, &s.UserID, &status,
		&s.SubmissionURL, &s.DemoURL, &s.Notes, &answers, &answerMap, &scores, &checks,
		&s.Score, &s.MentorFeedback, &s.SubmittedAt, &s.GradedAt, &s.CreatedAt, &s.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.TaskSubmission{}, ErrNotFound
	}
	if err != nil {
		return domain.TaskSubmission{}, err
	}
	s.Status = domain.TaskSubmissionStatus(status)
	return s, errors.Join(
		json.Unmarshal(answers, &s.Answers),
		json.Unmarshal(answerMap, &s.AnswerMap),
		json.Unmarshal(scores, &s.QuestionScores),
		json.Unmarshal(checks, &s.QAChecks),
	)
}

func (r *PostgresRepository) ListTaskSubmissionsByBatchAndUser(ctx context.Context, batchID, userID string) ([]domain.TaskSubmission, error) {
	rows, err := r.db.Query(ctx, `
		SELECT `+submissionCols+`
		FROM talent_task_submissions s
		WHERE s.batch_id = $1 AND s.user_id = $2
		ORDER BY s.updated_at DESC`, batchID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []domain.TaskSubmission
	for rows.Next() {
		item, err := scanTaskSubmission(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r *PostgresRepository) FindTaskSubmissionByTaskAndUser(ctx context.Context, taskID, userID string) (domain.TaskSubmission, error) {
	return scanTaskSubmission(r.db.QueryRow(ctx, `
		SELECT `+submissionCols+`
		FROM talent_task_submissions s
		WHERE s.task_id = $1 AND s.user_id = $2`, taskID, userID))
}

func (r *PostgresRepository) FindTaskSubmissionByID(ctx context.Context, id string) (domain.TaskSubmission, error) {
	return scanTaskSubmission(r.db.QueryRow(ctx, `
		SELECT `+submissionCols+` FROM talent_task_submissions s WHERE s.id = $1`, id))
}

// UpsertTaskSubmission never overwrites a graded row, even when the grade lands
// between the service's check and this write.
func (r *PostgresRepository) UpsertTaskSubmission(ctx context.Context, s domain.TaskSubmission) (domain.TaskSubmission, error) {
	if s.Answers == nil {
		s.Answers = []string{}
	}
	if s.AnswerMap == nil {
		s.AnswerMap = domain.AnswerMap{}
	}
	if s.QuestionScores == nil {
		s.QuestionScores = map[string]int{}
	}
	if s.QAChecks == nil {
		s.QAChecks = []bool{}
	}
	answers, err1 := json.Marshal(s.Answers)
	answerMap, err2 := json.Marshal(s.AnswerMap)
	scores, err3 := json.Marshal(s.QuestionScores)
	checks, err4 := json.Marshal(s.QAChecks)
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		return domain.TaskSubmission{}, err
	}
	saved, err := scanTaskSubmission(r.db.QueryRow(ctx, `
		INSERT INTO talent_task_submissions AS s (
			task_id, batch_id, user_id, status, submission_url, demo_url, notes,
			answers, answer_map, question_scores, qa_checks, score, submitted_at, graded_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9::jsonb, $10::jsonb, $11::jsonb, $12, $13, $14)
		ON CONFLICT (task_id, user_id) DO UPDATE SET
			status = EXCLUDED.status,
			submission_url = EXCLUDED.submission_url,
			demo_url = EXCLUDED.demo_url,
			notes = EXCLUDED.notes,
			answers = EXCLUDED.answers,
			answer_map = EXCLUDED.answer_map,
			question_scores = EXCLUDED.question_scores,
			qa_checks = EXCLUDED.qa_checks,
			score = EXCLUDED.score,
			submitted_at = COALESCE(EXCLUDED.submitted_at, s.submitted_at),
			graded_at = EXCLUDED.graded_at,
			updated_at = now()
		WHERE s.status <> 'graded'
		RETURNING `+submissionCols,
		s.TaskID, s.BatchID, s.UserID, string(s.Status), s.SubmissionURL, s.DemoURL, s.Notes,
		string(answers), string(answerMap), string(scores), string(checks), s.Score, s.SubmittedAt, s.GradedAt,
	))
	if errors.Is(err, ErrNotFound) {
		return domain.TaskSubmission{}, ErrAlreadyGraded
	}
	return saved, err
}

func (r *PostgresRepository) TaskHasFinalSubmissions(ctx context.Context, taskID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM talent_task_submissions WHERE task_id = $1 AND status <> 'draft')`,
		taskID).Scan(&ok)
	return ok, err
}

func (r *PostgresRepository) ListTaskProgress(ctx context.Context, batchID string) ([]domain.TaskProgress, error) {
	rows, err := r.db.Query(ctx, `
		SELECT t.id,
		       count(a.id) FILTER (WHERE `+respondentCond+`),
		       count(s.id) FILTER (WHERE s.status = 'draft'),
		       count(s.id) FILTER (WHERE s.status = 'submitted'),
		       count(s.id) FILTER (WHERE s.status = 'revision_requested'),
		       count(s.id) FILTER (WHERE s.status = 'graded')
		FROM talent_batch_tasks t
		LEFT JOIN talent_applications a ON a.batch_id = t.batch_id
		LEFT JOIN talent_task_submissions s ON s.task_id = t.id AND s.user_id = a.user_id
		WHERE t.batch_id = $1
		GROUP BY t.id`, batchID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.TaskProgress, error) {
		var p domain.TaskProgress
		err := row.Scan(&p.TaskID, &p.Target, &p.Draft, &p.Submitted, &p.Revision, &p.Graded)
		return p, err
	})
}

func (r *PostgresRepository) ListTaskRespondents(ctx context.Context, taskID string) ([]domain.TaskRespondent, error) {
	rows, err := r.db.Query(ctx, `
		SELECT a.user_id, a.full_name, a.email, a.role_interest, a.status
		FROM talent_batch_tasks t
		JOIN talent_applications a ON a.batch_id = t.batch_id
		LEFT JOIN talent_task_submissions s ON s.task_id = t.id AND s.user_id = a.user_id
		WHERE t.id = $1 AND `+respondentCond+`
		ORDER BY lower(a.full_name), a.id`, taskID)
	if err != nil {
		return nil, err
	}
	people, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.TaskRespondent, error) {
		var p domain.TaskRespondent
		err := row.Scan(&p.UserID, &p.FullName, &p.Email, &p.RoleInterest, &p.ApplicationStatus)
		return p, err
	})
	if err != nil {
		return nil, err
	}

	subRows, err := r.db.Query(ctx, `
		SELECT `+submissionCols+` FROM talent_task_submissions s WHERE s.task_id = $1`, taskID)
	if err != nil {
		return nil, err
	}
	subs, err := pgx.CollectRows(subRows, func(row pgx.CollectableRow) (domain.TaskSubmission, error) {
		return scanTaskSubmission(row)
	})
	if err != nil {
		return nil, err
	}
	byUser := make(map[string]*domain.TaskSubmission, len(subs))
	for i := range subs {
		byUser[subs[i].UserID] = &subs[i]
	}
	for i := range people {
		people[i].Submission = byUser[people[i].UserID]
	}
	return people, nil
}

func (r *PostgresRepository) ReviewTaskSubmission(ctx context.Context, in domain.SubmissionReview, audit domain.AuditContext) (domain.TaskSubmission, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return domain.TaskSubmission{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	before, err := scanTaskSubmission(tx.QueryRow(ctx, `
		SELECT `+submissionCols+` FROM talent_task_submissions s WHERE s.id = $1 FOR UPDATE`, in.SubmissionID))
	if err != nil {
		return domain.TaskSubmission{}, err
	}
	if before.Status == domain.SubmissionStatusDraft {
		return domain.TaskSubmission{}, ErrSubmissionDraft
	}
	if !before.UpdatedAt.Equal(in.ExpectedUpdatedAt) {
		return domain.TaskSubmission{}, ErrSubmissionStale
	}

	if in.QuestionScores == nil {
		in.QuestionScores = map[string]int{}
	}
	scores, err := json.Marshal(in.QuestionScores)
	if err != nil {
		return domain.TaskSubmission{}, err
	}
	saved, err := scanTaskSubmission(tx.QueryRow(ctx, `
		UPDATE talent_task_submissions s
		SET status = $2, score = $3, mentor_feedback = $4, question_scores = $5::jsonb,
		    graded_at = $6, graded_by = NULLIF($7, '')::uuid, updated_at = now()
		WHERE s.id = $1
		RETURNING `+submissionCols,
		in.SubmissionID, string(in.Status), in.Score, in.Feedback, string(scores),
		in.ReviewedAt.UTC(), audit.ActorUserID,
	))
	if err != nil {
		return domain.TaskSubmission{}, err
	}
	if err := insertAuditTx(ctx, tx, "talent_submission_reviewed", saved.UserID, "talent_task_submission", saved.ID, map[string]any{
		"task_id":       saved.TaskID,
		"batch_id":      saved.BatchID,
		"before_status": string(before.Status),
		"after_status":  string(saved.Status),
		"before_score":  before.Score,
		"after_score":   saved.Score,
	}, audit); err != nil {
		return domain.TaskSubmission{}, err
	}
	return saved, tx.Commit(ctx)
}

func (r *PostgresRepository) LogTaskResponsesExport(ctx context.Context, taskID string, rowCount int, audit domain.AuditContext) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := insertAuditTx(ctx, tx, "talent_task_responses_exported", "", "talent_batch_task", taskID,
		map[string]any{"row_count": rowCount}, audit); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
