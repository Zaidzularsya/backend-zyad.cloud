//go:build integration

package repository_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"zyad.cloud/internal/modules/talent/domain"
	"zyad.cloud/internal/modules/talent/dto"
	"zyad.cloud/internal/modules/talent/repository"
	"zyad.cloud/internal/modules/talent/service"
	"zyad.cloud/internal/platform/database/testutil"
)

func TestApplicationStatusSeatsAndCounts(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx := context.Background()
	repo := repository.NewPostgresRepository(db)
	svc := service.New(repo, nil, "")
	suffix := time.Now().UTC().Format("20060102150405.000000")

	var batchID string
	if err := db.QueryRow(ctx, `INSERT INTO talent_batches (slug, title, status, capacity) VALUES ($1, 'Uji status', 'open', 1) RETURNING id`,
		"st-"+time.Now().UTC().Format("20060102150405")).Scan(&batchID); err != nil {
		t.Fatal(err)
	}
	var users, apps []string
	t.Cleanup(func() {
		_, _ = db.Exec(ctx, `DELETE FROM talent_batches WHERE id = $1`, batchID)
		_, _ = db.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::uuid[])`, users)
	})
	for i := range 4 {
		var userID string
		if err := db.QueryRow(ctx, `INSERT INTO users (email, name) VALUES ($1, 'Peserta Uji') RETURNING id`, fmt.Sprintf("st-%d-%s@example.test", i, suffix)).Scan(&userID); err != nil {
			t.Fatal(err)
		}
		users = append(users, userID)
		app, err := repo.UpsertApplication(ctx, domain.Application{
			BatchID: batchID, UserID: userID, FullName: fmt.Sprintf("Peserta %d", i), Email: "st@example.test", WhatsApp: "6281200000000",
			City: "Bandung", Background: "student", RoleInterest: domain.RoleQA, WeeklyHours: 10, Motivation: "uji",
			ExpectedRateAmount: 100000, ExpectedRateUnit: domain.RateUnitPerProject, IsAge18Plus: true, ConsentSelectionData: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		apps = append(apps, app.ID)
	}
	audit := domain.AuditContext{ActorUserID: users[0]}

	invite := dto.BulkApplicationStatusRequest{Status: "invited"}
	for _, id := range apps {
		invite.Items = append(invite.Items, struct {
			ID             string `json:"id" binding:"required"`
			ExpectedStatus string `json:"expected_status" binding:"required"`
		}{id, "registered"})
	}
	if res, err := svc.BulkUpdateApplicationStatus(ctx, invite, audit); err != nil || res.Updated != 4 {
		t.Fatalf("bulk invite: %+v %v", res, err)
	}

	// Four admins accept four people at the same moment; there is one seat.
	var wg sync.WaitGroup
	errs := make([]error, len(apps))
	for i, id := range apps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = svc.UpdateApplicationStatus(ctx, id, dto.UpdateApplicationStatusRequest{Status: "accepted", ExpectedStatus: "invited"}, audit)
		}()
	}
	wg.Wait()
	winner := ""
	for i, err := range errs {
		if err == nil {
			if winner != "" {
				t.Fatal("two people took the last seat")
			}
			winner = apps[i]
		}
	}
	if winner == "" {
		t.Fatalf("nobody was accepted: %v", errs)
	}

	step := func(req dto.UpdateApplicationStatusRequest) dto.AdminApplicationResponse {
		t.Helper()
		res, err := svc.UpdateApplicationStatus(ctx, winner, req, audit)
		if err != nil {
			t.Fatalf("%+v: %v", req, err)
		}
		return res.Application
	}
	step(dto.UpdateApplicationStatusRequest{Status: "project"})
	step(dto.UpdateApplicationStatusRequest{Status: "graduated", LevelResult: "L1"})
	got := step(dto.UpdateApplicationStatusRequest{Status: "graduated", LevelResult: "L2", Correction: true, Reason: "salah pilih level"})
	if got.StatusLabel != "Lulus L2 Pelaksana" || got.SeatsTaken != 0 || len(got.NextOptions) != 0 || got.CorrectionOptions[0].Status != "project" {
		t.Fatalf("graduated: %+v", got)
	}

	var reasons int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE event = 'talent_status_updated' AND target_id = $1 AND metadata->>'reason' = 'salah pilih level'`, winner).Scan(&reasons); err != nil || reasons != 1 {
		t.Fatalf("audit reason rows = %d, %v", reasons, err)
	}

	items, total, summary, err := repo.ListApplications(ctx, repository.ListApplicationsFilter{BatchID: batchID, Status: "graduated,alumni"})
	if err != nil || total != 1 || len(items) != 1 || summary.Total != 4 || summary.Counts[domain.StatusInvited] != 3 || summary.Counts[domain.StatusGraduated] != 1 {
		t.Fatalf("list: total=%d summary=%+v %v", total, summary, err)
	}
	batches, err := repo.ListBatches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range batches {
		if b.ID == batchID && (b.ApplicationCount != 4 || b.SeatsTaken() != 0 || b.StatusCounts[domain.StatusInvited] != 3) {
			t.Fatalf("batch counts: %+v", b)
		}
	}

	if _, err := svc.UpdateApplicationStatus(ctx, "00000000-0000-0000-0000-000000000000", dto.UpdateApplicationStatusRequest{Status: "invited"}, audit); err == nil {
		t.Fatal("unknown application must fail")
	}
	if _, _, err := repo.ChangeApplicationStatus(ctx, winner, func(domain.Application) (domain.StatusDecision, error) {
		return domain.StatusDecision{}, repository.ErrNotFound
	}, time.Now(), audit); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("a refused decision must roll back: %v", err)
	}
}
