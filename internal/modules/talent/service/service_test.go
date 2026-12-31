package service

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/talent/domain"
	"zyad.cloud/internal/modules/talent/dto"
	"zyad.cloud/internal/modules/talent/repository"
)

type fakeRepo struct {
	batch          domain.Batch
	extraBatches   []domain.Batch
	schedules      []domain.BatchSchedule
	tasksByID      map[string]domain.BatchTask
	submissions    map[string]domain.TaskSubmission
	announcements  map[string]domain.BatchAnnouncement
	comments       map[string]domain.BatchAnnouncementComment
	appsByUser     map[string]domain.Application
	appsByID       map[string]domain.Application
	exportedAudits []domain.AuditContext
	deletionAudits []domain.AuditContext
	statusAudits   []domain.AuditContext
	respondents    []domain.TaskRespondent
	reviews        []domain.SubmissionReview
	materialsByID  map[string]domain.BatchMaterial
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		batch: domain.Batch{
			ID:       "batch-1",
			Slug:     "batch-1-zero-to-project",
			Title:    "Bootcamp Zero to Project - Batch 1",
			Status:   domain.BatchStatusOpen,
			Capacity: 20,
		},
		appsByUser: make(map[string]domain.Application),
		appsByID:   make(map[string]domain.Application),
	}
}

