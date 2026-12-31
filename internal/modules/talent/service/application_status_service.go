package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/modules/talent/domain"
	"zyad.cloud/internal/modules/talent/dto"
	"zyad.cloud/internal/modules/talent/repository"
)

const (
	bulkEmailWorkers = 10
	bulkEmailTimeout = 10 * time.Second // must fit inside the HTTP write timeout
)

// takesNewSeat reports whether the option gives a seat to somebody who has none yet.
func takesNewSeat(a domain.Application, o domain.StatusOption) bool {
	return o.Status.HoldsSeat() && !a.Status.HoldsSeat()
}

func toStatusOptions(a domain.Application, options []domain.StatusOption) []dto.StatusOptionResponse {
	out := make([]dto.StatusOptionResponse, 0, len(options))
	for _, o := range options {
		takes := takesNewSeat(a, o)
		out = append(out, dto.StatusOptionResponse{
			Status:      string(o.Status),
			LevelResult: string(o.Level),
			Label:       o.LabelID(),
			TakesSeat:   takes,
			SeatsFull:   takes && a.BatchSeatsTaken >= a.BatchCapacity,
		})
	}
	return out
}

func toAccessResponse(a domain.ParticipantAccess) dto.ParticipantAccessResponse {
	phases := func(in []domain.ProgramPhase) []string {
		out := make([]string, 0, len(in))
		for _, p := range in {
			out = append(out, string(p))
		}
		return out
	}
	return dto.ParticipantAccessResponse{
		MaterialPhases: phases(a.Materials),
		TaskPhases:     phases(a.Tasks),
		CanSubmit:      a.Submit,
		Forum:          string(a.Forum),
	}
}

// decideStatus checks a request against the options offered for the current status, so
// everything on the admin's list can be saved and nothing else can.
func decideStatus(cur domain.Application, req dto.UpdateApplicationStatusRequest) (domain.StatusDecision, error) {
	d := domain.StatusDecision{Status: cur.Status, Level: cur.Level, AdminNotes: cur.AdminNotes}
	if req.AdminNotes != nil {
		d.AdminNotes = strings.TrimSpace(*req.AdminNotes)
	}
	target := domain.StatusOption{
		Status: domain.ApplicationStatus(strings.TrimSpace(req.Status)),
		Level:  domain.LevelResult(strings.TrimSpace(req.LevelResult)),
	}
	if target.Status == "" || (target.Status == cur.Status && target.Level == cur.Level) {
		return d, nil
	}
	if !target.Status.Valid() {
		return d, coreerrors.New("VALIDATION_ERROR", "status pendaftaran tidak valid", http.StatusUnprocessableEntity)
	}
	if exp := strings.TrimSpace(req.ExpectedStatus); exp != "" && exp != string(cur.Status) {
		return d, coreerrors.New("TALENT_STATUS_CHANGED",
			fmt.Sprintf("status sudah berubah menjadi %s, periksa lagi sebelum menyimpan", cur.StatusLabel()), http.StatusConflict)
	}

	options := cur.Status.NextOptions()
	if req.Correction {
		options = cur.CorrectionOptions()
	}
	if !slices.Contains(options, target) {
		return d, coreerrors.New("TALENT_STATUS_NOT_ALLOWED",
			fmt.Sprintf("status %s tidak bisa diubah menjadi %s", cur.StatusLabel(), target.LabelID()), http.StatusUnprocessableEntity)
	}
	reason := strings.TrimSpace(req.Reason)
	if req.Correction && reason == "" {
		return d, coreerrors.New("VALIDATION_ERROR", "tuliskan alasan koreksi status", http.StatusUnprocessableEntity)
	}
	overCapacity := takesNewSeat(cur, target) && cur.BatchSeatsTaken >= cur.BatchCapacity
	if overCapacity && !req.OverCapacity {
		return d, coreerrors.New("TALENT_SEATS_FULL",
			fmt.Sprintf("kursi batch sudah penuh (%d/%d)", cur.BatchSeatsTaken, cur.BatchCapacity), http.StatusConflict)
	}

	d.Status, d.Level = target.Status, target.Level
	d.Previous = cur.PreviousAfter(target, req.Correction)
	d.Changed, d.Correction, d.Reason, d.OverCapacity = true, req.Correction, reason, overCapacity
	return d, nil
}

func (s *Service) changeStatus(ctx context.Context, id string, req dto.UpdateApplicationStatusRequest, audit domain.AuditContext) (domain.Application, domain.StatusDecision, error) {
	app, decision, err := s.repo.ChangeApplicationStatus(ctx, id, func(cur domain.Application) (domain.StatusDecision, error) {
		return decideStatus(cur, req)
	}, s.now().UTC(), audit)
	if err == nil {
		return app, decision, nil
	}
	var appErr *coreerrors.AppError
	if errors.As(err, &appErr) {
		return app, decision, err
	}
	if errors.Is(err, repository.ErrNotFound) {
		return app, decision, coreerrors.New("TALENT_APPLICATION_NOT_FOUND", "pendaftaran tidak ditemukan", http.StatusNotFound)
	}
	return app, decision, coreerrors.Wrap("TALENT_STATUS_UPDATE_FAILED", "gagal memperbarui status pendaftaran", http.StatusInternalServerError, err)
}

func (s *Service) canNotify(app domain.Application) bool {
	return s.notifier != nil && strings.TrimSpace(app.Email) != ""
}

