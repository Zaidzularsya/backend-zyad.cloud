//go:build integration

package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"zyad.cloud/internal/modules/messaging/domain"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/database/testutil"
)

type dmFixture struct {
	db   *database.Pool
	repo *DMRepo
	a, b string
	ctx  context.Context
}

func newDMFixture(t *testing.T) dmFixture {
	t.Helper()
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	suffix := strings.ReplaceAll(testutil.UniqueCode("dm"), ".", "-")
	ids := make([]string, 2)
	for i := range ids {
		if err := db.QueryRow(ctx, `
			INSERT INTO users (name, email, username, status) VALUES ($1, $2, $3, 'active') RETURNING id::text
		`, fmt.Sprintf("DM User %d", i), fmt.Sprintf("dm%d-%s@x.test", i, suffix),
			fmt.Sprintf("dm%d%s", i, suffix[len(suffix)-8:])).Scan(&ids[i]); err != nil {
			t.Fatalf("insert user: %v", err)
		}
	}
	t.Cleanup(func() {
		c, cc := context.WithTimeout(context.Background(), 10*time.Second)
		defer cc()
		_, _ = db.Exec(c, `DELETE FROM users WHERE id = ANY($1::uuid[])`, ids)
	})
	return dmFixture{db: db, repo: NewDMRepo(db), a: ids[0], b: ids[1], ctx: ctx}
}