func (f *fakeRepo) FindActiveBatch(_ context.Context) (domain.Batch, error) {
	if f.batch.Status != domain.BatchStatusOpen {
		return domain.Batch{}, repository.ErrNotFound
	}
	return f.batch, nil
}
func (f *fakeRepo) FindBatchByID(_ context.Context, id string) (domain.Batch, error) {
	if f.batch.ID == id {
		return f.batch, nil
	}
	for _, b := range f.extraBatches {
		if b.ID == id {
			return b, nil
		}
	}
	return domain.Batch{}, repository.ErrNotFound
}
func (f *fakeRepo) ListBatches(_ context.Context) ([]domain.Batch, error) {
	out := make([]domain.Batch, 0, 1+len(f.extraBatches))
	out = append(out, f.extraBatches...)
	out = append(out, f.batch)
	return out, nil
}
func (f *fakeRepo) CreateBatch(_ context.Context, b domain.Batch) (domain.Batch, error) {
	b.ID = "batch-new"
	return b, nil
}
func (f *fakeRepo) UpdateBatch(_ context.Context, b domain.Batch) (domain.Batch, error) {
	f.batch = b
	return b, nil
}
func (f *fakeRepo) FindApplicationByUserAndBatch(_ context.Context, userID, batchID string) (domain.Application, error) {
	a, ok := f.appsByUser[userID+":"+batchID]
	if !ok {
		return domain.Application{}, repository.ErrNotFound
	}
	return a, nil
}
func (f *fakeRepo) FindLatestApplicationByUser(_ context.Context, userID string) (domain.Application, error) {
	for _, a := range f.appsByUser {
		if a.UserID == userID {
			return a, nil
		}
	}
	return domain.Application{}, repository.ErrNotFound
}
func (f *fakeRepo) ListApplicationsByUser(_ context.Context, userID string) ([]domain.Application, error) {
	var out []domain.Application
	for _, a := range f.appsByUser {
		if a.UserID == userID {
			out = append(out, a)
		}
	}
	return out, nil
}
func (f *fakeRepo) ListDocumentsByUser(_ context.Context, _ string) ([]domain.Document, error) {
	return nil, nil
}
func (f *fakeRepo) CreateDocument(_ context.Context, d domain.Document) (domain.Document, error) {
	d.ID = "doc-1"
	return d, nil
}
func (f *fakeRepo) FindDocumentByIDAndUser(_ context.Context, _, _ string) (domain.Document, error) {
	return domain.Document{}, repository.ErrNotFound
}
func (f *fakeRepo) DeleteDocument(_ context.Context, _, _ string) (domain.Document, error) {
	return domain.Document{}, repository.ErrNotFound
}
func (f *fakeRepo) ListBatchMaterials(_ context.Context, _ string, _ bool) ([]domain.BatchMaterial, error) {
	return nil, nil
}
func (f *fakeRepo) FindBatchMaterialByID(_ context.Context, id string) (domain.BatchMaterial, error) {
	if m, ok := f.materialsByID[id]; ok {
		return m, nil
	}
	return domain.BatchMaterial{}, repository.ErrNotFound
}
func (f *fakeRepo) CreateBatchMaterial(_ context.Context, m domain.BatchMaterial) (domain.BatchMaterial, error) {
	m.ID = "mat-1"
	return m, nil
}
func (f *fakeRepo) UpdateBatchMaterial(_ context.Context, m domain.BatchMaterial) (domain.BatchMaterial, error) {
	return m, nil
}
func (f *fakeRepo) DeleteBatchMaterial(_ context.Context, _ string) (domain.BatchMaterial, error) {
	return domain.BatchMaterial{}, repository.ErrNotFound
}
func (f *fakeRepo) ListBatchTasks(_ context.Context, _ string, _ bool) ([]domain.BatchTask, error) {
	return nil, nil
}
func (f *fakeRepo) FindBatchTaskByID(_ context.Context, id string) (domain.BatchTask, error) {
	if f.tasksByID != nil {
		if t, ok := f.tasksByID[id]; ok {
			return t, nil
		}
	}
	return domain.BatchTask{}, repository.ErrNotFound
}
func (f *fakeRepo) CreateBatchTask(_ context.Context, t domain.BatchTask) (domain.BatchTask, error) {
	t.ID = "task-1"
	return t, nil
}
func (f *fakeRepo) UpdateBatchTask(_ context.Context, t domain.BatchTask) (domain.BatchTask, error) {
	return t, nil
}
func (f *fakeRepo) DeleteBatchTask(_ context.Context, _ string) error {
	return nil
}
func (f *fakeRepo) FindUserDisplayName(_ context.Context, userID string) (string, error) {
	if userID == "admin-1" {
		return "Yulianto Pratama", nil
	}
	return "", nil
}
func (f *fakeRepo) ListBatchAnnouncements(_ context.Context, batchID string, onlyPublished bool, _ string) ([]domain.BatchAnnouncement, error) {
	var out []domain.BatchAnnouncement
	for _, a := range f.announcements {
		if a.BatchID != batchID {
			continue
		}
		if onlyPublished && !a.IsPublished {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}
func (f *fakeRepo) FindBatchAnnouncementByID(_ context.Context, id, _ string) (domain.BatchAnnouncement, error) {
	if f.announcements != nil {
		if a, ok := f.announcements[id]; ok {
			return a, nil
		}
	}
	return domain.BatchAnnouncement{}, repository.ErrNotFound
}
func (f *fakeRepo) CreateBatchAnnouncement(_ context.Context, a domain.BatchAnnouncement) (domain.BatchAnnouncement, error) {
	if f.announcements == nil {
		f.announcements = make(map[string]domain.BatchAnnouncement)
	}
	if a.ID == "" {
		a.ID = "ann-" + string(a.Category)
	}
	f.announcements[a.ID] = a
	return a, nil
}
func (f *fakeRepo) UpdateBatchAnnouncement(_ context.Context, a domain.BatchAnnouncement) (domain.BatchAnnouncement, error) {
	if f.announcements == nil {
		return domain.BatchAnnouncement{}, repository.ErrNotFound
	}
	cur, ok := f.announcements[a.ID]
	if !ok {
		return domain.BatchAnnouncement{}, repository.ErrNotFound
	}
	cur.Category = a.Category
	cur.Title = a.Title
	cur.Body = a.Body
	cur.CodeSnippet = a.CodeSnippet
	cur.CodeLang = a.CodeLang
	cur.Tags = a.Tags
	cur.IsPinned = a.IsPinned
	cur.IsPublished = a.IsPublished
	f.announcements[a.ID] = cur
	return cur, nil
}
func (f *fakeRepo) DeleteBatchAnnouncement(_ context.Context, id string) error {
	if f.announcements != nil {
		delete(f.announcements, id)
	}
	return nil
}
func (f *fakeRepo) CreateBatchAnnouncementComment(_ context.Context, c domain.BatchAnnouncementComment) (domain.BatchAnnouncementComment, error) {
	if f.comments == nil {
		f.comments = make(map[string]domain.BatchAnnouncementComment)
	}
	c.ID = "cmt-1"
	f.comments[c.ID] = c
	return c, nil
}
func (f *fakeRepo) FindBatchAnnouncementCommentByID(_ context.Context, id string) (domain.BatchAnnouncementComment, error) {
	if f.comments != nil {
		if c, ok := f.comments[id]; ok {
			return c, nil
		}
	}
	return domain.BatchAnnouncementComment{}, repository.ErrNotFound
}
func (f *fakeRepo) DeleteBatchAnnouncementComment(_ context.Context, id string) error {
	if f.comments != nil {
		delete(f.comments, id)
	}
	return nil
}
func (f *fakeRepo) ToggleBatchAnnouncementLike(_ context.Context, _, _ string) (bool, int, error) {
	return true, 1, nil
}
func (f *fakeRepo) ToggleBatchAnnouncementBookmark(_ context.Context, _, _ string) (bool, error) {
	return true, nil
}
func (f *fakeRepo) ToggleBatchCommentLike(_ context.Context, _, _ string) (bool, int, error) {
	return true, 1, nil
}
func (f *fakeRepo) ListBatchSchedules(_ context.Context, batchID string, onlyPublished bool) ([]domain.BatchSchedule, error) {
	var out []domain.BatchSchedule
	for _, sc := range f.schedules {
		if sc.BatchID != batchID {
			continue
		}
		if onlyPublished && !sc.IsPublished {
			continue
		}
		out = append(out, sc)
	}
	return out, nil
}
func (f *fakeRepo) FindBatchScheduleByID(_ context.Context, id string) (domain.BatchSchedule, error) {
	for _, sc := range f.schedules {
		if sc.ID == id {
			return sc, nil
		}
	}
	return domain.BatchSchedule{}, repository.ErrNotFound
}
func (f *fakeRepo) CreateBatchSchedule(_ context.Context, s domain.BatchSchedule) (domain.BatchSchedule, error) {
	s.ID = "sched-" + s.Title
	f.schedules = append(f.schedules, s)
	return s, nil
}
func (f *fakeRepo) UpdateBatchSchedule(_ context.Context, s domain.BatchSchedule) (domain.BatchSchedule, error) {
	for i := range f.schedules {
		if f.schedules[i].ID == s.ID {
			f.schedules[i] = s
			return s, nil
		}
	}
	return domain.BatchSchedule{}, repository.ErrNotFound
}
func (f *fakeRepo) DeleteBatchSchedule(_ context.Context, id string) (domain.BatchSchedule, error) {
	for i := range f.schedules {
		if f.schedules[i].ID == id {
			deleted := f.schedules[i]
			f.schedules = append(f.schedules[:i], f.schedules[i+1:]...)
			return deleted, nil
		}
	}
	return domain.BatchSchedule{}, repository.ErrNotFound
}
func (f *fakeRepo) SyncBatchWindowDates(_ context.Context, batchID string, regOpens, regCloses, startsAt, endsAt *time.Time) error {
	if f.batch.ID == batchID {
		f.batch.RegistrationOpensAt = regOpens
		f.batch.RegistrationClosesAt = regCloses
		if startsAt != nil {
			f.batch.StartsAt = startsAt
		}
		if endsAt != nil {
			f.batch.EndsAt = endsAt
		}
	}
	return nil
}
func (f *fakeRepo) ListTaskSubmissionsByBatchAndUser(_ context.Context, batchID, userID string) ([]domain.TaskSubmission, error) {
	var out []domain.TaskSubmission
	for _, s := range f.submissions {
		if s.BatchID == batchID && s.UserID == userID {
			out = append(out, s)
		}
	}
	return out, nil
}
func (f *fakeRepo) FindTaskSubmissionByTaskAndUser(_ context.Context, taskID, userID string) (domain.TaskSubmission, error) {
	if f.submissions != nil {
		if s, ok := f.submissions[taskID+":"+userID]; ok {
			return s, nil
		}
	}
	return domain.TaskSubmission{}, repository.ErrNotFound
}
func (f *fakeRepo) UpsertTaskSubmission(_ context.Context, s domain.TaskSubmission) (domain.TaskSubmission, error) {
	if f.submissions == nil {
		f.submissions = make(map[string]domain.TaskSubmission)
	}
	s.ID = "sub-" + s.TaskID
	f.submissions[s.TaskID+":"+s.UserID] = s
	return s, nil
}
func (f *fakeRepo) FindApplicationByID(_ context.Context, id string) (domain.Application, error) {
	a, ok := f.appsByID[id]
	if !ok {
		return domain.Application{}, repository.ErrNotFound
	}
	return a, nil
}
func (f *fakeRepo) UpsertApplication(_ context.Context, a domain.Application) (domain.Application, error) {
	key := a.UserID + ":" + a.BatchID
	if existing, ok := f.appsByUser[key]; ok {
		a.ID = existing.ID
		a.Status = existing.Status
		a.AdminNotes = existing.AdminNotes
	} else {
		a.ID = "app-" + a.UserID
		a.Status = domain.StatusRegistered
	}
	a.BatchSlug = f.batch.Slug
	a.BatchTitle = f.batch.Title
	a.CreatedAt = time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	a.UpdatedAt = a.CreatedAt
	f.appsByUser[key] = a
	f.appsByID[a.ID] = a
	return a, nil
}
func (f *fakeRepo) UpdateMyApplication(_ context.Context, a domain.Application) (domain.Application, error) {
	f.appsByUser[a.UserID+":"+a.BatchID] = a
	f.appsByID[a.ID] = a
	return a, nil
}
func (f *fakeRepo) RequestDataDeletion(_ context.Context, applicationID, userID string, requestedAt time.Time, audit domain.AuditContext) (domain.Application, error) {
	a, ok := f.appsByID[applicationID]
	if !ok || a.UserID != userID {
		return domain.Application{}, repository.ErrNotFound
	}
	a.DataDeletionRequestedAt = &requestedAt
	f.appsByID[a.ID] = a
	f.appsByUser[a.UserID+":"+a.BatchID] = a
	f.deletionAudits = append(f.deletionAudits, audit)
	return a, nil
}
func (f *fakeRepo) ChangeApplicationStatus(_ context.Context, id string, decide func(domain.Application) (domain.StatusDecision, error), reviewedAt time.Time, audit domain.AuditContext) (domain.Application, domain.StatusDecision, error) {
	a, ok := f.appsByID[id]
	if !ok {
		return domain.Application{}, domain.StatusDecision{}, repository.ErrNotFound
	}
	a.BatchCapacity, a.BatchSeatsTaken = f.batch.Capacity, 0
	for _, other := range f.appsByID {
		if other.BatchID == a.BatchID && other.Status.HoldsSeat() {
			a.BatchSeatsTaken++
		}
	}
	d, err := decide(a)
	if err != nil {
		return domain.Application{}, domain.StatusDecision{}, err
	}
	a.AdminNotes = d.AdminNotes
	if d.Changed {
		a.Status, a.Level, a.Previous = d.Status, d.Level, d.Previous
		a.ReviewedBy, a.ReviewedAt = &audit.ActorUserID, &reviewedAt
	}
	f.appsByID[a.ID] = a
	f.appsByUser[a.UserID+":"+a.BatchID] = a
	f.statusAudits = append(f.statusAudits, audit)
	return a, d, nil
}
func (f *fakeRepo) ListApplications(_ context.Context, _ repository.ListApplicationsFilter) ([]domain.Application, int, domain.ApplicationSummary, error) {
	items := make([]domain.Application, 0, len(f.appsByID))
	for _, a := range f.appsByID {
		items = append(items, a)
	}
	return items, len(items), domain.ApplicationSummary{Total: len(items)}, nil
}
func (f *fakeRepo) ExportApplications(_ context.Context, _ repository.ListApplicationsFilter, audit domain.AuditContext) ([]domain.Application, error) {
	f.exportedAudits = append(f.exportedAudits, audit)
	items := make([]domain.Application, 0, len(f.appsByID))
	for _, a := range f.appsByID {
		items = append(items, a)
	}
	return items, nil
}

type fakeNotifier struct {
	sent []StatusEmailInput
	err  error
}

func (n *fakeNotifier) SendStatusUpdate(_ context.Context, in StatusEmailInput) error {
	n.sent = append(n.sent, in)
	return n.err
}

func validSubmitReq() dto.SubmitApplicationRequest {
	return dto.SubmitApplicationRequest{
		FullName:             "Budi Santoso",
		WhatsApp:             "081234567890",
		City:                 "Purbalingga",
		Background:           "non_tech",
		ExperienceSummary:    "Pernah membuat spreadsheet operasional",
		RoleInterest:         "solution_engineer",
		DeviceSpecs:          "Laptop RAM 8GB, Windows 11, WiFi rumah",
		WeeklyHours:          12,
		Motivation:           "Ingin belajar membangun solusi software untuk klien",
		PortfolioURL:         "https://github.com/budisantoso",
		ExpectedRateAmount:   2500000,
		ExpectedRateUnit:     "per_project",
		RateNotes:            "Terbuka untuk proyek landing page atau modul internal",
		IsAge18Plus:          true,
		ConsentSelectionData: true,
		ConsentClientSharing: true,
	}
}

func TestSubmitMyApplication_ValidationAndIdempotency(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil, "https://talent.zyad.online")

	// Reject per_hour / per_day rate units (only per_project, per_week, per_month allowed).
	badUnit := validSubmitReq()
	badUnit.ExpectedRateUnit = "per_hour"
	if _, err := svc.SubmitMyApplication(context.Background(), "u1", "budi@example.com", badUnit); err == nil {
		t.Fatal("expected error for unsupported rate unit per_hour")
	}

	// Reject under 18.
	underAge := validSubmitReq()
	underAge.IsAge18Plus = false
	if _, err := svc.SubmitMyApplication(context.Background(), "u1", "budi@example.com", underAge); err == nil {
		t.Fatal("expected error when is_age_18_plus is false")
	}

	// Reject missing selection consent.
	noConsent := validSubmitReq()
	noConsent.ConsentSelectionData = false
	if _, err := svc.SubmitMyApplication(context.Background(), "u1", "budi@example.com", noConsent); err == nil {
		t.Fatal("expected error when consent_selection_data is false")
	}

	// Valid submit + duplicate submit stays single row (idempotent).
	first, err := svc.SubmitMyApplication(context.Background(), "u1", "budi@example.com", validSubmitReq())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	secondReq := validSubmitReq()
	secondReq.ExpectedRateAmount = 3000000
	secondReq.ExpectedRateUnit = "per_month"
	second, err := svc.SubmitMyApplication(context.Background(), "u1", "budi@example.com", secondReq)
	if err != nil {
		t.Fatalf("unexpected error on second submit: %v", err)
	}
	if first.ID != second.ID {
		t.Fatalf("duplicate submit created a second id: %s vs %s", first.ID, second.ID)
	}
	if second.ExpectedRateAmount != 3000000 || second.ExpectedRateUnit != "per_month" {
		t.Fatalf("expected updated rate, got %d %s", second.ExpectedRateAmount, second.ExpectedRateUnit)
	}
}

func TestUpdateApplicationStatus_NotifiesAndAudits(t *testing.T) {
	repo := newFakeRepo()
	notifier := &fakeNotifier{}
	svc := New(repo, notifier, "https://talent.zyad.online")

	saved, err := svc.SubmitMyApplication(context.Background(), "u1", "budi@example.com", validSubmitReq())
	if err != nil {
		t.Fatalf("submit failed: %v", err)
	}

	notes := "Kandidat kuat untuk jalur builder"
	res, err := svc.UpdateApplicationStatus(context.Background(), saved.ID, dto.UpdateApplicationStatusRequest{
		Status:     "invited",
		AdminNotes: &notes,
	}, domain.AuditContext{ActorUserID: "super-admin-1", IPAddress: "127.0.0.1"})
	if err != nil {
		t.Fatalf("update status failed: %v", err)
	}
	if res.Application.Status != "invited" || res.Application.AdminNotes != notes {
		t.Fatalf("unexpected updated application: %+v", res.Application)
	}
	if !res.EmailNotified || len(notifier.sent) != 1 {
		t.Fatalf("expected 1 notification email, got notified=%v count=%d", res.EmailNotified, len(notifier.sent))
	}
	if len(repo.statusAudits) != 1 {
		t.Fatalf("expected status audit entry, got %d", len(repo.statusAudits))
	}

	// Verify email error does not fail status update.
	notifier.err = errors.New("smtp timeout")
	res2, err := svc.UpdateApplicationStatus(context.Background(), saved.ID, dto.UpdateApplicationStatusRequest{
		Status: "accepted",
	}, domain.AuditContext{ActorUserID: "super-admin-1"})
	if err != nil {
		t.Fatalf("status update should still succeed on smtp failure: %v", err)
	}
	if res2.EmailNotified || res2.EmailError == "" {
		t.Fatalf("expected EmailNotified=false with EmailError populated, got %+v", res2)
	}
}

func TestExportApplicationsCSV_FormulaInjectionAndAudit(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil, "https://talent.zyad.online")

	req := validSubmitReq()
	req.FullName = "=CMD|' /C calc'!A0"
	req.WhatsApp = "+6281234567890"
	req.RateNotes = "@SUM(A1:A2)"
	req.Motivation = "-malicious"
	if _, err := svc.SubmitMyApplication(context.Background(), "u1", "budi@example.com", req); err != nil {
		t.Fatalf("submit failed: %v", err)
	}

	raw, err := svc.ExportApplicationsCSV(context.Background(), repository.ListApplicationsFilter{}, domain.AuditContext{
		ActorUserID: "super-admin-1",
	})
	if err != nil {
		t.Fatalf("export failed: %v", err)
	}
	if len(repo.exportedAudits) != 1 {
		t.Fatalf("expected 1 export audit entry, got %d", len(repo.exportedAudits))
	}

	rows, err := csv.NewReader(bytes.NewReader(raw)).ReadAll()
	if err != nil {
		t.Fatalf("csv parse failed: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected header + 1 row, got %d rows", len(rows))
	}
	row := rows[1]
	// Index 3=FullName, 5=WhatsApp, 12=RateNotes, 15=Motivation
	if row[3] != "'=CMD|' /C calc'!A0" {
		t.Fatalf("FullName not sanitized: %q", row[3])
	}
	if row[5] != "'+6281234567890" {
		t.Fatalf("WhatsApp not sanitized: %q", row[5])
	}
	if row[12] != "'@SUM(A1:A2)" {
		t.Fatalf("RateNotes not sanitized: %q", row[12])
	}
	if row[15] != "'-malicious" {
		t.Fatalf("Motivation not sanitized: %q", row[15])
	}
}

