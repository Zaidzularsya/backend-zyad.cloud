//go:build integration

package repository

import (
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

// attach binds an upload to a post as a ready photo in the given quarantine state.
func (m *modFixture) attach(media, post, state string, size int64, pos int) {
	m.t.Helper()
	if _, err := m.db.Exec(m.ctx, `
		UPDATE social_media_objects SET post_id = $2::uuid, status = 'ready', position = $5, quarantine_state = $3, size_bytes = $4
		WHERE id = $1::uuid`, media, post, state, size, pos); err != nil {
		m.t.Fatal(err)
	}
}

func (m *modFixture) quarantineItem(items []domain.QuarantineItem, post string) (domain.QuarantineItem, bool) {
	for _, it := range items {
		if it.PostID == post {
			return it, true
		}
	}
	return domain.QuarantineItem{}, false
}

func TestQuarantineListAuthorAndModeratorDeletes(t *testing.T) {
	m := newModFixture(t)
	author := m.user("active")
	now := time.Now().UTC()
	byAuthor, byMod, plain := m.seed(author, now), m.seed(author, now), m.seed(author, now)
	m.attach(m.upload(author), byAuthor, "quarantined", 300, 0)
	m.attach(m.upload(author), byAuthor, "quarantined", 200, 1)
	m.attach(m.upload(author), byMod, "pending", 50, 0)
	m.attach(m.upload(author), plain, "none", 70, 0)
	if _, err := m.db.Exec(m.ctx, `UPDATE social_posts SET deleted_at = $2 WHERE id = $1::uuid`, byAuthor, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.db.Exec(m.ctx, `UPDATE social_posts SET moderation_state = 'removed', moderated_at = $2 WHERE id = $1::uuid`, byMod, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}

	items, err := m.mod.ListQuarantine(m.ctx, domain.QuarantineFilter{UserID: author, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %+v; want the author-deleted and the moderator-removed post only", items)
	}
	// Newest first: the moderator removal is later than the author deletion.
	if items[0].PostID != byMod || items[1].PostID != byAuthor {
		t.Fatalf("order = %s, %s", items[0].PostID, items[1].PostID)
	}
	a, _ := m.quarantineItem(items, byAuthor)
	if a.DeletedBy != domain.DeletedByAuthor || a.FileCount != 2 || a.TotalBytes != 500 || a.State != "quarantined" || a.Author.ID != author {
		t.Fatalf("author item = %+v", a)
	}
	mo, _ := m.quarantineItem(items, byMod)
	if mo.DeletedBy != domain.DeletedByModerator || mo.FileCount != 1 || mo.State != "pending" {
		t.Fatalf("moderator item = %+v", mo)
	}

	// Keyset pagination and the `before` filter.
	page1, err := m.mod.ListQuarantine(m.ctx, domain.QuarantineFilter{UserID: author, Limit: 1})
	if err != nil || len(page1) != 1 || page1[0].PostID != byMod {
		t.Fatalf("page1 = %+v, %v", page1, err)
	}
	page2, err := m.mod.ListQuarantine(m.ctx, domain.QuarantineFilter{UserID: author, Limit: 1,
		After: &domain.Cursor{At: page1[0].DeletedAt, ID: page1[0].PostID}})
	if err != nil || len(page2) != 1 || page2[0].PostID != byAuthor {
		t.Fatalf("page2 = %+v, %v", page2, err)
	}
	cut := now.Add(-30 * time.Minute)
	older, err := m.mod.ListQuarantine(m.ctx, domain.QuarantineFilter{UserID: author, Limit: 10, Before: &cut})
	if err != nil || len(older) != 1 || older[0].PostID != byAuthor {
		t.Fatalf("before = %+v, %v", older, err)
	}
	other, err := m.mod.ListQuarantine(m.ctx, domain.QuarantineFilter{UserID: m.user("active"), Limit: 10})
	if err != nil || len(other) != 0 {
		t.Fatalf("other user = %+v, %v", other, err)
	}
}

func TestQuarantineListAggregateStateIsTransitional(t *testing.T) {
	m := newModFixture(t)
	author := m.user("active")
	post := m.seed(author, time.Now().UTC())
	m.attach(m.upload(author), post, "quarantined", 10, 0)
	m.attach(m.upload(author), post, "restore_pending", 10, 1)
	if _, err := m.db.Exec(m.ctx, `UPDATE social_posts SET deleted_at = now() WHERE id = $1::uuid`, post); err != nil {
		t.Fatal(err)
	}
	items, err := m.mod.ListQuarantine(m.ctx, domain.QuarantineFilter{UserID: author, Limit: 10})
	if err != nil || len(items) != 1 || items[0].State != "restore_pending" {
		t.Fatalf("items = %+v, %v", items, err)
	}
}

func TestPurgePostQuarantinedOnly(t *testing.T) {
	m := newModFixture(t)
	author := m.user("active")
	post := m.seed(author, time.Now().UTC())
	a, b, c := m.upload(author), m.upload(author), m.upload(author)
	m.attach(a, post, "quarantined", 10, 0)
	m.attach(b, post, "quarantined", 20, 1)
	m.attach(c, post, "pending", 30, 2)
	if _, err := m.db.Exec(m.ctx, `UPDATE social_posts SET deleted_at = now() WHERE id = $1::uuid`, post); err != nil {
		t.Fatal(err)
	}

	res, err := m.mod.PurgePost(m.ctx, post, m.admin, "alasan uji", time.Now().UTC())
	if err != nil || res.Requested != 2 || res.Skipped != 1 {
		t.Fatalf("purge = %+v, %v", res, err)
	}
	if m.mediaState(a) != "purge_pending" || m.mediaState(b) != "purge_pending" || m.mediaState(c) != "pending" {
		t.Fatalf("states = %s %s %s", m.mediaState(a), m.mediaState(b), m.mediaState(c))
	}
	if m.auditCount(domain.AuditMediaPurged, post) != 1 {
		t.Fatal("purge audit row missing")
	}
	// Nothing left in quarantined state: not ready (also an idempotent second call).
	if _, err := m.mod.PurgePost(m.ctx, post, m.admin, "alasan uji", time.Now().UTC()); !errors.Is(err, domain.ErrQuarantineNotReady) {
		t.Fatalf("second purge = %v, want ErrQuarantineNotReady", err)
	}
	if m.auditCount(domain.AuditMediaPurged, post) != 1 {
		t.Fatal("a refused purge must not write an audit row")
	}
}

func TestPurgePostNotReadyAndNotFound(t *testing.T) {
	m := newModFixture(t)
	author := m.user("active")
	now := time.Now().UTC()
	// A restored (visible, not deleted) post has no quarantined media.
	restored := m.seed(author, now)
	m.attach(m.upload(author), restored, "none", 10, 0)
	if _, err := m.mod.PurgePost(m.ctx, restored, m.admin, "alasan uji", now); !errors.Is(err, domain.ErrQuarantineNotReady) {
		t.Fatalf("restored = %v, want ErrQuarantineNotReady", err)
	}
	// Still being moved.
	moving := m.seed(author, now)
	mid := m.upload(author)
	m.attach(mid, moving, "pending", 10, 0)
	if _, err := m.mod.PurgePost(m.ctx, moving, m.admin, "alasan uji", now); !errors.Is(err, domain.ErrQuarantineNotReady) {
		t.Fatalf("pending = %v, want ErrQuarantineNotReady", err)
	}
	if m.mediaState(mid) != "pending" {
		t.Fatalf("pending media changed to %s", m.mediaState(mid))
	}
	var missing string
	if err := m.db.QueryRow(m.ctx, `SELECT gen_random_uuid()::text`).Scan(&missing); err != nil {
		t.Fatal(err)
	}
	if _, err := m.mod.PurgePost(m.ctx, missing, m.admin, "alasan uji", now); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("missing = %v, want ErrPostNotFound", err)
	}
}

func TestUserQuotaOverrideRoundTrip(t *testing.T) {
	m := newModFixture(t)
	user := m.user("active")
	got, err := m.mod.UserQuotaOverride(m.ctx, user)
	if err != nil || got != nil {
		t.Fatalf("initial = %v, %v", got, err)
	}
	if err := m.mod.Suspend(m.ctx, user, m.admin, "alasan uji", nil, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	q := int64(5 << 30)
	if err := m.mod.SetUserQuota(m.ctx, user, m.admin, "alasan uji", &q, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if got, err = m.mod.UserQuotaOverride(m.ctx, user); err != nil || got == nil || *got != q {
		t.Fatalf("after set = %v, %v", got, err)
	}
	// Setting the quota keeps the suspension; the limit also feeds uploads.
	if susp, _ := NewUserStateRepository(m.db).IsSuspended(m.ctx, user, time.Now().UTC()); !susp {
		t.Fatal("quota change must not lift the suspension")
	}
	if lim, err := m.media.UserQuotaLimit(m.ctx, user); err != nil || lim == nil || *lim != q {
		t.Fatalf("UserQuotaLimit = %v, %v", lim, err)
	}
	if m.auditCount(domain.AuditUserQuotaChanged, user) != 1 {
		t.Fatal("quota audit row missing")
	}
	if err := m.mod.SetUserQuota(m.ctx, user, m.admin, "alasan uji", nil, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if got, _ = m.mod.UserQuotaOverride(m.ctx, user); got != nil {
		t.Fatalf("after reset = %v", *got)
	}
	// Unsuspend must not touch the quota either.
	if err := m.mod.SetUserQuota(m.ctx, user, m.admin, "alasan uji", &q, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := m.mod.Unsuspend(m.ctx, user, m.admin, "alasan uji", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if got, _ = m.mod.UserQuotaOverride(m.ctx, user); got == nil || *got != q {
		t.Fatal("unsuspend dropped the quota override")
	}

	var missing string
	if err := m.db.QueryRow(m.ctx, `SELECT gen_random_uuid()::text`).Scan(&missing); err != nil {
		t.Fatal(err)
	}
	if err := m.mod.SetUserQuota(m.ctx, missing, m.admin, "alasan uji", &q, time.Now().UTC()); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("missing user = %v", err)
	}
	if _, err := m.mod.UserQuotaOverride(m.ctx, missing); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("missing user get = %v", err)
	}
}

func TestStorageUsageSplitsActiveAndQuarantine(t *testing.T) {
	m := newModFixture(t)
	author := m.user("active")
	post := m.seed(author, time.Now().UTC())
	activeBefore, quarBefore, err := m.mod.StorageUsage(m.ctx)
	if err != nil {
		t.Fatal(err)
	}
	m.attach(m.upload(author), post, "none", 1000, 0)
	m.attach(m.upload(author), post, "quarantined", 400, 1)
	m.attach(m.upload(author), post, "purge_pending", 100, 2)
	active, quar, err := m.mod.StorageUsage(m.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if active-activeBefore != 1000 || quar-quarBefore != 500 {
		t.Fatalf("delta active=%d quarantine=%d; want 1000 and 500", active-activeBefore, quar-quarBefore)
	}
	total, _ := m.media.TotalBytes(m.ctx)
	if total != active+quar {
		t.Fatalf("TotalBytes %d != active+quarantine %d", total, active+quar)
	}
}

func TestStorageAlertRecordOncePerThresholdPerDate(t *testing.T) {
	m := newModFixture(t)
	// A far-future date keeps the test away from any real alert row.
	date := time.Date(2099, 1, 2, 0, 0, 0, 0, time.UTC)
	t.Cleanup(func() { _, _ = m.db.Exec(m.ctx, `DELETE FROM social_storage_alerts WHERE alert_date = $1`, date) })
	first, err := m.mod.RecordStorageAlert(m.ctx, 80, date)
	if err != nil || !first {
		t.Fatalf("first = %v, %v", first, err)
	}
	if again, err := m.mod.RecordStorageAlert(m.ctx, 80, date); err != nil || again {
		t.Fatalf("repeat = %v, %v", again, err)
	}
	if other, err := m.mod.RecordStorageAlert(m.ctx, 90, date); err != nil || !other {
		t.Fatalf("other threshold = %v, %v", other, err)
	}
	if err := m.mod.DeleteStorageAlert(m.ctx, 80, date); err != nil {
		t.Fatal(err)
	}
	if again, err := m.mod.RecordStorageAlert(m.ctx, 80, date); err != nil || !again {
		t.Fatalf("after delete = %v, %v", again, err)
	}
}