func (s *Service) sendStatusEmail(ctx context.Context, app domain.Application) error {
	return s.notifier.SendStatusUpdate(ctx, StatusEmailInput{
		To:         app.Email,
		FullName:   app.FullName,
		BatchTitle: app.BatchTitle,
		Status:     app.Status,
		Level:      app.Level,
		PortalURL:  s.portalURL + "/app/talent/status",
	})
}

func (s *Service) UpdateApplicationStatus(ctx context.Context, id string, req dto.UpdateApplicationStatusRequest, audit domain.AuditContext) (dto.UpdateApplicationStatusResponse, error) {
	app, decision, err := s.changeStatus(ctx, id, req, audit)
	if err != nil {
		return dto.UpdateApplicationStatusResponse{}, err
	}
	out := dto.UpdateApplicationStatusResponse{Application: toAdminApplication(app)}

	// Saving notes never emails anybody, and a correction only does when asked to.
	notify := decision.Changed && !decision.Correction
	if decision.Changed && req.NotifyEmail != nil {
		notify = *req.NotifyEmail
	}
	if notify && s.canNotify(app) {
		if err := s.sendStatusEmail(ctx, app); err != nil {
			out.EmailError = err.Error()
		} else {
			out.EmailNotified = true
		}
	}
	return out, nil
}

// BulkUpdateApplicationStatus moves people one by one, each in its own transaction, so one
// refused person does not block the rest.
func (s *Service) BulkUpdateApplicationStatus(ctx context.Context, req dto.BulkApplicationStatusRequest, audit domain.AuditContext) (dto.BulkApplicationStatusResponse, error) {
	out := dto.BulkApplicationStatusResponse{Results: make([]dto.BulkApplicationStatusResult, len(req.Items))}
	moved := make(map[int]domain.Application, len(req.Items))
	for i, item := range req.Items {
		res := dto.BulkApplicationStatusResult{ID: item.ID}
		app, decision, err := s.changeStatus(ctx, item.ID, dto.UpdateApplicationStatusRequest{
			Status:         req.Status,
			LevelResult:    req.LevelResult,
			ExpectedStatus: item.ExpectedStatus,
			OverCapacity:   req.OverCapacity,
		}, audit)
		switch {
		case err != nil:
			res.Error = "gagal memperbarui status"
			var appErr *coreerrors.AppError
			if errors.As(err, &appErr) {
				res.Error = appErr.Message
			}
			out.Failed++
		default:
			res.FullName, res.Updated = app.FullName, true
			out.Updated++
			if decision.Changed {
				moved[i] = app
			}
		}
		out.Results[i] = res
	}
	if !req.NotifyEmail {
		return out, nil
	}

	emailCtx, cancel := context.WithTimeout(ctx, bulkEmailTimeout)
	defer cancel()
	slots := make(chan struct{}, bulkEmailWorkers)
	var wg sync.WaitGroup
	for i, app := range moved {
		if !s.canNotify(app) {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			if err := s.sendStatusEmail(emailCtx, app); err != nil {
				out.Results[i].EmailError = err.Error() // each goroutine owns one index
			}
		}()
	}
	wg.Wait()
	return out, nil
}

var statusEmailDetails = map[domain.ApplicationStatus]string{
	domain.StatusInvited:    "Anda masuk tahap seleksi. Kerjakan tugas seleksi di portal talent sebelum tenggatnya.",
	domain.StatusAccepted:   "Selamat, Anda diterima sebagai peserta batch ini. Materi dan jadwal kelas sudah bisa dibuka di portal talent.",
	domain.StatusWaitlisted: "Anda masuk daftar cadangan. Kami akan mengabari bila ada kursi yang tersedia.",
	domain.StatusRejected:   "Terima kasih sudah mendaftar. Untuk batch ini Anda belum terpilih, dan Anda tetap dapat mendaftar pada batch berikutnya.",
	domain.StatusProject:    "Selamat, Anda masuk tim proyek. Tugas proyek tim sudah bisa dibuka di portal talent.",
	domain.StatusListener:   "Anda melanjutkan program sebagai pendengar. Seluruh materi dan forum tetap terbuka, tanpa tugas proyek tim.",
	domain.StatusGraduated:  "Selamat, Anda lulus program ini. Hasil tugas dan materi tetap bisa dibaca di portal talent.",
	domain.StatusAlumni:     "Terima kasih sudah mengikuti program sampai selesai. Anda belum memenuhi syarat lulus dan boleh mengulang pada batch berikutnya. Materi tetap bisa dibaca di portal talent.",
	domain.StatusWithdrawn:  "Kami mencatat bahwa Anda mengundurkan diri dari batch ini. Bila ini keliru, balas email ini.",
}

// BuildStatusEmailText composes a clear Bahasa Indonesia email when an applicant's status changes.
func BuildStatusEmailText(in StatusEmailInput) (subject, body string) {
	label := domain.StatusOption{Status: in.Status, Level: in.Level}.LabelID()
	detail, ok := statusEmailDetails[in.Status]
	if !ok {
		detail = "Pendaftaran Anda telah tercatat di portal talent Zyad Cloud."
	}
	subject = fmt.Sprintf("Pembaruan status %s: %s", in.BatchTitle, label)
	body = fmt.Sprintf(
		"Halo %s,\n\nStatus Anda di %s sekarang: %s.\n\n%s\n\nLihat status Anda di:\n%s\n\nSalam,\nTim Zyad Cloud",
		in.FullName, in.BatchTitle, label, detail, in.PortalURL,
	)
	return subject, body
}