func TestMyPortalStateMultiBatchScenarioB(t *testing.T) {
	repo := newFakeRepo()
	// Batch 1 is closed and talent failed/rejected in Batch 1 (permanent history).
	repo.batch.Status = domain.BatchStatusClosed
	repo.appsByUser["u1:batch-1"] = domain.Application{
		ID:                 "app-b1",
		BatchID:            "batch-1",
		BatchSlug:          repo.batch.Slug,
		BatchTitle:         repo.batch.Title,
		UserID:             "u1",
		FullName:           "Budi Santoso",
		Email:              "budi@example.com",
		WhatsApp:           "+6281234567890",
		City:               "Kota Bandung, Jawa Barat",
		Background:         domain.BackgroundNonTech,
		RoleInterest:       domain.RoleSolutionEngineer,
		ExpectedRateAmount: 2500000,
		ExpectedRateUnit:   domain.RateUnitPerProject,
		Status:             domain.StatusRejected,
	}
	// Batch 2 is newly open, not yet enrolled.
	repo.extraBatches = []domain.Batch{
		{
			ID:       "batch-2",
			Slug:     "batch-2-zero-to-project",
			Title:    "Bootcamp Zero to Project - Batch 2",
			Status:   domain.BatchStatusOpen,
			Capacity: 25,
		},
	}

	svc := New(repo, nil, "https://talent.zyad.online")
	state, err := svc.MyPortalState(context.Background(), "u1")
	if err != nil {
		t.Fatalf("MyPortalState failed: %v", err)
	}
	if state.ActiveBatch == nil || state.ActiveBatch.ID != "batch-2" {
		t.Fatalf("expected active batch-2, got %+v", state.ActiveBatch)
	}
	if len(state.Batches) != 2 {
		t.Fatalf("expected 2 batches (batch-2 open + batch-1 closed), got %d", len(state.Batches))
	}
	if len(state.Applications) != 1 || state.Applications[0].BatchID != "batch-1" {
		t.Fatalf("expected 1 history application for batch-1, got %+v", state.Applications)
	}
}

