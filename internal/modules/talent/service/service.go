package service

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/modules/talent/domain"
	"zyad.cloud/internal/modules/talent/dto"
	"zyad.cloud/internal/modules/talent/repository"
)

const (
	maxExpectedRateIDR int64 = 1_000_000_000 // Rp 1 miliar guard against typos/overflow
)

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

type Repository interface {
	FindActiveBatch(ctx context.Context) (domain.Batch, error)
	FindBatchByID(ctx context.Context, id string) (domain.Batch, error)
	ListBatches(ctx context.Context) ([]domain.Batch, error)
	CreateBatch(ctx context.Context, b domain.Batch) (domain.Batch, error)
	UpdateBatch(ctx context.Context, b domain.Batch) (domain.Batch, error)
	FindApplicationByUserAndBatch(ctx context.Context, userID, batchID string) (domain.Application, error)
	FindLatestApplicationByUser(ctx context.Context, userID string) (domain.Application, error)
	ListApplicationsByUser(ctx context.Context, userID string) ([]domain.Application, error)
	FindApplicationByID(ctx context.Context, id string) (domain.Application, error)
	UpsertApplication(ctx context.Context, a domain.Application) (domain.Application, error)
	UpdateMyApplication(ctx context.Context, a domain.Application) (domain.Application, error)
	RequestDataDeletion(ctx context.Context, applicationID, userID string, requestedAt time.Time, audit domain.AuditContext) (domain.Application, error)
	UpdateApplicationStatus(ctx context.Context, id string, status domain.ApplicationStatus, adminNotes, reviewerID string, reviewedAt time.Time, audit domain.AuditContext) (domain.Application, domain.ApplicationStatus, error)
	ListApplications(ctx context.Context, f repository.ListApplicationsFilter) ([]domain.Application, int, domain.ApplicationSummary, error)
	ExportApplications(ctx context.Context, f repository.ListApplicationsFilter, audit domain.AuditContext) ([]domain.Application, error)
	ListDocumentsByUser(ctx context.Context, userID string) ([]domain.Document, error)
	CreateDocument(ctx context.Context, d domain.Document) (domain.Document, error)
	FindDocumentByIDAndUser(ctx context.Context, id, userID string) (domain.Document, error)
	DeleteDocument(ctx context.Context, id, userID string) (domain.Document, error)

	ListBatchMaterials(ctx context.Context, batchID string, onlyPublished bool) ([]domain.BatchMaterial, error)
	FindBatchMaterialByID(ctx context.Context, id string) (domain.BatchMaterial, error)
	CreateBatchMaterial(ctx context.Context, m domain.BatchMaterial) (domain.BatchMaterial, error)
	UpdateBatchMaterial(ctx context.Context, m domain.BatchMaterial) (domain.BatchMaterial, error)
	DeleteBatchMaterial(ctx context.Context, id string) (domain.BatchMaterial, error)

	ListBatchTasks(ctx context.Context, batchID string, onlyPublished bool) ([]domain.BatchTask, error)
	FindBatchTaskByID(ctx context.Context, id string) (domain.BatchTask, error)
	CreateBatchTask(ctx context.Context, t domain.BatchTask) (domain.BatchTask, error)
	UpdateBatchTask(ctx context.Context, t domain.BatchTask) (domain.BatchTask, error)
	DeleteBatchTask(ctx context.Context, id string) error

	FindUserDisplayName(ctx context.Context, userID string) (string, error)
	ListBatchAnnouncements(ctx context.Context, batchID string, onlyPublished bool, viewerUserID string) ([]domain.BatchAnnouncement, error)
	FindBatchAnnouncementByID(ctx context.Context, id, viewerUserID string) (domain.BatchAnnouncement, error)
	CreateBatchAnnouncement(ctx context.Context, a domain.BatchAnnouncement) (domain.BatchAnnouncement, error)
	UpdateBatchAnnouncement(ctx context.Context, a domain.BatchAnnouncement) (domain.BatchAnnouncement, error)
	DeleteBatchAnnouncement(ctx context.Context, id string) error
	CreateBatchAnnouncementComment(ctx context.Context, c domain.BatchAnnouncementComment) (domain.BatchAnnouncementComment, error)
	FindBatchAnnouncementCommentByID(ctx context.Context, id string) (domain.BatchAnnouncementComment, error)
	DeleteBatchAnnouncementComment(ctx context.Context, id string) error
	ToggleBatchAnnouncementLike(ctx context.Context, announcementID, userID string) (bool, int, error)
	ToggleBatchAnnouncementBookmark(ctx context.Context, announcementID, userID string) (bool, error)
	ToggleBatchCommentLike(ctx context.Context, commentID, userID string) (bool, int, error)

	ListBatchSchedules(ctx context.Context, batchID string, onlyPublished bool) ([]domain.BatchSchedule, error)
	FindBatchScheduleByID(ctx context.Context, id string) (domain.BatchSchedule, error)
	CreateBatchSchedule(ctx context.Context, s domain.BatchSchedule) (domain.BatchSchedule, error)
	UpdateBatchSchedule(ctx context.Context, s domain.BatchSchedule) (domain.BatchSchedule, error)
	DeleteBatchSchedule(ctx context.Context, id string) (domain.BatchSchedule, error)
	SyncBatchWindowDates(ctx context.Context, batchID string, regOpens, regCloses, startsAt, endsAt *time.Time) error

	ListTaskSubmissionsByBatchAndUser(ctx context.Context, batchID, userID string) ([]domain.TaskSubmission, error)
	FindTaskSubmissionByTaskAndUser(ctx context.Context, taskID, userID string) (domain.TaskSubmission, error)
	UpsertTaskSubmission(ctx context.Context, s domain.TaskSubmission) (domain.TaskSubmission, error)
}

