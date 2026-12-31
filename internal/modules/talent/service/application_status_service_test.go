package service

import (
	"context"
	"errors"
	"testing"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/modules/talent/domain"
	"zyad.cloud/internal/modules/talent/dto"
)

func appWith(id string, status domain.ApplicationStatus) domain.Application {
	return domain.Application{ID: id, UserID: "u-" + id, BatchID: "batch-1", FullName: id, Email: id + "@example.test", Status: status}
}

func statusRepo(capacity int, apps ...domain.Application) *fakeRepo {
	repo := newFakeRepo()
	repo.batch.Capacity = capacity
	for _, a := range apps {
		repo.appsByID[a.ID] = a
		repo.appsByUser[a.UserID+":"+a.BatchID] = a
	}
	return repo
}

func codeOf(err error) string {
	var appErr *coreerrors.AppError
	if errors.As(err, &appErr) {
		return appErr.Code
	}
	return ""
}

// The admin only sees the options from the API, so each of them must be accepted on save
// and everything else must be refused.
func TestOfferedOptionsAreExactlyWhatIsAccepted(t *testing.T) {
	levels := []domain.LevelResult{domain.LevelNone, domain.LevelL1, domain.LevelL2}
	for _, from := range domain.ApplicationStatuses {
		cur := appWith("a", from)
		cur.BatchCapacity = 5
		if from == domain.StatusGraduated {
			cur.Level = domain.LevelL1
		}
		view := toAdminApplication(cur)
		for correction, offered := range map[bool][]dto.StatusOptionResponse{false: view.NextOptions, true: view.CorrectionOptions} {
			allowed := map[domain.StatusOption]bool{}
			for _, o := range offered {
				allowed[domain.StatusOption{Status: domain.ApplicationStatus(o.Status), Level: domain.LevelResult(o.LevelResult)}] = true
			}
			for _, to := range domain.ApplicationStatuses {
				for _, level := range levels {
					target := domain.StatusOption{Status: to, Level: level}
					if to == cur.Status && level == cur.Level {
						continue // nothing to change
					}
					d, err := decideStatus(cur, dto.UpdateApplicationStatusRequest{
						Status: string(to), LevelResult: string(level), Correction: correction, Reason: "salah klik",
					})
					if ok := err == nil && d.Changed; ok != allowed[target] {
						t.Errorf("%s -> %s (koreksi=%v): saved=%v, offered=%v", from, target.LabelID(), correction, ok, allowed[target])
					}
				}
			}
		}
	}
}

func TestStatusChangeGuards(t *testing.T) {
	ctx := context.Background()
	repo := statusRepo(1, appWith("penuh", domain.StatusAccepted), appWith("baru", domain.StatusInvited))
	notifier := &fakeNotifier{}
	svc := New(repo, notifier, "")
	accept := dto.UpdateApplicationStatusRequest{Status: "accepted", ExpectedStatus: "invited"}

	if _, err := svc.UpdateApplicationStatus(ctx, "baru", accept, domain.AuditContext{}); codeOf(err) != "TALENT_SEATS_FULL" {
		t.Fatalf("full batch: %v", err)
	}
	accept.OverCapacity = true
	res, err := svc.UpdateApplicationStatus(ctx, "baru", accept, domain.AuditContext{})
	if err != nil || res.Application.Status != "accepted" || len(notifier.sent) != 1 {
		t.Fatalf("confirmed over capacity: %+v %v", res, err)
	}

	// Another admin still looking at "invited".
	stale := dto.UpdateApplicationStatusRequest{Status: "rejected", ExpectedStatus: "invited"}
	if _, err := svc.UpdateApplicationStatus(ctx, "baru", stale, domain.AuditContext{}); codeOf(err) != "TALENT_STATUS_CHANGED" {
		t.Fatalf("stale screen: %v", err)
	}

	back := dto.UpdateApplicationStatusRequest{Status: "invited", ExpectedStatus: "accepted", Correction: true}
	if _, err := svc.UpdateApplicationStatus(ctx, "baru", back, domain.AuditContext{}); codeOf(err) != "VALIDATION_ERROR" {
		t.Fatalf("correction without reason: %v", err)
	}
	back.Reason = "salah klik"
	res, err = svc.UpdateApplicationStatus(ctx, "baru", back, domain.AuditContext{})
	if err != nil || res.Application.Status != "invited" || len(notifier.sent) != 1 {
		t.Fatalf("correction must not email by default: %+v %v sent=%d", res, err, len(notifier.sent))
	}

	// Saving notes never emails, not even when the checkbox is on.
	yes, notes := true, "catatan"
	for _, status := range []string{"", "invited"} {
		res, err = svc.UpdateApplicationStatus(ctx, "baru", dto.UpdateApplicationStatusRequest{Status: status, AdminNotes: &notes, NotifyEmail: &yes}, domain.AuditContext{})
		if err != nil || res.Application.AdminNotes != notes || res.EmailNotified || len(notifier.sent) != 1 {
			t.Fatalf("notes only: %+v %v", res, err)
		}
	}
}

