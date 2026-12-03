//go:build integration

package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/repository"
	"zyad.cloud/internal/platform/database/testutil"
)

type countingNotifier struct{ calls int }

func (n *countingNotifier) PostAutoHidden(context.Context, string, string, int) error {
	n.calls++
	return nil
}

// A restored post must not be hidden again (and no email re-sent) when one of
// the earlier reporters reports it again: the restore closed their reports.
func TestRestoreThenReReportDoesNotRehideOrNotify(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var users []string
	newUser := func(aged bool) string {
		var id string
		if err := db.QueryRow(ctx, `
			INSERT INTO users (name, email, status, created_at) VALUES ('Mod Test', $1, 'active', now() - CASE WHEN $2 THEN interval '48 hours' ELSE interval '0' END)
			RETURNING id::text`, fmt.Sprintf("mod-%s@x.test", testutil.UniqueCode("mod")), aged).Scan(&id); err != nil {
			t.Fatal(err)
		}
		users = append(users, id)
		return id
	}
	author, admin := newUser(true), newUser(true)
	reporters := []string{newUser(true), newUser(true), newUser(true)}
	var post string
	if err := db.QueryRow(ctx, `INSERT INTO social_posts (author_user_id, body, status, published_at) VALUES ($1::uuid, 'x', 'published', now()) RETURNING id::text`, author).Scan(&post); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_, _ = db.Exec(c, `DELETE FROM audit_logs WHERE actor_user_id = $1::uuid`, admin)
		_, _ = db.Exec(c, `DELETE FROM social_posts WHERE author_user_id = $1::uuid`, author)
		_, _ = db.Exec(c, `DELETE FROM users WHERE id = ANY($1::uuid[])`, users)
	})

	notifier := &countingNotifier{}
	reports := NewReportService(repository.NewReportRepository(db), notifier, nil)
	moderation := NewModerationService(repository.NewModerationRepository(db), nil, nil)
	report := func(by string) {
		t.Helper()
		if _, _, err := reports.Report(ctx, by, domain.ReportInput{TargetType: "post", TargetID: post, Reason: "spam"}); err != nil {
			t.Fatalf("report: %v", err)
		}
	}
	for _, r := range reporters {
		report(r)
	}
	if notifier.calls != 1 {
		t.Fatalf("notifications after auto-hide = %d; want 1", notifier.calls)
	}
	if err := moderation.RestorePost(ctx, admin, post, "bukan pelanggaran"); err != nil {
		t.Fatal(err)
	}
	report(reporters[0])
	var state string
	if err := db.QueryRow(ctx, `SELECT moderation_state FROM social_posts WHERE id = $1::uuid`, post).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "visible" || notifier.calls != 1 {
		t.Fatalf("after re-report: state=%s notifications=%d; want visible and still 1", state, notifier.calls)
	}
}