type StatusEmailInput struct {
	To         string
	FullName   string
	BatchTitle string
	Status     domain.ApplicationStatus
	PortalURL  string
}

type StatusNotifier interface {
	SendStatusUpdate(ctx context.Context, in StatusEmailInput) error
}

type Service struct {
	repo       Repository
	notifier   StatusNotifier
	docStorage DocumentStorage
	portalURL  string
	now        func() time.Time
}

func New(repo Repository, notifier StatusNotifier, portalURL string) *Service {
	return &Service{
		repo:      repo,
		notifier:  notifier,
		portalURL: strings.TrimRight(strings.TrimSpace(portalURL), "/"),
		now:       time.Now,
	}
}

func (s *Service) ActiveBatch(ctx context.Context) (*dto.PublicBatchResponse, error) {
	b, err := s.repo.FindActiveBatch(ctx)
	if errors.Is(err, repository.ErrNotFound) {
		all, lerr := s.repo.ListBatches(ctx)
		if lerr != nil {
			return nil, coreerrors.Wrap("TALENT_BATCH_LOOKUP_FAILED", "failed to load active batch", http.StatusInternalServerError, lerr)
		}
		found := false
		for _, item := range all {
			if item.Status != domain.BatchStatusDraft {
				b = item
				found = true
				break
			}
		}
		if !found {
			return nil, nil
		}
	} else if err != nil {
		return nil, coreerrors.Wrap("TALENT_BATCH_LOOKUP_FAILED", "failed to load active batch", http.StatusInternalServerError, err)
	}
	out := toPublicBatch(b, s.now().UTC())
	return &out, nil
}

func (s *Service) MyPortalState(ctx context.Context, userID string) (dto.MyPortalStateResponse, error) {
	resp := dto.MyPortalStateResponse{
		Batches:      make([]dto.PublicBatchResponse, 0),
		Applications: make([]dto.MyApplicationResponse, 0),
	}

	userApps, err := s.repo.ListApplicationsByUser(ctx, userID)
	if err != nil {
		return resp, coreerrors.Wrap("TALENT_APPLICATION_LOOKUP_FAILED", "failed to load user applications", http.StatusInternalServerError, err)
	}
	appliedBatchIDs := make(map[string]struct{}, len(userApps))
	for _, a := range userApps {
		appliedBatchIDs[a.BatchID] = struct{}{}
		resp.Applications = append(resp.Applications, toMyApplication(a))
	}

	allBatches, err := s.repo.ListBatches(ctx)
	if err != nil {
		return resp, coreerrors.Wrap("TALENT_BATCH_LOOKUP_FAILED", "failed to load batches", http.StatusInternalServerError, err)
	}
	now := s.now().UTC()
	for _, b := range allBatches {
		_, hasApplied := appliedBatchIDs[b.ID]
		if b.Status == domain.BatchStatusDraft && !hasApplied {
			continue
		}
		pb := toPublicBatch(b, now)
		resp.Batches = append(resp.Batches, pb)
		if resp.ActiveBatch == nil && b.Status == domain.BatchStatusOpen {
			copyPB := pb
			resp.ActiveBatch = &copyPB
		}
	}

	if resp.ActiveBatch != nil {
		for i := range resp.Applications {
			if resp.Applications[i].BatchID == resp.ActiveBatch.ID {
				copyApp := resp.Applications[i]
				resp.Application = &copyApp
				return resp, nil
			}
		}
	}
	if len(resp.Applications) > 0 {
		copyApp := resp.Applications[0]
		resp.Application = &copyApp
	}
	return resp, nil
}

