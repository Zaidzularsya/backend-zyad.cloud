//go:build integration

package repository

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"zyad.cloud/internal/modules/inbox/domain"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/database/testutil"
)

type inboxFixture struct {
	t     *testing.T
	ctx   context.Context
	db    *database.Pool
	repo  *NotificationRepository
	users []string
}

func newInboxFixture(t *testing.T, n int) *inboxFixture {
	t.Helper()
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	f := &inboxFixture{t: t, ctx: ctx, db: db, repo: NewNotificationRepository(db)}
	suffix := testutil.UniqueCode("inbox")
	for i := 0; i < n; i++ {
		var id string
		if err := db.QueryRow(ctx, `INSERT INTO users (name, email, status) VALUES ('Inbox Test', $1, 'active') RETURNING id::text`,
			fmt.Sprintf("inbox%d-%s@x.test", i, suffix)).Scan(&id); err != nil {
			t.Fatalf("insert user: %v", err)
		}
		f.users = append(f.users, id)
	}
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_, _ = db.Exec(c, `DELETE FROM users WHERE id = ANY($1::uuid[])`, f.users)
	})
	return f
}

func (f *inboxFixture) like(owner, actor, target string) bool {
	f.t.Helper()
	ok, err := f.repo.Insert(f.ctx, domain.Entry{
		UserID: owner, ActorUserID: actor, Type: domain.TypeLike, TargetType: "post", TargetID: target,
		GroupKey: "like:" + target,
	})
	if err != nil {
		f.t.Fatalf("Insert: %v", err)
	}
	return ok
}