func TestSubmitApplicationRejectedWhenRegistrationExpired(t *testing.T) {
	repo := newFakeRepo()
	now := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	opens := now.Add(-10 * 24 * time.Hour)
	closes := now.Add(-1 * time.Hour)
	repo.batch.RegistrationOpensAt = &opens
	repo.batch.RegistrationClosesAt = &closes

	svc := New(repo, nil, "https://talent.zyad.online")
	svc.now = func() time.Time { return now }

	active, err := svc.ActiveBatch(context.Background())
	if err != nil {
		t.Fatalf("ActiveBatch failed: %v", err)
	}
	if active == nil {
		t.Fatalf("expected non-nil active batch metadata")
	}
	if active.IsRegistrationOpen {
		t.Fatalf("expected IsRegistrationOpen=false when RegistrationClosesAt is in the past")
	}
	if active.RegistrationState != "expired" {
		t.Fatalf("expected registration_state=expired, got %q", active.RegistrationState)
	}

	_, err = svc.SubmitMyApplication(context.Background(), "u-late", "late@example.com", dto.SubmitApplicationRequest{
		BatchID:              repo.batch.ID,
		FullName:             "Terlambat",
		WhatsApp:             "+6281234567890",
		City:                 "Kota Jakarta Selatan",
		Background:           string(domain.BackgroundNonTech),
		RoleInterest:         string(domain.RoleSolutionEngineer),
		DeviceSpecs:          "Laptop 8GB",
		WeeklyHours:          10,
		Motivation:           "Ingin belajar",
		ExpectedRateAmount:   2000000,
		ExpectedRateUnit:     string(domain.RateUnitPerProject),
		IsAge18Plus:          true,
		ConsentSelectionData: true,
	})
	if err == nil {
		t.Fatalf("expected error submitting application after registration deadline")
	}
	if !bytes.Contains([]byte(err.Error()), []byte("periode pendaftaran")) {
		t.Fatalf("expected expired registration message, got %v", err)
	}
}