func (s *Service) SubmitMyApplication(ctx context.Context, userID, userEmail string, req dto.SubmitApplicationRequest) (dto.MyApplicationResponse, error) {
	if !req.IsAge18Plus {
		return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "pendaftar wajib berusia 18 tahun ke atas", http.StatusUnprocessableEntity)
	}
	if !req.ConsentSelectionData {
		return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "persetujuan pemrosesan data seleksi wajib dicentang", http.StatusUnprocessableEntity)
	}

	bg := domain.Background(strings.TrimSpace(req.Background))
	if !bg.Valid() {
		return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "latar belakang tidak valid", http.StatusUnprocessableEntity)
	}
	role := domain.RoleInterest(strings.TrimSpace(req.RoleInterest))
	if role == "" {
		role = domain.RoleSolutionEngineer
	}
	if !role.Valid() {
		return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "minat peran tidak valid", http.StatusUnprocessableEntity)
	}
	rateUnit := domain.RateUnit(strings.TrimSpace(req.ExpectedRateUnit))
	if !rateUnit.Valid() {
		return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "satuan harapan rate harus per_project, per_week, atau per_month", http.StatusUnprocessableEntity)
	}
	if req.ExpectedRateAmount <= 0 || req.ExpectedRateAmount > maxExpectedRateIDR {
		return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "nominal harapan rate harus lebih dari 0 dan wajar", http.StatusUnprocessableEntity)
	}
	if req.WeeklyHours < 1 || req.WeeklyHours > 80 {
		return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "jam luang per minggu harus antara 1 sampai 80 jam", http.StatusUnprocessableEntity)
	}
	portfolio, err := normalizePortfolioURL(req.PortfolioURL)
	if err != nil {
		return dto.MyApplicationResponse{}, err
	}

	var batch domain.Batch
	if strings.TrimSpace(req.BatchID) != "" {
		batch, err = s.repo.FindBatchByID(ctx, strings.TrimSpace(req.BatchID))
	} else {
		batch, err = s.repo.FindActiveBatch(ctx)
	}
	if errors.Is(err, repository.ErrNotFound) {
		return dto.MyApplicationResponse{}, coreerrors.New("TALENT_BATCH_CLOSED", "belum ada batch pendaftaran yang sedang dibuka", http.StatusConflict)
	}
	if err != nil {
		return dto.MyApplicationResponse{}, coreerrors.Wrap("TALENT_BATCH_LOOKUP_FAILED", "failed to load batch", http.StatusInternalServerError, err)
	}
	if batch.Status != domain.BatchStatusOpen {
		return dto.MyApplicationResponse{}, coreerrors.New("TALENT_BATCH_CLOSED", "pendaftaran untuk batch ini sudah ditutup", http.StatusConflict)
	}

	// Prevent overwriting a record that has already moved past initial review via POST.
	existing, err := s.repo.FindApplicationByUserAndBatch(ctx, userID, batch.ID)
	if err == nil && existing.Status != domain.StatusRegistered {
		return dto.MyApplicationResponse{}, coreerrors.New("TALENT_APPLICATION_LOCKED", "pendaftaran Anda sedang dalam proses seleksi; gunakan pembaruan profil untuk mengubah kontak atau harapan rate", http.StatusConflict)
	}
	if err != nil && !errors.Is(err, repository.ErrNotFound) {
		return dto.MyApplicationResponse{}, coreerrors.Wrap("TALENT_APPLICATION_LOOKUP_FAILED", "failed to check existing application", http.StatusInternalServerError, err)
	}

	now := s.now().UTC()
	if errors.Is(err, repository.ErrNotFound) {
		isOpen, regState := batch.RegistrationWindowState(now)
		if !isOpen {
			switch regState {
			case "expired":
				return dto.MyApplicationResponse{}, coreerrors.New("TALENT_REGISTRATION_EXPIRED", "periode pendaftaran untuk batch ini telah ditutup", http.StatusConflict)
			case "upcoming":
				return dto.MyApplicationResponse{}, coreerrors.New("TALENT_REGISTRATION_NOT_OPEN_YET", "periode pendaftaran untuk batch ini belum dibuka", http.StatusConflict)
			default:
				return dto.MyApplicationResponse{}, coreerrors.New("TALENT_BATCH_CLOSED", "pendaftaran untuk batch ini sudah ditutup", http.StatusConflict)
			}
		}
	}

	var clientConsentAt *time.Time
	if req.ConsentClientSharing {
		t := now
		clientConsentAt = &t
	}

	saved, err := s.repo.UpsertApplication(ctx, domain.Application{
		BatchID:                batch.ID,
		UserID:                 userID,
		FullName:               strings.TrimSpace(req.FullName),
		Email:                  strings.ToLower(strings.TrimSpace(userEmail)),
		WhatsApp:               strings.TrimSpace(req.WhatsApp),
		City:                   strings.TrimSpace(req.City),
		Background:             bg,
		ExperienceSummary:      strings.TrimSpace(req.ExperienceSummary),
		RoleInterest:           role,
		DeviceSpecs:            strings.TrimSpace(req.DeviceSpecs),
		WeeklyHours:            req.WeeklyHours,
		Motivation:             strings.TrimSpace(req.Motivation),
		PortfolioURL:           portfolio,
		ExpectedRateAmount:     req.ExpectedRateAmount,
		ExpectedRateUnit:       rateUnit,
		RateNotes:              strings.TrimSpace(req.RateNotes),
		IsAge18Plus:            true,
		ConsentSelectionData:   true,
		ConsentSelectionAt:     now,
		ConsentClientSharing:   req.ConsentClientSharing,
		ConsentClientSharingAt: clientConsentAt,
	})
	if err != nil {
		return dto.MyApplicationResponse{}, coreerrors.Wrap("TALENT_APPLICATION_SAVE_FAILED", "gagal menyimpan pendaftaran", http.StatusInternalServerError, err)
	}
	return toMyApplication(saved), nil
}

