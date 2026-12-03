//go:build integration

package repository

import (
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

func (f *postFixture) matureUser() string {
	f.t.Helper()
	id := f.user("active")
	if _, err := f.db.Exec(f.ctx, `UPDATE users SET created_at = now() - interval '48 hours' WHERE id = $1::uuid`, id); err != nil {
		f.t.Fatalf("age user: %v", err)
	}
	return id
}

func (f *postFixture) moderationState(postID string) string {
	f.t.Helper()
	var s string
	if err := f.db.QueryRow(f.ctx, `SELECT moderation_state FROM social_posts WHERE id = $1::uuid`, postID).Scan(&s); err != nil {
		f.t.Fatal(err)
	}
	return s
}

func reportPost(r *ReportRepository, f *postFixture, reporter, post string) (domain.Report, bool, bool) {
	f.t.Helper()
	rep, created, hidden, err := r.Create(f.ctx, domain.ReportInput{ReporterID: reporter, TargetType: "post", TargetID: post, Reason: "spam"}, time.Now().UTC())
	if err != nil {
		f.t.Fatalf("Create: %v", err)
	}
	return rep, created, hidden
}

func TestAutoHideNeedsThreeEligibleReporters(t *testing.T) {
	f := newPostFixture(t)
	r := NewReportRepository(f.db)
	author := f.matureUser()
	post := f.seed(author, time.Now().UTC())
	a, b, c := f.matureUser(), f.matureUser(), f.matureUser()
	young := f.user("active")

	reportPost(r, f, a, post)
	// The same reporter twice counts once and is idempotent.
	if _, created, _ := reportPost(r, f, a, post); created {
		t.Fatal("second report by the same user created a row")
	}
	reportPost(r, f, b, post)
	if _, _, hidden := reportPost(r, f, young, post); hidden || f.moderationState(post) != "visible" {
		t.Fatalf("2 eligible + 1 new account hid the post (state %s)", f.moderationState(post))
	}
	rep, _, hidden := reportPost(r, f, c, post)
	if !hidden || f.moderationState(post) != "hidden_pending_review" {
		t.Fatalf("third eligible reporter: hidden=%v state=%s", hidden, f.moderationState(post))
	}
	if rep.EligibleCount != 3 || rep.TargetExcerpt != "seed" {
		t.Fatalf("report = %+v; want count 3, excerpt seed", rep)
	}
}

func TestAutoHideFiresOnlyOnTransition(t *testing.T) {
	f := newPostFixture(t)
	r := NewReportRepository(f.db)
	post := f.seed(f.matureUser(), time.Now().UTC())
	for i := 0; i < 3; i++ {
		reportPost(r, f, f.matureUser(), post)
	}
	if f.moderationState(post) != "hidden_pending_review" {
		t.Fatal("post not hidden")
	}
	// The post is hidden now: a fourth reporter no longer sees it (404), so no second transition.
	_, _, _, err := r.Create(f.ctx, domain.ReportInput{ReporterID: f.matureUser(), TargetType: "post", TargetID: post, Reason: "spam"}, time.Now().UTC())
	if !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("report on hidden post = %v; want ErrPostNotFound", err)
	}
}

func TestReportTargets(t *testing.T) {
	f := newPostFixture(t)
	r := NewReportRepository(f.db)
	ir := newInteractionRepo(f)
	author, reporter := f.matureUser(), f.matureUser()
	post := f.seed(author, time.Now().UTC())
	comment := f.comment(ir, post, author, nil, "komentar")
	create := func(who, typ, id string) (struct{}, error) {
		_, _, _, err := r.Create(f.ctx, domain.ReportInput{ReporterID: who, TargetType: typ, TargetID: id, Reason: "fraud"}, time.Now().UTC())
		return struct{}{}, err
	}

	// Own content and self are 422 sentinel errors.
	for _, tc := range []struct{ typ, id string }{{"post", post}, {"comment", comment.ID}, {"user", author}} {
		if _, err := create(author, tc.typ, tc.id); !errors.Is(err, domain.ErrReportSelf) {
			t.Fatalf("self report %s = %v; want ErrReportSelf", tc.typ, err)
		}
	}
	// Comment and user reports are stored but never hide anything.
	for i := 0; i < 4; i++ {
		who := f.matureUser()
		if _, err := create(who, "comment", comment.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := create(who, "user", author); err != nil {
			t.Fatal(err)
		}
	}
	if f.moderationState(post) != "visible" {
		t.Fatal("comment/user reports changed post state")
	}
	var cs string
	if err := f.db.QueryRow(f.ctx, `SELECT moderation_state FROM social_comments WHERE id = $1::uuid`, comment.ID).Scan(&cs); err != nil || cs != "visible" {
		t.Fatalf("comment state = %s, %v", cs, err)
	}

	// Invisible targets are 404 per kind.
	blocker := f.matureUser()
	f.block(author, blocker)
	if _, err := create(blocker, "post", post); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("blocked post = %v", err)
	}
	if _, err := create(blocker, "comment", comment.ID); !errors.Is(err, domain.ErrCommentNotFound) {
		t.Fatalf("blocked comment = %v", err)
	}
	if _, err := create(blocker, "user", author); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("blocked user = %v", err)
	}
	f.setCommentModeration(comment.ID, "removed")
	if _, err := create(reporter, "comment", comment.ID); !errors.Is(err, domain.ErrCommentNotFound) {
		t.Fatalf("removed comment = %v", err)
	}
	suspended := f.matureUser()
	f.suspend(suspended, nil)
	if _, err := create(reporter, "user", suspended); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("suspended user = %v", err)
	}
	if _, err := create(reporter, "post", "00000000-0000-4000-8000-000000000000"); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("missing post = %v", err)
	}
}

func TestReportAgainAfterResolved(t *testing.T) {
	f := newPostFixture(t)
	r := NewReportRepository(f.db)
	post := f.seed(f.matureUser(), time.Now().UTC())
	reporter := f.matureUser()
	first, created, _ := reportPost(r, f, reporter, post)
	if !created {
		t.Fatal("first report not created")
	}
	if _, err := f.db.Exec(f.ctx, `UPDATE social_reports SET status = 'resolved' WHERE id = $1::uuid`, first.ID); err != nil {
		t.Fatal(err)
	}
	second, created, _ := reportPost(r, f, reporter, post)
	if !created || second.ID == first.ID {
		t.Fatalf("report after resolve: created=%v id=%s", created, second.ID)
	}
}