func TestCreateRegistrationScheduleSyncsBatchWindow(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil, "https://talent.zyad.online")
	start := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	end := time.Date(2027, 1, 30, 16, 59, 59, 0, time.UTC)

	created, err := svc.CreateBatchSchedule(context.Background(), repo.batch.ID, "admin-1", dto.UpsertBatchScheduleRequest{
		PhaseKind: string(domain.SchedulePhaseRegistration),
		Title:     "Periode Pendaftaran Batch 1",
		StartsAt:  start,
		EndsAt:    end,
		SortOrder: 1,
	})
	if err != nil {
		t.Fatalf("CreateBatchSchedule failed: %v", err)
	}
	if created.PhaseKind != "registration" {
		t.Fatalf("expected phase_kind=registration, got %q", created.PhaseKind)
	}
	if repo.batch.RegistrationOpensAt == nil || !repo.batch.RegistrationOpensAt.Equal(start) {
		t.Fatalf("expected RegistrationOpensAt=%v, got %v", start, repo.batch.RegistrationOpensAt)
	}
	if repo.batch.RegistrationClosesAt == nil || !repo.batch.RegistrationClosesAt.Equal(end) {
		t.Fatalf("expected RegistrationClosesAt=%v, got %v", end, repo.batch.RegistrationClosesAt)
	}
}