func (s *Service) UpdateMyApplication(ctx context.Context, userID string, req dto.UpdateMyApplicationRequest) (dto.MyApplicationResponse, error) {
	current, err := s.repo.FindLatestApplicationByUser(ctx, userID)
	if errors.Is(err, repository.ErrNotFound) {
		return dto.MyApplicationResponse{}, coreerrors.New("TALENT_APPLICATION_NOT_FOUND", "pendaftaran belum ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.MyApplicationResponse{}, coreerrors.Wrap("TALENT_APPLICATION_LOOKUP_FAILED", "failed to load application", http.StatusInternalServerError, err)
	}

	if req.FullName != nil {
		v := strings.TrimSpace(*req.FullName)
		if v == "" {
			return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "nama lengkap wajib diisi", http.StatusUnprocessableEntity)
		}
		current.FullName = v
	}
	if req.WhatsApp != nil {
		v := strings.TrimSpace(*req.WhatsApp)
		if v == "" {
			return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "nomor WhatsApp wajib diisi", http.StatusUnprocessableEntity)
		}
		current.WhatsApp = v
	}
	if req.City != nil {
		v := strings.TrimSpace(*req.City)
		if v == "" {
			return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "kota wajib diisi", http.StatusUnprocessableEntity)
		}
		current.City = v
	}
	if req.Background != nil {
		bg := domain.Background(strings.TrimSpace(*req.Background))
		if !bg.Valid() {
			return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "latar belakang tidak valid", http.StatusUnprocessableEntity)
		}
		current.Background = bg
	}
	if req.ExperienceSummary != nil {
		current.ExperienceSummary = strings.TrimSpace(*req.ExperienceSummary)
	}
	if req.RoleInterest != nil {
		role := domain.RoleInterest(strings.TrimSpace(*req.RoleInterest))
		if !role.Valid() {
			return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "minat peran tidak valid", http.StatusUnprocessableEntity)
		}
		current.RoleInterest = role
	}
	if req.DeviceSpecs != nil {
		v := strings.TrimSpace(*req.DeviceSpecs)
		if v == "" {
			return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "spesifikasi perangkat wajib diisi", http.StatusUnprocessableEntity)
		}
		current.DeviceSpecs = v
	}
	if req.WeeklyHours != nil {
		if *req.WeeklyHours < 1 || *req.WeeklyHours > 80 {
			return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "jam luang per minggu harus antara 1 sampai 80 jam", http.StatusUnprocessableEntity)
		}
		current.WeeklyHours = *req.WeeklyHours
	}
	if req.Motivation != nil {
		v := strings.TrimSpace(*req.Motivation)
		if v == "" {
			return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "alasan ikut wajib diisi", http.StatusUnprocessableEntity)
		}
		current.Motivation = v
	}
	if req.PortfolioURL != nil {
		portfolio, perr := normalizePortfolioURL(*req.PortfolioURL)
		if perr != nil {
			return dto.MyApplicationResponse{}, perr
		}
		current.PortfolioURL = portfolio
	}
	if req.ExpectedRateAmount != nil {
		if *req.ExpectedRateAmount <= 0 || *req.ExpectedRateAmount > maxExpectedRateIDR {
			return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "nominal harapan rate harus lebih dari 0 dan wajar", http.StatusUnprocessableEntity)
		}
		current.ExpectedRateAmount = *req.ExpectedRateAmount
	}
	if req.ExpectedRateUnit != nil {
		unit := domain.RateUnit(strings.TrimSpace(*req.ExpectedRateUnit))
		if !unit.Valid() {
			return dto.MyApplicationResponse{}, coreerrors.New("VALIDATION_ERROR", "satuan harapan rate harus per_project, per_week, atau per_month", http.StatusUnprocessableEntity)
		}
		current.ExpectedRateUnit = unit
	}
	if req.RateNotes != nil {
		current.RateNotes = strings.TrimSpace(*req.RateNotes)
	}
	if req.ConsentClientSharing != nil {
		current.ConsentClientSharing = *req.ConsentClientSharing
		if current.ConsentClientSharing && current.ConsentClientSharingAt == nil {
			t := s.now().UTC()
			current.ConsentClientSharingAt = &t
		}
		if !current.ConsentClientSharing {
			current.ConsentClientSharingAt = nil
		}
	}

	updated, err := s.repo.UpdateMyApplication(ctx, current)
	if err != nil {
		return dto.MyApplicationResponse{}, coreerrors.Wrap("TALENT_APPLICATION_UPDATE_FAILED", "gagal memperbarui pendaftaran", http.StatusInternalServerError, err)
	}
	return toMyApplication(updated), nil
}

