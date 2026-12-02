//go:build integration

package repository

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

func countEvents(t *testing.T, f *postFixture, userID string) int {
	t.Helper()
	var n int
	if err := f.db.QueryRow(f.ctx, `SELECT count(*) FROM social_events WHERE user_id = $1::uuid`, userID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestEventInsertIgnoresUnknownPost(t *testing.T) {
	f := newPostFixture(t)
	author := f.user("active")
	post := f.seed(author, time.Now())
	t.Cleanup(func() {
		_, _ = f.db.Exec(context.Background(), `DELETE FROM social_events WHERE user_id = $1::uuid`, author)
	})
	dwell := 900
	now := time.Now().UTC()
	err := NewEventRepository(f.db).Insert(f.ctx, []domain.Event{
		{UserID: &author, PostID: post, Type: "impression", Surface: "global", CreatedAt: now},
		{UserID: &author, PostID: post, Type: "view", Surface: "profile", DwellMS: &dwell, CreatedAt: now},
		{UserID: &author, PostID: "99999999-9999-4999-8999-999999999999", Type: "impression", Surface: "global", CreatedAt: now},
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := countEvents(t, f, author); n != 2 {
		t.Fatalf("rows = %d, want 2", n)
	}
}

func dropTestPartitions(f *postFixture, names ...string) {
	for _, n := range names {
		_, _ = f.db.Exec(context.Background(), `DROP TABLE IF EXISTS `+n)
	}
	_, _ = f.db.Exec(context.Background(), `DELETE FROM social_events_default WHERE created_at >= '2031-01-01' AND created_at < '2032-01-01'`)
}

// Tests that use a far-future "now" pass a huge retention so they never drop the
// real current-month partitions the migration created.
func TestEnsurePartitionsCreatesAndIsIdempotent(t *testing.T) {
	f := newPostFixture(t)
	r := NewEventRepository(f.db)
	names := []string{"social_events_203103", "social_events_203104", "social_events_203105"}
	dropTestPartitions(f, names...)
	t.Cleanup(func() { dropTestPartitions(f, names...) })

	now := time.Date(2031, 3, 15, 10, 0, 0, 0, time.UTC)
	created, _, err := r.EnsurePartitions(f.ctx, now, 2, 1200)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(created, ",") != strings.Join(names, ",") {
		t.Fatalf("created = %v", created)
	}
	created, _, err = r.EnsurePartitions(f.ctx, now, 2, 1200)
	if err != nil || len(created) != 0 {
		t.Fatalf("second run created=%v err=%v", created, err)
	}
}

func TestEnsurePartitionsDropsOldMonthlyNeverDefault(t *testing.T) {
	f := newPostFixture(t)
	r := NewEventRepository(f.db)
	dropTestPartitions(f, "social_events_202410")
	t.Cleanup(func() { dropTestPartitions(f, "social_events_202410") })

	if _, _, err := r.EnsurePartitions(f.ctx, time.Date(2024, 10, 15, 0, 0, 0, 0, time.UTC), 0, 1200); err != nil {
		t.Fatal(err)
	}
	_, dropped, err := r.EnsurePartitions(f.ctx, time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), 2, 12)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range dropped {
		if d == "social_events_202410" {
			found = true
		}
		if d == "social_events_default" {
			t.Fatal("default partition must never be dropped")
		}
	}
	if !found {
		t.Fatalf("dropped = %v, want social_events_202410", dropped)
	}
	var n int
	_ = f.db.QueryRow(f.ctx, `SELECT count(*) FROM pg_inherits WHERE inhparent = 'social_events'::regclass AND inhrelid = 'social_events_default'::regclass`).Scan(&n)
	if n != 1 {
		t.Fatal("default partition missing")
	}
}

func TestEnsurePartitionsMovesDefaultRowsIntoNewPartition(t *testing.T) {
	f := newPostFixture(t)
	r := NewEventRepository(f.db)
	names := []string{"social_events_203103", "social_events_203104", "social_events_203105"}
	dropTestPartitions(f, names...)
	t.Cleanup(func() { dropTestPartitions(f, names...) })

	// 2031-04 has no partition yet, so this row lands in the default partition.
	at := time.Date(2031, 4, 10, 8, 0, 0, 0, time.UTC)
	if _, err := f.db.Exec(f.ctx, `INSERT INTO social_events (type, surface, created_at) VALUES ('impression','global',$1)`, at); err != nil {
		t.Fatal(err)
	}
	var where string
	if err := f.db.QueryRow(f.ctx, `SELECT tableoid::regclass::text FROM social_events WHERE created_at = $1`, at).Scan(&where); err != nil || where != "social_events_default" {
		t.Fatalf("precondition: row in %q err=%v", where, err)
	}
	if _, _, err := r.EnsurePartitions(f.ctx, time.Date(2031, 3, 15, 0, 0, 0, 0, time.UTC), 2, 1200); err != nil {
		t.Fatalf("EnsurePartitions with rows in default: %v", err)
	}
	if err := f.db.QueryRow(f.ctx, `SELECT tableoid::regclass::text FROM social_events WHERE created_at = $1`, at).Scan(&where); err != nil {
		t.Fatal(err)
	}
	if where != "social_events_203104" {
		t.Fatalf("row in %q, want social_events_203104", where)
	}
	var n int
	_ = f.db.QueryRow(f.ctx, fmt.Sprintf(`SELECT count(*) FROM social_events_default WHERE created_at = '%s'`, at.Format(time.RFC3339))).Scan(&n)
	if n != 0 {
		t.Fatalf("row still in default: %d", n)
	}
}

// A caller clock far ahead must not drop live months: the cut-off uses the
// earlier of the given now and the database clock.
func TestEnsurePartitionsCutoffUsesEarlierClock(t *testing.T) {
	f := newPostFixture(t)
	r := NewEventRepository(f.db)
	current := "social_events_" + time.Now().UTC().Format("200601")
	dropTestPartitions(f, "social_events_204001")
	t.Cleanup(func() { dropTestPartitions(f, "social_events_204001") })
	if _, _, err := r.EnsurePartitions(f.ctx, time.Now(), 0, 12); err != nil {
		t.Fatal(err)
	}

	_, dropped, err := r.EnsurePartitions(f.ctx, time.Date(2040, 1, 15, 0, 0, 0, 0, time.UTC), 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dropped {
		if d == current {
			t.Fatalf("dropped live partition %s (dropped=%v)", current, dropped)
		}
	}
	var exists bool
	if err := f.db.QueryRow(f.ctx, `SELECT to_regclass($1) IS NOT NULL`, current).Scan(&exists); err != nil || !exists {
		t.Fatalf("%s exists=%v err=%v", current, exists, err)
	}
}