func TestCreateCustomScheduleWithLabel(t *testing.T) {
	repo := newFakeRepo()
	svc := New(repo, nil, "https://talent.zyad.online")
	start := time.Date(2027, 5, 10, 0, 0, 0, 0, time.UTC)
	end := time.Date(2027, 5, 10, 16, 59, 59, 0, time.UTC)

	created, err := svc.CreateBatchSchedule(context.Background(), repo.batch.ID, "admin-1", dto.UpsertBatchScheduleRequest{
		PhaseKind:   string(domain.SchedulePhaseCustom),
		CustomLabel: "  Demo Day  ",
		Title:       "Presentasi Final Proyek Tim",
		StartsAt:    start,
		EndsAt:      end,
		SortOrder:   10,
	})
	if err != nil {
		t.Fatalf("CreateBatchSchedule custom failed: %v", err)
	}
	if created.PhaseKind != "custom" {
		t.Fatalf("expected phase_kind=custom, got %q", created.PhaseKind)
	}
	if created.CustomLabel != "Demo Day" {
		t.Fatalf("expected trimmed custom_label='Demo Day', got %q", created.CustomLabel)
	}
}

func TestUpsertMyTaskSubmissionDraftAndSubmit(t *testing.T) {
	repo := newFakeRepo()
	repo.appsByUser["u1:batch-1"] = domain.Application{
		ID:      "app-1",
		BatchID: "batch-1",
		UserID:  "u1",
		Status:  domain.StatusAccepted,
	}
	repo.tasksByID = map[string]domain.BatchTask{
		"task-1": {
			ID:          "task-1",
			BatchID:     "batch-1",
			Phase:       domain.PhaseClass,
			Kind:        domain.TaskKindAssignment,
			Title:       "Halaman Web Profil Responsif",
			IsPublished: true,
		},
	}

	svc := New(repo, nil, "https://talent.zyad.online")
	draft, err := svc.UpsertMyTaskSubmission(context.Background(), "u1", "task-1", dto.UpsertMyTaskSubmissionRequest{
		Status:   "draft",
		Notes:    "Masih merapikan responsif mobile",
		QAChecks: []bool{true, false},
	})
	if err != nil {
		t.Fatalf("draft save failed: %v", err)
	}
	if draft.Status != "draft" || draft.SubmittedAt != nil {
		t.Fatalf("unexpected draft result: %+v", draft)
	}

	sub, err := svc.UpsertMyTaskSubmission(context.Background(), "u1", "task-1", dto.UpsertMyTaskSubmissionRequest{
		Status:        "submitted",
		SubmissionURL: "https://github.com/example/profile-page",
		DemoURL:       "https://loom.com/share/demo123",
		Notes:         "Sudah selesai seluruh checklist QA",
		QAChecks:      []bool{true, true},
	})
	if err != nil {
		t.Fatalf("submit failed: %v", err)
	}
	if sub.Status != "submitted" || sub.SubmittedAt == nil {
		t.Fatalf("expected submitted status with timestamp, got %+v", sub)
	}
}