func newUUID(t *testing.T, db *database.Pool) string {
	t.Helper()
	var id string
	if err := db.QueryRow(context.Background(), `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f dmFixture) send(t *testing.T, conv, from, body string) domain.Message {
	t.Helper()
	m, created, err := f.repo.Send(f.ctx, conv, from, domain.Message{Body: body, ClientID: newUUID(t, f.db)})
	if err != nil || !created {
		t.Fatalf("send: created=%v err=%v", created, err)
	}
	return m
}

func (f dmFixture) conv(t *testing.T) string {
	t.Helper()
	id, _, err := f.repo.GetOrCreate(f.ctx, f.a, f.b)
	if err != nil {
		t.Fatalf("GetOrCreate: %v", err)
	}
	return id
}

func TestGetOrCreate_SamePairBothDirections(t *testing.T) {
	f := newDMFixture(t)
	id1, created1, err := f.repo.GetOrCreate(f.ctx, f.a, f.b)
	if err != nil {
		t.Fatal(err)
	}
	id2, created2, err := f.repo.GetOrCreate(f.ctx, f.b, f.a)
	if err != nil {
		t.Fatal(err)
	}
	if !created1 || created2 {
		t.Fatalf("created flags = %v, %v; want true, false", created1, created2)
	}
	if id1 != id2 {
		t.Fatalf("ids differ: %s vs %s", id1, id2)
	}
	peer, err := f.repo.IsParticipant(f.ctx, id1, f.a)
	if err != nil || peer != f.b {
		t.Fatalf("IsParticipant a: peer=%s err=%v", peer, err)
	}
	if _, _, err := f.repo.GetOrCreate(f.ctx, f.a, f.a); !errors.Is(err, domain.ErrSelfConversation) {
		t.Fatalf("self: %v", err)
	}
	if _, _, err := f.repo.GetOrCreate(f.ctx, f.a, newUUID(t, f.db)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
	if _, err := f.repo.IsParticipant(f.ctx, "not-a-uuid", f.a); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("bad uuid: %v", err)
	}
}

func TestGetOrCreate_ConcurrentSamePair(t *testing.T) {
	f := newDMFixture(t)
	var wg sync.WaitGroup
	ids := make([]string, 10)
	errs := make([]error, 10)
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			x, y := f.a, f.b
			if i%2 == 1 {
				x, y = y, x
			}
			ids[i], _, errs[i] = f.repo.GetOrCreate(f.ctx, x, y)
		}(i)
	}
	wg.Wait()
	for i := range ids {
		if errs[i] != nil {
			t.Fatalf("goroutine %d: %v", i, errs[i])
		}
		if ids[i] != ids[0] {
			t.Fatalf("id mismatch %s vs %s", ids[i], ids[0])
		}
	}
	var n int
	if err := f.db.QueryRow(f.ctx, `SELECT count(*) FROM dm_participants WHERE conversation_id = $1::uuid`, ids[0]).Scan(&n); err != nil || n != 2 {
		t.Fatalf("participants=%d err=%v", n, err)
	}
}

func TestSend_IdempotentClientID(t *testing.T) {
	f := newDMFixture(t)
	conv := f.conv(t)
	clientID := newUUID(t, f.db)
	m1, created, err := f.repo.Send(f.ctx, conv, f.a, domain.Message{Body: "halo", ClientID: clientID})
	if err != nil || !created {
		t.Fatalf("first: created=%v err=%v", created, err)
	}
	m2, created, err := f.repo.Send(f.ctx, conv, f.a, domain.Message{Body: "halo", ClientID: clientID})
	if err != nil || created {
		t.Fatalf("second: created=%v err=%v", created, err)
	}
	if m1.ID != m2.ID {
		t.Fatalf("message ids differ")
	}
	var msgs, unread int
	_ = f.db.QueryRow(f.ctx, `SELECT count(*) FROM dm_messages WHERE conversation_id = $1::uuid`, conv).Scan(&msgs)
	_ = f.db.QueryRow(f.ctx, `SELECT unread_count FROM dm_participants WHERE conversation_id = $1::uuid AND user_id = $2::uuid`, conv, f.b).Scan(&unread)
	if msgs != 1 || unread != 1 {
		t.Fatalf("messages=%d unread=%d", msgs, unread)
	}
	// Sender's own unread stays 0.
	if n, _ := f.repo.UnreadTotal(f.ctx, f.a); n != 0 {
		t.Fatalf("sender unread=%d", n)
	}
	// Same client_id in another conversation is a conflict.
	var c string
	_ = f.db.QueryRow(f.ctx, `INSERT INTO users (name, email, status) VALUES ('DM C', $1, 'active') RETURNING id`, "dmc-"+clientID+"@x.test").Scan(&c)
	t.Cleanup(func() { _, _ = f.db.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, c) })
	other, _, err := f.repo.GetOrCreate(f.ctx, f.a, c)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.repo.Send(f.ctx, other, f.a, domain.Message{Body: "x", ClientID: clientID}); !errors.Is(err, domain.ErrClientIDConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
}

func TestSend_NonParticipantNotFound(t *testing.T) {
	f := newDMFixture(t)
	conv := f.conv(t)
	if _, _, err := f.repo.Send(f.ctx, conv, newUUID(t, f.db), domain.Message{Body: "x", ClientID: newUUID(t, f.db)}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestClear_HidesHistoryOnlyForMe(t *testing.T) {
	f := newDMFixture(t)
	conv := f.conv(t)
	f.send(t, conv, f.a, "satu")
	f.send(t, conv, f.b, "dua")
	if err := f.repo.Clear(f.ctx, conv, f.a); err != nil {
		t.Fatal(err)
	}
	mine, err := f.repo.ListMessages(f.ctx, conv, f.a, nil, nil, 50)
	if err != nil || len(mine) != 0 {
		t.Fatalf("mine=%d err=%v", len(mine), err)
	}
	theirs, err := f.repo.ListMessages(f.ctx, conv, f.b, nil, nil, 50)
	if err != nil || len(theirs) != 2 {
		t.Fatalf("theirs=%d err=%v", len(theirs), err)
	}
	list, err := f.repo.ListConversations(f.ctx, f.a, nil, 20)
	if err != nil || len(list) != 0 {
		t.Fatalf("hidden conv listed: %d err=%v", len(list), err)
	}
	list, _ = f.repo.ListConversations(f.ctx, f.b, nil, 20)
	if len(list) != 1 || list[0].LastMessage == nil || list[0].Peer.ID != f.a {
		t.Fatalf("peer list wrong: %+v", list)
	}
}

func TestSend_UnhidesAfterClear(t *testing.T) {
	f := newDMFixture(t)
	conv := f.conv(t)
	f.send(t, conv, f.a, "lama")
	if err := f.repo.Clear(f.ctx, conv, f.a); err != nil {
		t.Fatal(err)
	}
	f.send(t, conv, f.b, "baru")
	list, err := f.repo.ListConversations(f.ctx, f.a, nil, 20)
	if err != nil || len(list) != 1 {
		t.Fatalf("list=%d err=%v", len(list), err)
	}
	if list[0].UnreadCount != 1 || list[0].LastMessage == nil || list[0].LastMessage.Body != "baru" {
		t.Fatalf("unexpected: %+v", list[0])
	}
	msgs, _ := f.repo.ListMessages(f.ctx, conv, f.a, nil, nil, 50)
	if len(msgs) != 1 || msgs[0].Body != "baru" {
		t.Fatalf("msgs=%+v", msgs)
	}
}

func TestListConversations_LastMessageHiddenWhenClearedAndNoNew(t *testing.T) {
	f := newDMFixture(t)
	conv := f.conv(t)
	f.send(t, conv, f.a, "x")
	// Clear hides, then GetOrCreate does not unhide; simulate unhide to inspect LastMessage.
	if err := f.repo.Clear(f.ctx, conv, f.a); err != nil {
		t.Fatal(err)
	}
	_, _ = f.db.Exec(f.ctx, `UPDATE dm_participants SET hidden = false WHERE conversation_id = $1::uuid`, conv)
	list, _ := f.repo.ListConversations(f.ctx, f.a, nil, 20)
	if len(list) != 1 || list[0].LastMessage != nil {
		t.Fatalf("expected nil last message: %+v", list)
	}
}

func TestListMessages_NotParticipant_NotFound(t *testing.T) {
	f := newDMFixture(t)
	conv := f.conv(t)
	if _, err := f.repo.ListMessages(f.ctx, conv, newUUID(t, f.db), nil, nil, 10); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	if _, err := f.repo.ListMessages(f.ctx, "bad", f.a, nil, nil, 10); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestListMessages_CursorOrder(t *testing.T) {
	f := newDMFixture(t)
	conv := f.conv(t)
	var sent []domain.Message
	for i := 0; i < 5; i++ {
		sent = append(sent, f.send(t, conv, f.a, fmt.Sprintf("m%d", i)))
	}
	page, err := f.repo.ListMessages(f.ctx, conv, f.b, nil, nil, 2)
	if err != nil || len(page) != 2 || page[0].Body != "m4" || page[1].Body != "m3" {
		t.Fatalf("newest page: %+v err=%v", page, err)
	}
	older, _ := f.repo.ListMessages(f.ctx, conv, f.b, &domain.Cursor{CreatedAt: page[1].CreatedAt, ID: page[1].ID}, nil, 10)
	if len(older) != 3 || older[0].Body != "m2" || older[2].Body != "m0" {
		t.Fatalf("before: %+v", older)
	}
	newer, _ := f.repo.ListMessages(f.ctx, conv, f.b, nil, &domain.Cursor{CreatedAt: sent[1].CreatedAt, ID: sent[1].ID}, 10)
	if len(newer) != 3 || newer[0].Body != "m2" || newer[2].Body != "m4" {
		t.Fatalf("after: %+v", newer)
	}
}

func TestMarkRead_ResetsUnread(t *testing.T) {
	f := newDMFixture(t)
	conv := f.conv(t)
	f.send(t, conv, f.a, "1")
	last := f.send(t, conv, f.a, "2")
	if n, _ := f.repo.UnreadTotal(f.ctx, f.b); n != 2 {
		t.Fatalf("unread=%d", n)
	}
	total, err := f.repo.MarkRead(f.ctx, conv, f.b, last.ID)
	if err != nil || total != 0 {
		t.Fatalf("total=%d err=%v", total, err)
	}
	var readID *string
	_ = f.db.QueryRow(f.ctx, `SELECT last_read_message_id::text FROM dm_participants WHERE conversation_id=$1::uuid AND user_id=$2::uuid`, conv, f.b).Scan(&readID)
	if readID == nil || *readID != last.ID {
		t.Fatalf("last_read_message_id=%v", readID)
	}
	// Message from another conversation / unknown id is rejected.
	if _, err := f.repo.MarkRead(f.ctx, conv, f.b, newUUID(t, f.db)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown message: %v", err)
	}
	if _, err := f.repo.MarkRead(f.ctx, conv, newUUID(t, f.db), last.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("non participant: %v", err)
	}
}

func TestListConversations_BlockedAndPaging(t *testing.T) {
	f := newDMFixture(t)
	conv := f.conv(t)
	f.send(t, conv, f.a, "hi")
	list, _ := f.repo.ListConversations(f.ctx, f.b, nil, 20)
	if len(list) != 1 || list[0].Blocked || list[0].Peer.Name != "DM User 0" || list[0].Peer.Username == "" {
		t.Fatalf("unexpected: %+v", list)
	}
	// Block in the reverse direction (a blocks b) still marks b's view as blocked.
	if _, err := f.db.Exec(f.ctx, `INSERT INTO social_blocks (blocker_user_id, blocked_user_id) VALUES ($1::uuid, $2::uuid)`, f.a, f.b); err != nil {
		t.Fatal(err)
	}
	list, _ = f.repo.ListConversations(f.ctx, f.b, nil, 20)
	if !list[0].Blocked {
		t.Fatalf("expected blocked")
	}
	list, _ = f.repo.ListConversations(f.ctx, f.a, nil, 20)
	if !list[0].Blocked {
		t.Fatalf("expected blocked for blocker")
	}
	// Cursor: a second conversation sorts first; paging by cursor returns the older one.
	var c string
	_ = f.db.QueryRow(f.ctx, `INSERT INTO users (name, email, status) VALUES ('DM C', $1, 'active') RETURNING id`, "dmp-"+newUUID(t, f.db)+"@x.test").Scan(&c)
	t.Cleanup(func() { _, _ = f.db.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, c) })
	conv2, _, _ := f.repo.GetOrCreate(f.ctx, f.b, c)
	f.send(t, conv2, c, "newer")
	first, _ := f.repo.ListConversations(f.ctx, f.b, nil, 1)
	if len(first) != 1 || first[0].ID != conv2 {
		t.Fatalf("first page: %+v", first)
	}
	second, _ := f.repo.ListConversations(f.ctx, f.b, &domain.Cursor{CreatedAt: first[0].UpdatedAt, ID: first[0].ID}, 1)
	if len(second) != 1 || second[0].ID != conv {
		t.Fatalf("second page: %+v", second)
	}
}

func TestUppercaseIDsAreNormalized(t *testing.T) {
	f := newDMFixture(t)
	up := strings.ToUpper
	if _, _, err := f.repo.GetOrCreate(f.ctx, f.a, up(f.a)); !errors.Is(err, domain.ErrSelfConversation) {
		t.Fatalf("self with different case: %v", err)
	}
	id1, _, err := f.repo.GetOrCreate(f.ctx, up(f.a), f.b)
	if err != nil {
		t.Fatalf("upper A: %v", err)
	}
	id2, _, err := f.repo.GetOrCreate(f.ctx, f.b, up(f.a))
	if err != nil || id1 != id2 {
		t.Fatalf("upper B: %s vs %s err=%v", id1, id2, err)
	}
	clientID := newUUID(t, f.db)
	m1, created, err := f.repo.Send(f.ctx, id1, f.a, domain.Message{Body: "hi", ClientID: clientID})
	if err != nil || !created {
		t.Fatalf("send: %v", err)
	}
	m2, created, err := f.repo.Send(f.ctx, up(id1), up(f.a), domain.Message{Body: "hi", ClientID: up(clientID)})
	if err != nil || created || m2.ID != m1.ID {
		t.Fatalf("retry upper: created=%v err=%v", created, err)
	}
	if _, err := f.repo.IsParticipant(f.ctx, up(id1), up(f.b)); err != nil {
		t.Fatalf("IsParticipant upper: %v", err)
	}
}

func (f dmFixture) dmPhoto(t *testing.T, owner string) string {
	t.Helper()
	var id string
	if err := f.db.QueryRow(f.ctx, `
		INSERT INTO social_media_objects (owner_user_id, kind, status, key_1080, key_320, width, height)
		VALUES ($1::uuid, 'dm_photo', 'ready', 'photo/x_1080.webp', 'photo/x_320.webp', 800, 600) RETURNING id::text`, owner).Scan(&id); err != nil {
		t.Fatalf("insert dm photo: %v", err)
	}
	return id
}

func TestGetConversation_ReturnsPeerAndHidden(t *testing.T) {
	f := newDMFixture(t)
	conv := f.conv(t)
	f.send(t, conv, f.a, "hello")
	cv, err := f.repo.GetConversation(f.ctx, conv, f.b)
	if err != nil || cv.ID != conv || cv.Peer.ID != f.a || cv.LastMessage == nil || cv.LastMessage.Body != "hello" || cv.UnreadCount != 1 {
		t.Fatalf("get: %+v err=%v", cv, err)
	}
	// Hidden (cleared) conversations are still returned by id.
	if err := f.repo.Clear(f.ctx, conv, f.b); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.GetConversation(f.ctx, conv, f.b); err != nil {
		t.Fatalf("hidden: %v", err)
	}
	if _, err := f.repo.GetConversation(f.ctx, conv, newUUID(t, f.db)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("non participant: %v", err)
	}
}

func TestMediaUsedByOtherMessage(t *testing.T) {
	f := newDMFixture(t)
	conv := f.conv(t)
	media := f.dmPhoto(t, f.a)
	used, err := f.repo.MediaUsedByOtherMessage(f.ctx, media, f.a, newUUID(t, f.db))
	if err != nil || used {
		t.Fatalf("fresh: used=%v err=%v", used, err)
	}
	client := newUUID(t, f.db)
	if _, _, err := f.repo.Send(f.ctx, conv, f.a, domain.Message{ClientID: client, MediaID: &media}); err != nil {
		t.Fatal(err)
	}
	if used, _ := f.repo.MediaUsedByOtherMessage(f.ctx, media, f.a, client); used {
		t.Fatalf("retry of the same message must not count as another message")
	}
	if used, _ := f.repo.MediaUsedByOtherMessage(f.ctx, media, f.a, newUUID(t, f.db)); !used {
		t.Fatalf("expected used by another message")
	}
}

func TestCanAccessMedia(t *testing.T) {
	f := newDMFixture(t)
	conv := f.conv(t)
	media := f.dmPhoto(t, f.a)
	if err := f.repo.CanAccessMedia(f.ctx, media, f.b); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unsent media: %v", err)
	}
	if _, _, err := f.repo.Send(f.ctx, conv, f.a, domain.Message{ClientID: newUUID(t, f.db), MediaID: &media}); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{f.a, f.b} {
		if err := f.repo.CanAccessMedia(f.ctx, media, u); err != nil {
			t.Fatalf("participant %s: %v", u, err)
		}
	}
	if err := f.repo.CanAccessMedia(f.ctx, media, newUUID(t, f.db)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("outsider: %v", err)
	}
	// After clearing, the message is gone from b's history and so is the photo.
	if err := f.repo.Clear(f.ctx, conv, f.b); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.CanAccessMedia(f.ctx, media, f.b); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cleared: %v", err)
	}
	if err := f.repo.CanAccessMedia(f.ctx, "nope", f.a); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("bad id: %v", err)
	}
}

func TestGetOrCreate_PeerSeesConversationOnlyAfterFirstMessage(t *testing.T) {
	f := newDMFixture(t)
	conv := f.conv(t) // a starts with b
	mine, err := f.repo.ListConversations(f.ctx, f.a, nil, 20)
	if err != nil || len(mine) != 1 || mine[0].ID != conv {
		t.Fatalf("starter list=%+v err=%v", mine, err)
	}
	theirs, err := f.repo.ListConversations(f.ctx, f.b, nil, 20)
	if err != nil || len(theirs) != 0 {
		t.Fatalf("peer sees an empty conversation: %+v err=%v", theirs, err)
	}
	// Starting again from b's side must not reveal it either.
	if _, _, err := f.repo.GetOrCreate(f.ctx, f.b, f.a); err != nil {
		t.Fatal(err)
	}
	if theirs, _ = f.repo.ListConversations(f.ctx, f.b, nil, 20); len(theirs) != 0 {
		t.Fatalf("re-start revealed the conversation: %+v", theirs)
	}
	f.send(t, conv, f.a, "halo")
	theirs, err = f.repo.ListConversations(f.ctx, f.b, nil, 20)
	if err != nil || len(theirs) != 1 || theirs[0].UnreadCount != 1 {
		t.Fatalf("after first message: %+v err=%v", theirs, err)
	}
}

func TestSend_MediaAlreadyAttached_ErrMediaInUse(t *testing.T) {
	f := newDMFixture(t)
	conv := f.conv(t)
	media := f.dmPhoto(t, f.a)
	client := newUUID(t, f.db)
	first, created, err := f.repo.Send(f.ctx, conv, f.a, domain.Message{ClientID: client, MediaID: &media})
	if err != nil || !created {
		t.Fatalf("first: created=%v err=%v", created, err)
	}
	// Retry with the same client_id still returns the stored message.
	again, created, err := f.repo.Send(f.ctx, conv, f.a, domain.Message{ClientID: client, MediaID: &media})
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("retry: created=%v err=%v id=%s", created, err, again.ID)
	}
	// Another message with the same photo is rejected by the unique index.
	if _, _, err := f.repo.Send(f.ctx, conv, f.a, domain.Message{ClientID: newUUID(t, f.db), MediaID: &media}); !errors.Is(err, domain.ErrMediaInUse) {
		t.Fatalf("reuse: %v", err)
	}
	var n int
	if err := f.db.QueryRow(f.ctx, `SELECT count(*) FROM dm_messages WHERE media_id = $1::uuid`, media).Scan(&n); err != nil || n != 1 {
		t.Fatalf("messages with media=%d err=%v", n, err)
	}
}

func TestSend_LastMessageDoesNotMoveBackwards(t *testing.T) {
	f := newDMFixture(t)
	conv := f.conv(t)
	newer := f.send(t, conv, f.b, "newer")
	// Simulate a concurrent send whose message sorts after the one below but
	// whose conversation update committed first: push last_message_at ahead.
	ahead := newer.CreatedAt.Add(time.Hour)
	if _, err := f.db.Exec(f.ctx, `UPDATE dm_conversations SET last_message_at = $2 WHERE id = $1::uuid`, conv, ahead); err != nil {
		t.Fatal(err)
	}
	f.send(t, conv, f.a, "late")
	var lastID string
	var lastAt time.Time
	if err := f.db.QueryRow(f.ctx, `SELECT last_message_id::text, last_message_at FROM dm_conversations WHERE id = $1::uuid`, conv).Scan(&lastID, &lastAt); err != nil {
		t.Fatal(err)
	}
	if lastID != newer.ID || !lastAt.Equal(ahead) {
		t.Fatalf("last message moved backwards: id=%s at=%s", lastID, lastAt)
	}
}

func TestClear_UsesDatabaseClock(t *testing.T) {
	f := newDMFixture(t)
	conv := f.conv(t)
	f.send(t, conv, f.a, "before")
	if err := f.repo.Clear(f.ctx, conv, f.a); err != nil {
		t.Fatal(err)
	}
	var clearedAfterLast bool
	if err := f.db.QueryRow(f.ctx, `
		SELECT p.cleared_before >= c.last_message_at FROM dm_participants p
		JOIN dm_conversations c ON c.id = p.conversation_id
		WHERE p.conversation_id = $1::uuid AND p.user_id = $2::uuid`, conv, f.a).Scan(&clearedAfterLast); err != nil || !clearedAfterLast {
		t.Fatalf("cleared_before not after last message: %v err=%v", clearedAfterLast, err)
	}
	f.send(t, conv, f.b, "after")
	msgs, err := f.repo.ListMessages(f.ctx, conv, f.a, nil, nil, 50)
	if err != nil || len(msgs) != 1 || msgs[0].Body != "after" {
		t.Fatalf("msgs=%+v err=%v", msgs, err)
	}
}