func TestBulkStatusReportsEachPerson(t *testing.T) {
	repo := statusRepo(1, appWith("a", domain.StatusInvited), appWith("b", domain.StatusInvited), appWith("c", domain.StatusRegistered))
	notifier := &fakeNotifier{}
	req := dto.BulkApplicationStatusRequest{Status: "accepted"}
	for _, id := range []string{"a", "b", "c"} {
		req.Items = append(req.Items, struct {
			ID             string `json:"id" binding:"required"`
			ExpectedStatus string `json:"expected_status" binding:"required"`
		}{ID: id, ExpectedStatus: string(repo.appsByID[id].Status)})
	}
	res, err := New(repo, notifier, "").BulkUpdateApplicationStatus(context.Background(), req, domain.AuditContext{})
	if err != nil || res.Updated != 1 || res.Failed != 2 {
		t.Fatalf("one seat, one eligible: %+v %v", res, err)
	}
	if !res.Results[0].Updated || res.Results[1].Error == "" || res.Results[2].Error == "" || len(notifier.sent) != 0 {
		t.Fatalf("results: %+v", res.Results)
	}
}

func TestStatusDecidesTasksAndForum(t *testing.T) {
	ctx := context.Background()
	tasks := map[string]domain.BatchTask{}
	for _, p := range []domain.ProgramPhase{domain.PhaseSelection, domain.PhaseClass, domain.PhaseProject} {
		tasks[string(p)] = domain.BatchTask{ID: string(p), BatchID: "batch-1", Phase: p, Kind: domain.TaskKindAssignment, IsPublished: true}
	}
	for _, status := range domain.ApplicationStatuses {
		repo := statusRepo(5, appWith("a", status))
		repo.tasksByID = tasks
		svc := New(repo, nil, "")
		post, err := svc.CreateBatchAnnouncement(ctx, "batch-1", "admin", dto.UpsertBatchAnnouncementRequest{Category: "pengumuman", Title: "Info", Body: "Isi pengumuman resmi"})
		if err != nil {
			t.Fatal(err)
		}
		comment, err := svc.CreateForumComment(ctx, "admin", post.ID, true, dto.CreateForumCommentRequest{Body: "halo"})
		if err != nil {
			t.Fatal(err)
		}
		access := status.Access()
		for id, task := range tasks {
			_, err := svc.UpsertMyTaskSubmission(ctx, "u-a", id, dto.UpsertMyTaskSubmissionRequest{Status: "draft", Notes: "x"})
			if (err == nil) != access.CanSubmitTask(task.Phase) {
				t.Errorf("%s submit %s: %v", status, id, err)
			}
		}
		write := access.Forum == domain.ForumWrite
		_, likeErr := svc.ToggleAnnouncementLike(ctx, "u-a", post.ID, false)
		_, saveErr := svc.ToggleAnnouncementBookmark(ctx, "u-a", post.ID, false)
		_, commentLikeErr := svc.ToggleCommentLike(ctx, "u-a", comment.ID, false)
		_, commentErr := svc.CreateForumComment(ctx, "u-a", post.ID, false, dto.CreateForumCommentRequest{Body: "halo"})
		for name, err := range map[string]error{"like": likeErr, "bookmark": saveErr, "comment like": commentLikeErr, "comment": commentErr} {
			if (err == nil) != write {
				t.Errorf("%s %s: %v", status, name, err)
			}
		}
		if _, err := svc.ToggleAnnouncementLike(ctx, "orang-luar", post.ID, false); codeOf(err) != "TALENT_NOT_ENROLLED" {
			t.Errorf("outsider like: %v", err)
		}
	}
}
