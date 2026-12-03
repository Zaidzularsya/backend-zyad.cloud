//go:build integration

package repository

import (
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

type modFixture struct {
	*postFixture
	mod   *ModerationRepository
	admin string
}

func newModFixture(t *testing.T) *modFixture {
	f := newPostFixture(t)
	m := &modFixture{postFixture: f, mod: NewModerationRepository(f.db), admin: f.user("active")}
	t.Cleanup(func() {
		_, _ = f.db.Exec(f.ctx, `DELETE FROM audit_logs WHERE module = 'social' AND actor_user_id = $1::uuid`, m.admin)
		_, _ = f.db.Exec(f.ctx, `DELETE FROM social_user_states WHERE user_id = ANY($1::uuid[])`, f.users)
	})
	return m
}

func (m *modFixture) report(reporter, targetType, target string) string {
	m.t.Helper()
	var id string
	if err := m.db.QueryRow(m.ctx, `
		INSERT INTO social_reports (reporter_user_id, target_type, target_id, reason) VALUES ($1::uuid, $2, $3::uuid, 'spam')
		RETURNING id::text`, reporter, targetType, target).Scan(&id); err != nil {
		m.t.Fatalf("insert report: %v", err)
	}
	return id
}

func (m *modFixture) openReports(targetType, target string) int {
	m.t.Helper()
	var n int
	if err := m.db.QueryRow(m.ctx, `SELECT count(*) FROM social_reports WHERE target_type = $1 AND target_id = $2::uuid AND status = 'open'`,
		targetType, target).Scan(&n); err != nil {
		m.t.Fatal(err)
	}
	return n
}

func (m *modFixture) reportRow(id string) (status string, note *string, resolvedBy *string) {
	m.t.Helper()
	if err := m.db.QueryRow(m.ctx, `SELECT status, resolution_note, resolved_by::text FROM social_reports WHERE id = $1::uuid`, id).
		Scan(&status, &note, &resolvedBy); err != nil {
		m.t.Fatal(err)
	}
	return
}

func (m *modFixture) auditCount(event, targetID string) int {
	m.t.Helper()
	var n int
	if err := m.db.QueryRow(m.ctx, `
		SELECT count(*) FROM audit_logs WHERE module = 'social' AND event = $1 AND target_id = $2::uuid
		AND actor_user_id = $3::uuid AND metadata->>'reason' = 'alasan uji'`, event, targetID, m.admin).Scan(&n); err != nil {
		m.t.Fatal(err)
	}
	return n
}

func (m *modFixture) mediaState(id string) string {
	m.t.Helper()
	var s string
	if err := m.db.QueryRow(m.ctx, `SELECT quarantine_state FROM social_media_objects WHERE id = $1::uuid`, id).Scan(&s); err != nil {
		m.t.Fatal(err)
	}
	return s
}

func TestModerationRestoreHiddenPostClosesReports(t *testing.T) {
	m := newModFixture(t)
	reports := NewReportRepository(m.db)
	post := m.seed(m.matureUser(), time.Now().UTC())
	reporters := []string{m.matureUser(), m.matureUser(), m.matureUser()}
	for _, r := range reporters {
		reportPost(reports, m.postFixture, r, post)
	}
	if m.moderationState(post) != "hidden_pending_review" {
		t.Fatal("post not auto-hidden")
	}
	now := time.Now().UTC()
	if err := m.mod.SetPostState(m.ctx, post, m.admin, "alasan uji", false, now); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if m.moderationState(post) != "visible" || m.openReports("post", post) != 0 || m.auditCount(domain.AuditPostRestored, post) != 1 {
		t.Fatalf("after restore: state=%s open=%d audit=%d", m.moderationState(post), m.openReports("post", post), m.auditCount(domain.AuditPostRestored, post))
	}
	// An earlier reporter reporting again starts from zero: still visible, no second auto-hide.
	_, created, hidden := reportPost(reports, m.postFixture, reporters[0], post)
	if !created || hidden || m.moderationState(post) != "visible" {
		t.Fatalf("re-report: created=%v hidden=%v state=%s", created, hidden, m.moderationState(post))
	}
	// Restoring a visible post is a conflict.
	if err := m.mod.SetPostState(m.ctx, post, m.admin, "alasan uji", false, now); !errors.Is(err, domain.ErrModerationStateConflict) {
		t.Fatalf("restore visible = %v", err)
	}
}

func TestModerationRemoveAndRestorePostMedia(t *testing.T) {
	m := newModFixture(t)
	author := m.user("active")
	post := m.seed(author, time.Now().UTC())
	media := m.upload(author)
	if _, err := m.db.Exec(m.ctx, `UPDATE social_media_objects SET post_id = $2::uuid, status = 'ready', position = 0 WHERE id = $1::uuid`, media, post); err != nil {
		t.Fatal(err)
	}
	reporter := m.matureUser()
	rid := m.report(reporter, "post", post)
	now := time.Now().UTC()

	if err := m.mod.SetPostState(m.ctx, post, m.admin, "alasan uji", true, now); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if m.moderationState(post) != "removed" || m.mediaState(media) != "pending" || m.auditCount(domain.AuditPostRemoved, post) != 1 {
		t.Fatalf("after remove: state=%s media=%s", m.moderationState(post), m.mediaState(media))
	}
	if st, note, by := m.reportRow(rid); st != "resolved" || note == nil || *note != "alasan uji" || by == nil || *by != m.admin {
		t.Fatalf("report = %s %v %v", st, note, by)
	}
	if err := m.mod.SetPostState(m.ctx, post, m.admin, "alasan uji", true, now); !errors.Is(err, domain.ErrModerationStateConflict) {
		t.Fatalf("remove removed = %v", err)
	}

	if _, err := m.db.Exec(m.ctx, `UPDATE social_media_objects SET quarantine_state = 'quarantined' WHERE id = $1::uuid`, media); err != nil {
		t.Fatal(err)
	}
	if err := m.mod.SetPostState(m.ctx, post, m.admin, "alasan uji", false, now); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if m.moderationState(post) != "visible" || m.mediaState(media) != "restore_pending" {
		t.Fatalf("after restore: state=%s media=%s", m.moderationState(post), m.mediaState(media))
	}
}

func TestModerationHiddenPostRestoreLeavesMediaAlone(t *testing.T) {
	m := newModFixture(t)
	author := m.user("active")
	post := m.seed(author, time.Now().UTC())
	media := m.upload(author)
	if _, err := m.db.Exec(m.ctx, `UPDATE social_media_objects SET post_id = $2::uuid, status = 'ready', position = 0 WHERE id = $1::uuid`, media, post); err != nil {
		t.Fatal(err)
	}
	m.setPostModeration(post, "hidden_pending_review")
	if err := m.mod.SetPostState(m.ctx, post, m.admin, "alasan uji", false, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if m.mediaState(media) != "none" {
		t.Fatalf("media = %s; restoring a hidden post must not touch media", m.mediaState(media))
	}
}

func TestAuthorDeletedPostCannotBeRestoredAndDismissesReports(t *testing.T) {
	m := newModFixture(t)
	author := m.user("active")
	post := m.seed(author, time.Now().UTC())
	rid := m.report(m.matureUser(), "post", post)
	if err := m.repo.SoftDelete(m.ctx, post, author, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if st, note, by := m.reportRow(rid); st != "dismissed" || note == nil || *note != "dihapus penulis" || by != nil {
		t.Fatalf("report after author delete = %s %v %v", st, note, by)
	}
	for _, remove := range []bool{false, true} {
		if err := m.mod.SetPostState(m.ctx, post, m.admin, "alasan uji", remove, time.Now().UTC()); !errors.Is(err, domain.ErrPostDeletedByAuthor) {
			t.Fatalf("remove=%v on author-deleted post = %v", remove, err)
		}
	}
	if err := m.mod.SetPostState(m.ctx, "00000000-0000-4000-8000-000000000000", m.admin, "alasan uji", false, time.Now().UTC()); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("unknown post = %v", err)
	}
}

func TestModerationCommentRemoveRestoreCounters(t *testing.T) {
	m := newModFixture(t)
	ir := newInteractionRepo(m.postFixture)
	author, commenter := m.user("active"), m.user("active")
	post := m.seed(author, time.Now().UTC())
	top := m.comment(ir, post, commenter, nil, "bad")
	reply := m.comment(ir, post, commenter, &top.ID, "reply")
	rid := m.report(m.matureUser(), "comment", reply.ID)
	now := time.Now().UTC()

	replyCount := func() int {
		var n int
		if err := m.db.QueryRow(m.ctx, `SELECT reply_count FROM social_comments WHERE id = $1::uuid`, top.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if _, c := m.counts(post); c != 2 || replyCount() != 1 {
		t.Fatalf("setup counters: comments=%d replies=%d", c, replyCount())
	}
	if err := m.mod.SetCommentState(m.ctx, reply.ID, m.admin, "alasan uji", true, "", now); err != nil {
		t.Fatalf("remove reply: %v", err)
	}
	if _, c := m.counts(post); c != 1 || replyCount() != 0 {
		t.Fatalf("after remove: comments=%d replies=%d", c, replyCount())
	}
	if st, _, _ := m.reportRow(rid); st != "resolved" || m.auditCount(domain.AuditCommentRemoved, reply.ID) != 1 {
		t.Fatalf("report=%s audit=%d", st, m.auditCount(domain.AuditCommentRemoved, reply.ID))
	}
	if err := m.mod.SetCommentState(m.ctx, reply.ID, m.admin, "alasan uji", true, "", now); !errors.Is(err, domain.ErrModerationStateConflict) {
		t.Fatalf("remove twice = %v", err)
	}
	// Author deletion of an already removed comment must not decrement again.
	if err := ir.DeleteComment(m.ctx, reply.ID, commenter, now); err != nil {
		t.Fatal(err)
	}
	if _, c := m.counts(post); c != 1 || replyCount() != 0 {
		t.Fatalf("after author delete of removed comment: comments=%d replies=%d", c, replyCount())
	}

	if err := m.mod.SetCommentState(m.ctx, top.ID, m.admin, "alasan uji", true, "", now); err != nil {
		t.Fatal(err)
	}
	if err := m.mod.SetCommentState(m.ctx, top.ID, m.admin, "alasan uji", false, "", now); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if _, c := m.counts(post); c != 1 {
		t.Fatalf("after restore comments=%d", c)
	}
	// An author-deleted comment cannot be restored.
	if err := m.mod.SetCommentState(m.ctx, reply.ID, m.admin, "alasan uji", false, "", now); !errors.Is(err, domain.ErrCommentNotFound) {
		t.Fatalf("restore author-deleted comment = %v", err)
	}
}

func TestTenantCommentRemovalOnlyOnOwnPage(t *testing.T) {
	m := newModFixture(t)
	ir := newInteractionRepo(m.postFixture)
	org, other := m.pageOrg(), m.pageOrg()
	staff, commenter := m.user("active"), m.user("active")
	pagePost := m.pagePost(org, staff, "promo")
	plain := m.seed(staff, time.Now().UTC())
	onPage := m.comment(ir, pagePost.ID, commenter, nil, "halo")
	onPlain := m.comment(ir, plain, commenter, nil, "halo")
	now := time.Now().UTC()

	for _, tc := range []struct{ name, comment, org string }{
		{"other org", onPage.ID, other.id}, {"personal post", onPlain.ID, org.id},
	} {
		if err := m.mod.SetCommentState(m.ctx, tc.comment, staff, "alasan uji", true, tc.org, now); !errors.Is(err, domain.ErrCommentNotFound) {
			t.Fatalf("%s = %v; want ErrCommentNotFound", tc.name, err)
		}
	}
	if err := m.mod.SetCommentState(m.ctx, onPage.ID, staff, "alasan uji", true, org.id, now); err != nil {
		t.Fatalf("own page: %v", err)
	}
	var orgID *string
	if err := m.db.QueryRow(m.ctx, `SELECT organization_id::text FROM audit_logs WHERE event = $1 AND target_id = $2::uuid`,
		domain.AuditCommentRemovedByTenant, onPage.ID).Scan(&orgID); err != nil || orgID == nil || *orgID != org.id {
		t.Fatalf("tenant audit org = %v err=%v", orgID, err)
	}
	t.Cleanup(func() { _, _ = m.db.Exec(m.ctx, `DELETE FROM audit_logs WHERE target_id = $1::uuid`, onPage.ID) })
	if err := m.mod.SetCommentState(m.ctx, onPage.ID, staff, "alasan uji", true, org.id, now); !errors.Is(err, domain.ErrCommentNotFound) {
		t.Fatalf("remove again = %v", err)
	}
}

func TestModerationSuspendUnsuspendAndAudit(t *testing.T) {
	m := newModFixture(t)
	user := m.user("active")
	rid := m.report(m.matureUser(), "user", user)
	now := time.Now().UTC()
	until := now.Add(48 * time.Hour)

	if err := m.mod.Suspend(m.ctx, user, m.admin, "alasan uji", &until, now); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	states := NewUserStateRepository(m.db)
	if ok, _ := states.IsSuspended(m.ctx, user, now); !ok {
		t.Fatal("user not suspended")
	}
	if st, _, _ := m.reportRow(rid); st != "resolved" || m.auditCount(domain.AuditUserSuspended, user) != 1 {
		t.Fatalf("report=%s audit=%d", st, m.auditCount(domain.AuditUserSuspended, user))
	}
	if err := m.mod.Unsuspend(m.ctx, user, m.admin, "alasan uji", now); err != nil {
		t.Fatalf("unsuspend: %v", err)
	}
	if ok, _ := states.IsSuspended(m.ctx, user, now); ok || m.auditCount(domain.AuditUserUnsuspended, user) != 1 {
		t.Fatal("user still suspended or audit missing")
	}
	if err := m.mod.Unsuspend(m.ctx, user, m.admin, "alasan uji", now); !errors.Is(err, domain.ErrModerationStateConflict) {
		t.Fatalf("unsuspend active = %v", err)
	}
	if err := m.mod.Suspend(m.ctx, "00000000-0000-4000-8000-000000000000", m.admin, "alasan uji", nil, now); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("suspend unknown = %v", err)
	}
	// Indefinite suspension.
	if err := m.mod.Suspend(m.ctx, user, m.admin, "alasan uji", nil, now); err != nil {
		t.Fatal(err)
	}
	if ok, _ := states.IsSuspended(m.ctx, user, now.Add(10000*time.Hour)); !ok {
		t.Fatal("indefinite suspension lapsed")
	}
}

func TestModerationDismissClosesAllOpenReportsOfTarget(t *testing.T) {
	m := newModFixture(t)
	post := m.seed(m.user("active"), time.Now().UTC())
	a, b := m.report(m.matureUser(), "post", post), m.report(m.matureUser(), "post", post)
	if err := m.mod.DismissReport(m.ctx, a, m.admin, "alasan uji", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a, b} {
		if st, note, _ := m.reportRow(id); st != "dismissed" || note == nil || *note != "alasan uji" {
			t.Fatalf("report %s = %s %v", id, st, note)
		}
	}
	if m.moderationState(post) != "visible" || m.auditCount(domain.AuditReportDismissed, post) != 1 {
		t.Fatal("dismiss must not change the post and must audit once")
	}
	if err := m.mod.DismissReport(m.ctx, a, m.admin, "alasan uji", time.Now().UTC()); !errors.Is(err, domain.ErrReportNotFound) {
		t.Fatalf("dismiss closed report = %v", err)
	}
}

func TestModerationQueueGroupsAndPaginates(t *testing.T) {
	m := newModFixture(t)
	author := m.user("active")
	older, newer := m.seed(author, time.Now().UTC()), m.seed(author, time.Now().UTC())
	ir := newInteractionRepo(m.postFixture)
	comment := m.comment(ir, newer, m.user("active"), nil, "komentar")
	media := m.upload(author)
	if _, err := m.db.Exec(m.ctx, `UPDATE social_media_objects SET post_id = $2::uuid, status = 'ready', position = 0 WHERE id = $1::uuid`, media, older); err != nil {
		t.Fatal(err)
	}
	r1, r2, r3 := m.matureUser(), m.matureUser(), m.matureUser()
	base := time.Now().UTC().Add(-time.Hour)
	for i, tc := range []struct{ reporter, typ, target, reason string }{
		{r1, "post", older, "spam"}, {r2, "post", older, "fraud"}, {r3, "post", older, "spam"},
		{r1, "comment", comment.ID, "sara"}, {r1, "post", newer, "spam"},
	} {
		if _, err := m.db.Exec(m.ctx, `INSERT INTO social_reports (reporter_user_id, target_type, target_id, reason, created_at)
			VALUES ($1::uuid, $2, $3::uuid, $4, $5)`, tc.reporter, tc.typ, tc.target, tc.reason, base.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	mine := map[string]bool{older: true, newer: true, comment.ID: true}
	collect := func(f domain.QueueFilter) (items []domain.QueueItem, next *domain.Cursor) {
		var out []domain.QueueItem
		for {
			page, err := m.mod.ListQueue(m.ctx, f)
			if err != nil {
				t.Fatal(err)
			}
			for _, it := range page {
				if mine[it.TargetID] {
					out = append(out, it)
				}
			}
			if len(page) < f.Limit {
				return out, nil
			}
			last := page[len(page)-1]
			f.After = &domain.Cursor{At: last.LatestReportAt, ID: last.TargetID}
		}
	}
	items, _ := collect(domain.QueueFilter{Status: "open", Limit: 1})
	if len(items) != 3 || items[0].TargetID != newer || items[1].TargetID != comment.ID || items[2].TargetID != older {
		t.Fatalf("order/pagination = %+v", items)
	}
	post := items[2]
	if post.ReportCount != 3 || post.Reasons["spam"] != 2 || post.Reasons["fraud"] != 1 || post.Target.PhotoCount != 1 ||
		post.Target.Excerpt != "seed" || post.Target.Author == nil || post.Target.Author.ID != author || post.Target.ModerationState != "visible" {
		t.Fatalf("post item = %+v", post)
	}
	if only, _ := collect(domain.QueueFilter{Status: "open", TargetType: "comment", Limit: 50}); len(only) != 1 || only[0].Target.Excerpt != "komentar" {
		t.Fatalf("comment filter = %+v", only)
	}
	if closed, _ := collect(domain.QueueFilter{Status: "resolved", Limit: 50}); len(closed) != 0 {
		t.Fatalf("resolved = %+v", closed)
	}
}

func TestModerationTargetDetailAndSummary(t *testing.T) {
	m := newModFixture(t)
	author := m.user("active")
	post := m.seed(author, time.Now().UTC())
	media := m.upload(author)
	if _, err := m.db.Exec(m.ctx, `UPDATE social_media_objects SET post_id = $2::uuid, status = 'ready', position = 0, width = 1080, height = 720, key_1080 = 'photo/d_1080.webp', key_320 = 'photo/d_320.webp' WHERE id = $1::uuid`, media, post); err != nil {
		t.Fatal(err)
	}
	m.report(m.matureUser(), "post", post)
	if err := m.mod.SetPostState(m.ctx, post, m.admin, "alasan uji", true, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	d, err := m.mod.GetTarget(m.ctx, "post", post)
	if err != nil {
		t.Fatal(err)
	}
	if d.Body != "seed" || d.ModerationState != "removed" || d.Author == nil || d.Author.ID != author || len(d.Photos) != 1 ||
		d.Photos[0].ID != media || d.Photos[0].QuarantineState != "pending" || len(d.Reports) != 1 || d.Reports[0].Status != "resolved" ||
		len(d.History) != 1 || d.History[0].Event != domain.AuditPostRemoved || d.History[0].Reason != "alasan uji" {
		t.Fatalf("detail = %+v", d)
	}
	if _, err := m.mod.GetTarget(m.ctx, "post", "00000000-0000-4000-8000-000000000000"); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("unknown target = %v", err)
	}
	hidden := m.seed(author, time.Now().UTC())
	m.setPostModeration(hidden, "hidden_pending_review")
	before, err := m.mod.Summary(m.ctx)
	if err != nil {
		t.Fatal(err)
	}
	m.report(m.matureUser(), "post", hidden)
	after, err := m.mod.Summary(m.ctx)
	if err != nil || after.OpenReports != before.OpenReports+1 {
		t.Fatalf("summary before=%+v after=%+v err=%v", before, after, err)
	}
	m.setPostModeration(hidden, "visible")
	if again, _ := m.mod.Summary(m.ctx); again.HiddenPendingReview != after.HiddenPendingReview-1 {
		t.Fatalf("hidden count = %+v after %+v", again, after)
	}
}

func TestModerationMediaForContent(t *testing.T) {
	m := newModFixture(t)
	author := m.user("active")
	post := m.seed(author, time.Now().UTC())
	media := m.upload(author)
	if _, err := m.db.Exec(m.ctx, `UPDATE social_media_objects SET post_id = $2::uuid, status = 'ready', position = 0, key_1080 = 'photo/a_1080.webp', key_320 = 'photo/a_320.webp' WHERE id = $1::uuid`, media, post); err != nil {
		t.Fatal(err)
	}
	obj, err := m.mod.MediaForContent(m.ctx, media)
	if err != nil || obj.Key1080 == nil || *obj.Key1080 != "photo/a_1080.webp" || obj.QuarantineState != "none" {
		t.Fatalf("media = %+v err=%v", obj, err)
	}
	if _, err := m.mod.MediaForContent(m.ctx, "00000000-0000-4000-8000-000000000000"); !errors.Is(err, domain.ErrMediaNotFound) {
		t.Fatalf("unknown media = %v", err)
	}
	orphan := m.upload(author)
	if _, err := m.mod.MediaForContent(m.ctx, orphan); !errors.Is(err, domain.ErrMediaNotFound) {
		t.Fatalf("unprocessed upload = %v", err)
	}
}

// Fix round 1: author deletion shares requestQuarantine, so it also turns a
// pending restore around (the post was removed, restored, then deleted).
func TestAuthorDeleteDuringPendingRestoreRequarantines(t *testing.T) {
	m := newModFixture(t)
	author := m.user("active")
	post := m.seed(author, time.Now().UTC())
	media := m.upload(author)
	if _, err := m.db.Exec(m.ctx, `UPDATE social_media_objects SET post_id = $2::uuid, status = 'ready', position = 0, quarantine_state = 'restore_pending',
		quarantine_next_at = now() WHERE id = $1::uuid`, media, post); err != nil {
		t.Fatal(err)
	}
	if err := m.repo.SoftDelete(m.ctx, post, author, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if got := m.mediaState(media); got != "pending" {
		t.Fatalf("media after author delete = %s; want pending", got)
	}
}

func TestModerationDismissRejectsHiddenPendingReviewPost(t *testing.T) {
	m := newModFixture(t)
	reports := NewReportRepository(m.db)
	post := m.seed(m.matureUser(), time.Now().UTC())
	var first string
	for i := 0; i < 3; i++ {
		rep, _, _ := reportPost(reports, m.postFixture, m.matureUser(), post)
		first = rep.ID
	}
	if m.moderationState(post) != "hidden_pending_review" {
		t.Fatal("post not auto-hidden")
	}
	if err := m.mod.DismissReport(m.ctx, first, m.admin, "alasan uji", time.Now().UTC()); !errors.Is(err, domain.ErrModerationStateConflict) {
		t.Fatalf("dismiss on hidden post = %v, want ErrModerationStateConflict", err)
	}
	if m.openReports("post", post) != 3 || m.moderationState(post) != "hidden_pending_review" {
		t.Fatalf("hidden post left the queue: open=%d state=%s", m.openReports("post", post), m.moderationState(post))
	}
}