func TestUnifiedForumAdminAndTalentWorkflow(t *testing.T) {
	repo := newFakeRepo()
	repo.appsByUser["talent-1:batch-1"] = domain.Application{
		ID:           "app-1",
		BatchID:      "batch-1",
		UserID:       "talent-1",
		FullName:     "Nadia Kusuma",
		RoleInterest: domain.RoleSolutionEngineer,
		Status:       domain.StatusAccepted,
	}
	svc := New(repo, nil, "https://talent.zyad.online")

	// 1. Super Admin posts pinned announcement with tags & code snippet
	ann, err := svc.CreateBatchAnnouncement(context.Background(), "batch-1", "admin-1", dto.UpsertBatchAnnouncementRequest{
		Category:    "pengumuman",
		Title:       "Kickoff Minggu 1 & Panduan SQL",
		Body:        "Pastikan seluruh peserta menyelesaikan Modul 1 sebelum sesi live.",
		CodeSnippet: "SELECT * FROM talent_batches;",
		CodeLang:    "sql",
		Tags:        []string{"#Pengumuman", "wajib-baca", "sql"},
		IsPinned:    true,
	})
	if err != nil {
		t.Fatalf("CreateBatchAnnouncement failed: %v", err)
	}
	if !ann.IsMentor || ann.AuthorName != "Yulianto Pratama" || len(ann.Tags) != 3 {
		t.Fatalf("unexpected announcement metadata: %+v", ann)
	}

	// 2. Talent cannot post as 'pengumuman'
	if _, err := svc.CreateMyForumPost(context.Background(), "talent-1", "batch-1", dto.CreateTalentForumPostRequest{
		Category: "pengumuman",
		Body:     "Mencoba posting sebagai pengumuman resmi",
	}); err == nil {
		t.Fatal("expected talent post with category=pengumuman to be rejected")
	}

	// 3. Talent posts a valid 'tanya_qa' discussion
	post, err := svc.CreateMyForumPost(context.Background(), "talent-1", "batch-1", dto.CreateTalentForumPostRequest{
		Category: "tanya_qa",
		Title:    "Edge case SLA 4 jam",
		Body:     "Apakah perhitungan SLA berhenti di luar jam kerja operasional?",
		Tags:     []string{"qa-checklist"},
	})
	if err != nil {
		t.Fatalf("CreateMyForumPost failed: %v", err)
	}
	if post.IsMentor || post.AuthorName != "Nadia Kusuma" || post.AuthorRole != "Solution Engineer (SA & Builder)" {
		t.Fatalf("unexpected talent post author: %+v", post)
	}

	// 4. Super Admin replies as verified Mentor to talent's post
	cmt, err := svc.CreateForumComment(context.Background(), "admin-1", post.ID, true, dto.CreateForumCommentRequest{
		Body: "Ya, pisahkan skenario jam operasional dan akhir pekan.",
	})
	if err != nil {
		t.Fatalf("CreateForumComment mentor failed: %v", err)
	}
	if !cmt.IsMentor || cmt.AuthorName != "Yulianto Pratama" {
		t.Fatalf("unexpected mentor reply metadata: %+v", cmt)
	}
}