func (s *Service) RequestMyDataDeletion(ctx context.Context, userID string, audit domain.AuditContext) (dto.MyApplicationResponse, error) {
	current, err := s.repo.FindLatestApplicationByUser(ctx, userID)
	if errors.Is(err, repository.ErrNotFound) {
		return dto.MyApplicationResponse{}, coreerrors.New("TALENT_APPLICATION_NOT_FOUND", "pendaftaran belum ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.MyApplicationResponse{}, coreerrors.Wrap("TALENT_APPLICATION_LOOKUP_FAILED", "failed to load application", http.StatusInternalServerError, err)
	}
	updated, err := s.repo.RequestDataDeletion(ctx, current.ID, userID, s.now().UTC(), audit)
	if err != nil {
		return dto.MyApplicationResponse{}, coreerrors.Wrap("TALENT_DELETION_REQUEST_FAILED", "gagal mencatat permintaan hapus data", http.StatusInternalServerError, err)
	}
	return toMyApplication(updated), nil
}

// --- Super Admin methods ---

func (s *Service) ListBatches(ctx context.Context) ([]dto.AdminBatchResponse, error) {
	items, err := s.repo.ListBatches(ctx)
	if err != nil {
		return nil, coreerrors.Wrap("TALENT_BATCH_LIST_FAILED", "failed to list batches", http.StatusInternalServerError, err)
	}
	now := s.now().UTC()
	out := make([]dto.AdminBatchResponse, 0, len(items))
	for _, b := range items {
		out = append(out, toAdminBatch(b, now))
	}
	return out, nil
}

func (s *Service) CreateBatch(ctx context.Context, actorUserID string, req dto.CreateBatchRequest) (dto.AdminBatchResponse, error) {
	slug := strings.ToLower(strings.TrimSpace(req.Slug))
	if !slugPattern.MatchString(slug) {
		return dto.AdminBatchResponse{}, coreerrors.New("VALIDATION_ERROR", "slug hanya boleh huruf kecil, angka, dan tanda hubung", http.StatusUnprocessableEntity)
	}
	status := domain.BatchStatus(strings.TrimSpace(req.Status))
	if status == "" {
		status = domain.BatchStatusDraft
	}
	if !status.Valid() {
		return dto.AdminBatchResponse{}, coreerrors.New("VALIDATION_ERROR", "status batch tidak valid", http.StatusUnprocessableEntity)
	}
	actor := strings.TrimSpace(actorUserID)
	var createdBy *string
	if actor != "" {
		createdBy = &actor
	}
	saved, err := s.repo.CreateBatch(ctx, domain.Batch{
		Slug:                 slug,
		Title:                strings.TrimSpace(req.Title),
		Description:          strings.TrimSpace(req.Description),
		Status:               status,
		Capacity:             req.Capacity,
		RegistrationOpensAt:  req.RegistrationOpensAt,
		RegistrationClosesAt: req.RegistrationClosesAt,
		StartsAt:             req.StartsAt,
		EndsAt:               req.EndsAt,
		CreatedBy:            createdBy,
	})
	if errors.Is(err, repository.ErrSlugConflict) {
		return dto.AdminBatchResponse{}, coreerrors.New("TALENT_BATCH_SLUG_EXISTS", "slug batch sudah dipakai", http.StatusConflict)
	}
	if err != nil {
		return dto.AdminBatchResponse{}, coreerrors.Wrap("TALENT_BATCH_CREATE_FAILED", "gagal membuat batch", http.StatusInternalServerError, err)
	}
	return toAdminBatch(saved, s.now().UTC()), nil
}

func (s *Service) UpdateBatch(ctx context.Context, id string, req dto.UpdateBatchRequest) (dto.AdminBatchResponse, error) {
	current, err := s.repo.FindBatchByID(ctx, id)
	if errors.Is(err, repository.ErrNotFound) {
		return dto.AdminBatchResponse{}, coreerrors.New("TALENT_BATCH_NOT_FOUND", "batch tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.AdminBatchResponse{}, coreerrors.Wrap("TALENT_BATCH_LOOKUP_FAILED", "failed to load batch", http.StatusInternalServerError, err)
	}
	if req.Title != nil {
		v := strings.TrimSpace(*req.Title)
		if v == "" {
			return dto.AdminBatchResponse{}, coreerrors.New("VALIDATION_ERROR", "judul batch wajib diisi", http.StatusUnprocessableEntity)
		}
		current.Title = v
	}
	if req.Description != nil {
		current.Description = strings.TrimSpace(*req.Description)
	}
	if req.Status != nil {
		st := domain.BatchStatus(strings.TrimSpace(*req.Status))
		if !st.Valid() {
			return dto.AdminBatchResponse{}, coreerrors.New("VALIDATION_ERROR", "status batch tidak valid", http.StatusUnprocessableEntity)
		}
		current.Status = st
	}
	if req.Capacity != nil {
		current.Capacity = *req.Capacity
	}
	if req.RegistrationOpensAt != nil {
		current.RegistrationOpensAt = req.RegistrationOpensAt
	}
	if req.RegistrationClosesAt != nil {
		current.RegistrationClosesAt = req.RegistrationClosesAt
	}
	if req.StartsAt != nil {
		current.StartsAt = req.StartsAt
	}
	if req.EndsAt != nil {
		current.EndsAt = req.EndsAt
	}

	updated, err := s.repo.UpdateBatch(ctx, current)
	if err != nil {
		return dto.AdminBatchResponse{}, coreerrors.Wrap("TALENT_BATCH_UPDATE_FAILED", "gagal memperbarui batch", http.StatusInternalServerError, err)
	}
	return toAdminBatch(updated, s.now().UTC()), nil
}

func (s *Service) ListApplications(ctx context.Context, f repository.ListApplicationsFilter) (dto.AdminApplicationListResponse, error) {
	if f.Page <= 0 {
		f.Page = 1
	}
	if f.PerPage <= 0 {
		f.PerPage = 20
	}
	if f.PerPage > 100 {
		f.PerPage = 100
	}
	items, total, summary, err := s.repo.ListApplications(ctx, f)
	if err != nil {
		return dto.AdminApplicationListResponse{}, coreerrors.Wrap("TALENT_APPLICATION_LIST_FAILED", "failed to list applications", http.StatusInternalServerError, err)
	}
	respItems := make([]dto.AdminApplicationResponse, 0, len(items))
	for _, a := range items {
		respItems = append(respItems, toAdminApplication(a))
	}
	return dto.AdminApplicationListResponse{
		Items: respItems,
		Summary: dto.AdminApplicationSummaryResponse{
			Total:      summary.Total,
			Registered: summary.Registered,
			Invited:    summary.Invited,
			Accepted:   summary.Accepted,
			Waitlisted: summary.Waitlisted,
			Rejected:   summary.Rejected,
		},
		Total:   total,
		Page:    f.Page,
		PerPage: f.PerPage,
	}, nil
}

func (s *Service) GetApplication(ctx context.Context, id string) (dto.AdminApplicationResponse, error) {
	app, err := s.repo.FindApplicationByID(ctx, id)
	if errors.Is(err, repository.ErrNotFound) {
		return dto.AdminApplicationResponse{}, coreerrors.New("TALENT_APPLICATION_NOT_FOUND", "pendaftaran tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.AdminApplicationResponse{}, coreerrors.Wrap("TALENT_APPLICATION_LOOKUP_FAILED", "failed to load application", http.StatusInternalServerError, err)
	}
	return toAdminApplication(app), nil
}

func (s *Service) UpdateApplicationStatus(ctx context.Context, id string, req dto.UpdateApplicationStatusRequest, audit domain.AuditContext) (dto.UpdateApplicationStatusResponse, error) {
	st := domain.ApplicationStatus(strings.TrimSpace(req.Status))
	if !st.Valid() {
		return dto.UpdateApplicationStatusResponse{}, coreerrors.New("VALIDATION_ERROR", "status pendaftaran tidak valid", http.StatusUnprocessableEntity)
	}
	current, err := s.repo.FindApplicationByID(ctx, id)
	if errors.Is(err, repository.ErrNotFound) {
		return dto.UpdateApplicationStatusResponse{}, coreerrors.New("TALENT_APPLICATION_NOT_FOUND", "pendaftaran tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.UpdateApplicationStatusResponse{}, coreerrors.Wrap("TALENT_APPLICATION_LOOKUP_FAILED", "failed to load application", http.StatusInternalServerError, err)
	}

	notes := current.AdminNotes
	if req.AdminNotes != nil {
		notes = strings.TrimSpace(*req.AdminNotes)
	}
	updated, prevStatus, err := s.repo.UpdateApplicationStatus(ctx, id, st, notes, audit.ActorUserID, s.now().UTC(), audit)
	if errors.Is(err, repository.ErrNotFound) {
		return dto.UpdateApplicationStatusResponse{}, coreerrors.New("TALENT_APPLICATION_NOT_FOUND", "pendaftaran tidak ditemukan", http.StatusNotFound)
	}
	if err != nil {
		return dto.UpdateApplicationStatusResponse{}, coreerrors.Wrap("TALENT_STATUS_UPDATE_FAILED", "gagal memperbarui status pendaftaran", http.StatusInternalServerError, err)
	}

	out := dto.UpdateApplicationStatusResponse{
		Application: toAdminApplication(updated),
	}
	shouldNotify := prevStatus != st
	if req.NotifyEmail != nil {
		shouldNotify = *req.NotifyEmail
	}
	if shouldNotify && s.notifier != nil && strings.TrimSpace(updated.Email) != "" {
		if nerr := s.notifier.SendStatusUpdate(ctx, StatusEmailInput{
			To:         updated.Email,
			FullName:   updated.FullName,
			BatchTitle: updated.BatchTitle,
			Status:     updated.Status,
			PortalURL:  s.portalURL + "/app/talent/status",
		}); nerr != nil {
			out.EmailError = nerr.Error()
		} else {
			out.EmailNotified = true
		}
	}
	return out, nil
}

func (s *Service) ExportApplicationsCSV(ctx context.Context, f repository.ListApplicationsFilter, audit domain.AuditContext) ([]byte, error) {
	items, err := s.repo.ExportApplications(ctx, f, audit)
	if err != nil {
		return nil, coreerrors.Wrap("TALENT_EXPORT_FAILED", "gagal mengekspor data pendaftar", http.StatusInternalServerError, err)
	}

	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	header := []string{
		"ID", "Batch", "Status", "Nama Lengkap", "Email", "WhatsApp", "Kota",
		"Latar Belakang", "Minat Peran", "Jam Luang/Minggu",
		"Harapan Rate (Rp)", "Satuan Rate", "Catatan Rate",
		"Perangkat", "Ringkasan Pengalaman", "Alasan Ikut", "Portofolio",
		"Persetujuan Penawaran Klien", "Catatan Admin", "Permintaan Hapus Data", "Tanggal Daftar (UTC)",
	}
	if err := w.Write(header); err != nil {
		return nil, err
	}

	for _, a := range items {
		delReq := ""
		if a.DataDeletionRequestedAt != nil {
			delReq = a.DataDeletionRequestedAt.UTC().Format(time.RFC3339)
		}
		clientConsent := "Tidak"
		if a.ConsentClientSharing {
			clientConsent = "Ya"
		}
		row := []string{
			domain.SanitizeCSVCell(a.ID),
			domain.SanitizeCSVCell(a.BatchTitle),
			domain.SanitizeCSVCell(string(a.Status)),
			domain.SanitizeCSVCell(a.FullName),
			domain.SanitizeCSVCell(a.Email),
			domain.SanitizeCSVCell(a.WhatsApp),
			domain.SanitizeCSVCell(a.City),
			domain.SanitizeCSVCell(string(a.Background)),
			domain.SanitizeCSVCell(string(a.RoleInterest)),
			strconv.Itoa(a.WeeklyHours),
			strconv.FormatInt(a.ExpectedRateAmount, 10),
			domain.SanitizeCSVCell(a.ExpectedRateUnit.LabelID()),
			domain.SanitizeCSVCell(a.RateNotes),
			domain.SanitizeCSVCell(a.DeviceSpecs),
			domain.SanitizeCSVCell(a.ExperienceSummary),
			domain.SanitizeCSVCell(a.Motivation),
			domain.SanitizeCSVCell(a.PortfolioURL),
			clientConsent,
			domain.SanitizeCSVCell(a.AdminNotes),
			delReq,
			a.CreatedAt.UTC().Format(time.RFC3339),
		}
		if err := w.Write(row); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func normalizePortfolioURL(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", coreerrors.New("VALIDATION_ERROR", "tautan portofolio harus diawali http:// atau https://", http.StatusUnprocessableEntity)
	}
	return v, nil
}

func toPublicBatch(b domain.Batch, now time.Time) dto.PublicBatchResponse {
	isOpen, regState := b.RegistrationWindowState(now)
	return dto.PublicBatchResponse{
		ID:                   b.ID,
		Slug:                 b.Slug,
		Title:                b.Title,
		Description:          b.Description,
		Status:               string(b.Status),
		Capacity:             b.Capacity,
		RegistrationOpensAt:  b.RegistrationOpensAt,
		RegistrationClosesAt: b.RegistrationClosesAt,
		StartsAt:             b.StartsAt,
		EndsAt:               b.EndsAt,
		IsRegistrationOpen:   isOpen,
		RegistrationState:    regState,
	}
}

func toAdminBatch(b domain.Batch, now time.Time) dto.AdminBatchResponse {
	counts := make(map[string]int, len(b.StatusCounts))
	for k, v := range b.StatusCounts {
		counts[string(k)] = v
	}
	isOpen, regState := b.RegistrationWindowState(now)
	return dto.AdminBatchResponse{
		ID:                   b.ID,
		Slug:                 b.Slug,
		Title:                b.Title,
		Description:          b.Description,
		Status:               string(b.Status),
		Capacity:             b.Capacity,
		RegistrationOpensAt:  b.RegistrationOpensAt,
		RegistrationClosesAt: b.RegistrationClosesAt,
		StartsAt:             b.StartsAt,
		EndsAt:               b.EndsAt,
		ApplicationCount:     b.ApplicationCount,
		StatusCounts:         counts,
		MaterialCount:        b.MaterialCount,
		TaskCount:            b.TaskCount,
		AnnouncementCount:    b.AnnouncementCount,
		ScheduleCount:        b.ScheduleCount,
		IsRegistrationOpen:   isOpen,
		RegistrationState:    regState,
		CreatedAt:            b.CreatedAt,
		UpdatedAt:            b.UpdatedAt,
	}
}

func toMyApplication(a domain.Application) dto.MyApplicationResponse {
	return dto.MyApplicationResponse{
		ID:                      a.ID,
		BatchID:                 a.BatchID,
		BatchSlug:               a.BatchSlug,
		BatchTitle:              a.BatchTitle,
		FullName:                a.FullName,
		Email:                   a.Email,
		WhatsApp:                a.WhatsApp,
		City:                    a.City,
		Background:              string(a.Background),
		ExperienceSummary:       a.ExperienceSummary,
		RoleInterest:            string(a.RoleInterest),
		DeviceSpecs:             a.DeviceSpecs,
		WeeklyHours:             a.WeeklyHours,
		Motivation:              a.Motivation,
		PortfolioURL:            a.PortfolioURL,
		ExpectedRateAmount:      a.ExpectedRateAmount,
		ExpectedRateUnit:        string(a.ExpectedRateUnit),
		RateNotes:               a.RateNotes,
		IsAge18Plus:             a.IsAge18Plus,
		ConsentSelectionData:    a.ConsentSelectionData,
		ConsentSelectionAt:      a.ConsentSelectionAt,
		ConsentClientSharing:    a.ConsentClientSharing,
		ConsentClientSharingAt:  a.ConsentClientSharingAt,
		Status:                  string(a.Status),
		DataDeletionRequestedAt: a.DataDeletionRequestedAt,
		CreatedAt:               a.CreatedAt,
		UpdatedAt:               a.UpdatedAt,
	}
}

func toAdminApplication(a domain.Application) dto.AdminApplicationResponse {
	return dto.AdminApplicationResponse{
		ID:                      a.ID,
		BatchID:                 a.BatchID,
		BatchSlug:               a.BatchSlug,
		BatchTitle:              a.BatchTitle,
		UserID:                  a.UserID,
		FullName:                a.FullName,
		Email:                   a.Email,
		WhatsApp:                a.WhatsApp,
		City:                    a.City,
		Background:              string(a.Background),
		ExperienceSummary:       a.ExperienceSummary,
		RoleInterest:            string(a.RoleInterest),
		DeviceSpecs:             a.DeviceSpecs,
		WeeklyHours:             a.WeeklyHours,
		Motivation:              a.Motivation,
		PortfolioURL:            a.PortfolioURL,
		ExpectedRateAmount:      a.ExpectedRateAmount,
		ExpectedRateUnit:        string(a.ExpectedRateUnit),
		RateNotes:               a.RateNotes,
		IsAge18Plus:             a.IsAge18Plus,
		ConsentSelectionData:    a.ConsentSelectionData,
		ConsentSelectionAt:      a.ConsentSelectionAt,
		ConsentClientSharing:    a.ConsentClientSharing,
		ConsentClientSharingAt:  a.ConsentClientSharingAt,
		Status:                  string(a.Status),
		AdminNotes:              a.AdminNotes,
		ReviewedBy:              a.ReviewedBy,
		ReviewedAt:              a.ReviewedAt,
		DataDeletionRequestedAt: a.DataDeletionRequestedAt,
		CreatedAt:               a.CreatedAt,
		UpdatedAt:               a.UpdatedAt,
	}
}

// BuildStatusEmailText composes a clear Bahasa Indonesia email when an applicant's status changes.
func BuildStatusEmailText(in StatusEmailInput) (subject, body string) {
	subject = fmt.Sprintf("Pembaruan Status Pendaftaran %s: %s", in.BatchTitle, in.Status.LabelID())
	var detail string
	switch in.Status {
	case domain.StatusInvited:
		detail = "Selamat, Anda diundang ke tahap seleksi tugas mandiri. Silakan cek detail langkah selanjutnya di portal talent."
	case domain.StatusAccepted:
		detail = "Selamat, Anda diterima sebagai peserta batch ini. Pantau informasi jadwal orientasi di portal talent."
	case domain.StatusWaitlisted:
		detail = "Pendaftaran Anda saat ini masuk dalam daftar cadangan. Kami akan menghubungi kembali bila kursi tersedia."
	case domain.StatusRejected:
		detail = "Terima kasih sudah mendaftar. Untuk batch kali ini Anda belum terpilih, dan Anda tetap dapat mendaftar kembali pada batch berikutnya."
	default:
		detail = "Pendaftaran Anda telah tercatat di portal talent Zyad Cloud."
	}
	body = fmt.Sprintf(
		"Halo %s,\n\nStatus pendaftaran Anda untuk %s kini diperbarui menjadi: %s.\n\n%s\n\nPantau status Anda di:\n%s\n\nSalam,\nTim Zyad Cloud",
		in.FullName, in.BatchTitle, in.Status.LabelID(), detail, in.PortalURL,
	)
	return subject, body
}