func (f *inboxFixture) newUUID() string {
	var id string
	if err := f.db.QueryRow(f.ctx, `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func TestUpsertGrouped_MergesActors(t *testing.T) {
	f := newInboxFixture(t, 4)
	owner, target := f.users[0], f.newUUID()
	for _, a := range f.users[1:] {
		f.like(owner, a, target)
	}
	items, err := f.repo.List(f.ctx, owner, nil, 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("items=%d err=%v", len(items), err)
	}
	if items[0].ActorCount != 3 || items[0].Actor == nil || items[0].Actor.ID != f.users[3] {
		t.Fatalf("count=%d actor=%+v, want 3 / last actor", items[0].ActorCount, items[0].Actor)
	}
}

func TestUpsertGrouped_SameActorTwice(t *testing.T) {
	f := newInboxFixture(t, 2)
	owner, target := f.users[0], f.newUUID()
	f.like(owner, f.users[1], target)
	f.like(owner, f.users[1], target)
	items, _ := f.repo.List(f.ctx, owner, nil, 10)
	if len(items) != 1 || items[0].ActorCount != 1 {
		t.Fatalf("items=%+v", items)
	}
}

func TestUpsertGrouped_AfterRead_NewRow(t *testing.T) {
	f := newInboxFixture(t, 3)
	owner, target := f.users[0], f.newUUID()
	f.like(owner, f.users[1], target)
	if n, err := f.repo.MarkRead(f.ctx, owner, nil); err != nil || n != 1 {
		t.Fatalf("MarkRead = %d, %v", n, err)
	}
	f.like(owner, f.users[2], target)
	items, _ := f.repo.List(f.ctx, owner, nil, 10)
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2", len(items))
	}
	if c, _ := f.repo.UnreadCount(f.ctx, owner); c != 1 {
		t.Fatalf("unread = %d, want 1", c)
	}
}

func TestUpsertGrouped_Concurrent(t *testing.T) {
	f := newInboxFixture(t, 9)
	owner, target := f.users[0], f.newUUID()
	var wg sync.WaitGroup
	for _, a := range f.users[1:] {
		wg.Add(1)
		go func(a string) {
			defer wg.Done()
			f.like(owner, a, target)
		}(a)
	}
	wg.Wait()
	items, _ := f.repo.List(f.ctx, owner, nil, 10)
	if len(items) != 1 || items[0].ActorCount != 8 {
		t.Fatalf("items=%d count=%d", len(items), func() int {
			if len(items) > 0 {
				return items[0].ActorCount
			}
			return -1
		}())
	}
}

func TestDedupe_SecondInsertIgnored(t *testing.T) {
	f := newInboxFixture(t, 1)
	e := domain.Entry{UserID: f.users[0], Type: domain.TypeInvoiceDue, DedupeKey: "inv:" + f.newUUID(), Data: map[string]any{"n": 1}}
	if ok, err := f.repo.Insert(f.ctx, e); err != nil || !ok {
		t.Fatalf("first = %v, %v", ok, err)
	}
	if ok, err := f.repo.Insert(f.ctx, e); err != nil || ok {
		t.Fatalf("second = %v, %v; want ignored", ok, err)
	}
	items, _ := f.repo.List(f.ctx, f.users[0], nil, 10)
	if len(items) != 1 || items[0].Data["n"] != float64(1) {
		t.Fatalf("items = %+v", items)
	}
}

func TestList_HidesOrgNotificationsAfterLeavingOrg(t *testing.T) {
	f := newInboxFixture(t, 1)
	user := f.users[0]
	var orgID string
	if err := f.db.QueryRow(f.ctx, `
		INSERT INTO organizations (type, slug, name, status, data_placement)
		VALUES ('customer', $1, 'Inbox Test Org', 'active', 'shared') RETURNING id::text`,
		fmt.Sprintf("inbox-%d", time.Now().UnixNano())).Scan(&orgID); err != nil {
		t.Fatalf("insert org: %v", err)
	}
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_, _ = f.db.Exec(c, `DELETE FROM organizations WHERE id = $1::uuid`, orgID)
	})
	if _, err := f.db.Exec(f.ctx, `INSERT INTO organization_memberships (organization_id, user_id, status) VALUES ($1::uuid, $2::uuid, 'active')`, orgID, user); err != nil {
		t.Fatalf("insert membership: %v", err)
	}
	for _, e := range []domain.Entry{
		{UserID: user, Type: domain.TypeLeadAssigned, OrganizationID: orgID, TargetType: "lead"},
		{UserID: user, Type: domain.TypeFollow, TargetType: "user"},
	} {
		if _, err := f.repo.Insert(f.ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if items, _ := f.repo.List(f.ctx, user, nil, 10); len(items) != 2 {
		t.Fatalf("before leaving: %d items", len(items))
	}
	if _, err := f.db.Exec(f.ctx, `UPDATE organization_memberships SET status = 'removed' WHERE organization_id = $1::uuid AND user_id = $2::uuid`, orgID, user); err != nil {
		t.Fatal(err)
	}
	items, _ := f.repo.List(f.ctx, user, nil, 10)
	if len(items) != 1 || items[0].Type != domain.TypeFollow {
		t.Fatalf("after leaving: %+v", items)
	}
	if c, _ := f.repo.UnreadCount(f.ctx, user); c != 1 {
		t.Fatalf("unread after leaving = %d, want 1", c)
	}
}

func TestList_IsolatedPerUser(t *testing.T) {
	f := newInboxFixture(t, 2)
	if _, err := f.repo.Insert(f.ctx, domain.Entry{UserID: f.users[0], Type: domain.TypeFollow, ActorUserID: f.users[1]}); err != nil {
		t.Fatal(err)
	}
	if items, _ := f.repo.List(f.ctx, f.users[1], nil, 10); len(items) != 0 {
		t.Fatalf("other user sees %d rows", len(items))
	}
	if c, _ := f.repo.UnreadCount(f.ctx, f.users[1]); c != 0 {
		t.Fatalf("other user unread = %d", c)
	}
	items, _ := f.repo.List(f.ctx, f.users[0], nil, 10)
	if len(items) != 1 {
		t.Fatal("owner lost row")
	}
	// MarkRead by another user must not touch the row.
	if n, err := f.repo.MarkRead(f.ctx, f.users[1], []string{items[0].ID, "not-a-uuid"}); err != nil || n != 0 {
		t.Fatalf("foreign MarkRead = %d, %v", n, err)
	}
	if c, _ := f.repo.UnreadCount(f.ctx, f.users[0]); c != 1 {
		t.Fatalf("owner unread = %d, want 1", c)
	}
	if n, err := f.repo.MarkRead(f.ctx, f.users[0], []string{"not-a-uuid"}); err != nil || n != 0 {
		t.Fatalf("invalid id MarkRead = %d, %v", n, err)
	}
}

func TestFollowedBack_BatchSubset(t *testing.T) {
	f := newInboxFixture(t, 3)
	owner := f.users[0]
	if _, err := f.db.Exec(f.ctx, `INSERT INTO social_follows (follower_user_id, followee_user_id) VALUES ($1::uuid, $2::uuid)`,
		owner, f.users[1]); err != nil {
		t.Fatalf("insert follow: %v", err)
	}
	got, err := f.repo.FollowedBack(f.ctx, owner, []string{f.users[1], f.users[2], "not-a-uuid"})
	if err != nil || len(got) != 1 || !got[f.users[1]] {
		t.Fatalf("FollowedBack = %v, %v", got, err)
	}
}