func (f *fakeRepo) FindTaskSubmissionByID(_ context.Context, id string) (domain.TaskSubmission, error) {
	for _, s := range f.submissions {
		if s.ID == id {
			return s, nil
		}
	}
	return domain.TaskSubmission{}, repository.ErrNotFound
}
func (f *fakeRepo) TaskHasFinalSubmissions(_ context.Context, taskID string) (bool, error) {
	for _, s := range f.submissions {
		if s.TaskID == taskID && s.Status != domain.SubmissionStatusDraft {
			return true, nil
		}
	}
	return false, nil
}
func (f *fakeRepo) ListTaskProgress(_ context.Context, _ string) ([]domain.TaskProgress, error) {
	return nil, nil
}
func (f *fakeRepo) ListTaskRespondents(_ context.Context, _ string) ([]domain.TaskRespondent, error) {
	return f.respondents, nil
}
func (f *fakeRepo) ReviewTaskSubmission(_ context.Context, in domain.SubmissionReview, _ domain.AuditContext) (domain.TaskSubmission, error) {
	f.reviews = append(f.reviews, in)
	return domain.TaskSubmission{ID: in.SubmissionID, Status: in.Status, Score: in.Score, QuestionScores: in.QuestionScores}, nil
}
func (f *fakeRepo) LogTaskResponsesExport(_ context.Context, _ string, _ int, a domain.AuditContext) error {
	f.exportedAudits = append(f.exportedAudits, a)
	return nil
}
