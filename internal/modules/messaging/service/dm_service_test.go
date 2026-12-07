package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"zyad.cloud/internal/core/realtime/userbus"
	"zyad.cloud/internal/modules/messaging/domain"
)

const (
	me     = "11111111-1111-4111-8111-111111111111"
	peer   = "22222222-2222-4222-8222-222222222222"
	conv   = "33333333-3333-4333-8333-333333333333"
	client = "44444444-4444-4444-8444-444444444444"
	media  = "55555555-5555-4555-8555-555555555555"
)

var testNow = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

type fakeRepo struct {
	domain.DMRepository
	sent      []domain.Message
	created   bool
	unread    map[string]int
	mediaUsed bool
	access    error
	sendErr   error
}

func (f *fakeRepo) IsParticipant(_ context.Context, convID, userID string) (string, error) {
	if convID == conv && userID == me {
		return peer, nil
	}
	if convID == conv && userID == peer {
		return me, nil
	}
	return "", domain.ErrNotFound
}

func (f *fakeRepo) GetOrCreate(_ context.Context, a, b string) (string, bool, error) {
	return conv, f.created, nil
}

func (f *fakeRepo) GetConversation(_ context.Context, convID, userID string) (domain.Conversation, error) {
	return domain.Conversation{ID: convID, Peer: domain.Peer{ID: peer, Name: "Peer"}}, nil
}

func (f *fakeRepo) Send(_ context.Context, convID, senderID string, m domain.Message) (domain.Message, bool, error) {
	if f.sendErr != nil {
		return domain.Message{}, false, f.sendErr
	}
	m.ID, m.ConversationID, m.SenderUserID, m.CreatedAt = "66666666-6666-4666-8666-666666666666", convID, senderID, testNow
	f.sent = append(f.sent, m)
	return m, f.created, nil
}

func (f *fakeRepo) UnreadTotal(_ context.Context, userID string) (int, error) {
	return f.unread[userID], nil
}

func (f *fakeRepo) MediaUsedByOtherMessage(context.Context, string, string, string) (bool, error) {
	return f.mediaUsed, nil
}

func (f *fakeRepo) CanAccessMedia(_ context.Context, mediaID, userID string) error {
	if f.access != nil {
		return f.access
	}
	if userID != me && userID != peer {
		return domain.ErrNotFound
	}
	return nil
}

type fakeBlocks struct{ blocked map[[2]string]bool }

func (f fakeBlocks) IsBlockedEitherWay(_ context.Context, a, b string) (bool, error) {
	return f.blocked[[2]string{a, b}] || f.blocked[[2]string{b, a}], nil
}

type fakeUsers struct{}

func (fakeUsers) IsActiveUser(_ context.Context, id string) (bool, error) {
	return id == me || id == peer, nil
}

type fakeSuspension struct{ suspended bool }

func (f fakeSuspension) IsSuspended(context.Context, string, time.Time) (bool, error) {
	return f.suspended, nil
}

type fakeMedia struct{ photos map[string]domain.DMPhoto }

func (f fakeMedia) DMPhotos(_ context.Context, ids []string) (map[string]domain.DMPhoto, error) {
	out := map[string]domain.DMPhoto{}
	for _, id := range ids {
		if p, ok := f.photos[id]; ok {
			out[id] = p
		}
	}
	return out, nil
}

func (f fakeMedia) QueueDMPhoto(_ context.Context, id, owner string) (domain.DMPhoto, error) {
	p, ok := f.photos[id]
	if !ok || p.OwnerUserID != owner {
		return domain.DMPhoto{}, domain.ErrNotFound
	}
	return p, nil
}

type fakePresigner struct{ key string }

func (f *fakePresigner) PresignDMPhoto(_ context.Context, key string) (string, time.Time, error) {
	f.key = key
	return "https://s3.test/" + key, testNow.Add(5 * time.Minute), nil
}

type recordingBus struct {
	mu     sync.Mutex
	events map[string][]userbus.Event
}

func (b *recordingBus) PublishUser(_ context.Context, userID string, ev userbus.Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events[userID] = append(b.events[userID], ev)
}

type fixture struct {
	svc   *DMService
	repo  *fakeRepo
	bus   *recordingBus
	pre   *fakePresigner
	block fakeBlocks
}

func newFixture() *fixture {
	f := &fixture{
		repo:  &fakeRepo{created: true, unread: map[string]int{peer: 3}},
		bus:   &recordingBus{events: map[string][]userbus.Event{}},
		pre:   &fakePresigner{},
		block: fakeBlocks{blocked: map[[2]string]bool{}},
	}
	readyMine := domain.DMPhoto{ID: media, OwnerUserID: me, Status: domain.DMPhotoReady, Width: 1080, Height: 720, Key1080: "photo/2026/12/m_1080.webp"}
	f.svc = NewDMService(f.repo, Deps{
		Blocks:     f.block,
		Users:      fakeUsers{},
		Suspension: fakeSuspension{},
		Media:      fakeMedia{photos: map[string]domain.DMPhoto{media: readyMine}},
		Presigner:  f.pre,
		Bus:        f.bus,
		Clock:      func() time.Time { return testNow },
	})
	return f
}

func TestStart_Self_Invalid(t *testing.T) {
	f := newFixture()
	if _, _, err := f.svc.Start(context.Background(), me, me); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	if _, _, err := f.svc.Start(context.Background(), me, "not-a-uuid"); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("bad id err = %v, want ErrInvalid", err)
	}
	if _, _, err := f.svc.Start(context.Background(), me, "77777777-7777-4777-8777-777777777777"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown user err = %v, want ErrNotFound", err)
	}
}

func TestStart_Blocked_EitherDirection(t *testing.T) {
	for _, pair := range [][2]string{{me, peer}, {peer, me}} {
		f := newFixture()
		f.block.blocked[pair] = true
		if _, _, err := f.svc.Start(context.Background(), me, peer); !errors.Is(err, domain.ErrBlocked) {
			t.Fatalf("%v: err = %v, want ErrBlocked", pair, err)
		}
	}
	f := newFixture()
	cv, created, err := f.svc.Start(context.Background(), me, peer)
	if err != nil || !created || cv.ID != conv || cv.Peer.ID != peer {
		t.Fatalf("start = %+v %v %v", cv, created, err)
	}
}

func TestSend_Blocked(t *testing.T) {
	f := newFixture()
	f.block.blocked[[2]string{peer, me}] = true
	_, _, err := f.svc.Send(context.Background(), me, conv, SendInput{ClientID: client, Body: "hi"})
	if !errors.Is(err, domain.ErrBlocked) || len(f.repo.sent) != 0 {
		t.Fatalf("err = %v sent=%d, want ErrBlocked and nothing sent", err, len(f.repo.sent))
	}
}

func TestSend_EmptyBodyNoMedia_Invalid(t *testing.T) {
	f := newFixture()
	for _, body := range []string{"", "   \n\t"} {
		if _, _, err := f.svc.Send(context.Background(), me, conv, SendInput{ClientID: client, Body: body}); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("body %q: err = %v, want ErrInvalid", body, err)
		}
	}
	if _, _, err := f.svc.Send(context.Background(), me, conv, SendInput{ClientID: "nope", Body: "hi"}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("bad client_id: err = %v", err)
	}
	if len(f.repo.sent) != 0 {
		t.Fatal("nothing must be sent")
	}
}

func TestSend_Body4001Runes_Invalid(t *testing.T) {
	f := newFixture()
	if _, _, err := f.svc.Send(context.Background(), me, conv, SendInput{ClientID: client, Body: strings.Repeat("é", 4001)}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	msg, _, err := f.svc.Send(context.Background(), me, conv, SendInput{ClientID: client, Body: "  " + strings.Repeat("é", 4000) + "  "})
	if err != nil || msg.Body != strings.Repeat("é", 4000) {
		t.Fatalf("4000 runes: err = %v len=%d", err, len([]rune(msg.Body)))
	}
}

func TestSend_MediaOfOtherUser_Invalid(t *testing.T) {
	f := newFixture()
	theirs := "88888888-8888-4888-8888-888888888888"
	processing := "99999999-9999-4999-8999-999999999999"
	f.svc.media = fakeMedia{photos: map[string]domain.DMPhoto{
		media:      {ID: media, OwnerUserID: me, Status: domain.DMPhotoReady, Width: 1080, Height: 720, Key1080: "k"},
		theirs:     {ID: theirs, OwnerUserID: peer, Status: domain.DMPhotoReady, Key1080: "k"},
		processing: {ID: processing, OwnerUserID: me, Status: "processing"},
	}}
	for _, id := range []string{theirs, processing, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "x"} {
		id := id
		if _, _, err := f.svc.Send(context.Background(), me, conv, SendInput{ClientID: client, MediaID: &id}); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("media %s: err = %v, want ErrInvalid", id, err)
		}
	}
	f.repo.mediaUsed = true
	m := media
	if _, _, err := f.svc.Send(context.Background(), me, conv, SendInput{ClientID: client, MediaID: &m}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("used media: err = %v, want ErrInvalid", err)
	}
	if len(f.repo.sent) != 0 {
		t.Fatal("nothing must be sent")
	}
	f.repo.mediaUsed = false
	msg, _, err := f.svc.Send(context.Background(), me, conv, SendInput{ClientID: client, MediaID: &m})
	if err != nil || msg.Media == nil || msg.Media.ID != media || msg.Media.Width != 1080 || msg.Media.Height != 720 {
		t.Fatalf("own ready media: %+v err=%v", msg, err)
	}
}

func TestSend_NonParticipantAndSuspended(t *testing.T) {
	f := newFixture()
	if _, _, err := f.svc.Send(context.Background(), "77777777-7777-4777-8777-777777777777", conv, SendInput{ClientID: client, Body: "x"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("non participant: %v", err)
	}
	f.svc.suspension = fakeSuspension{suspended: true}
	if _, _, err := f.svc.Send(context.Background(), me, conv, SendInput{ClientID: client, Body: "x"}); !errors.Is(err, domain.ErrSuspended) {
		t.Fatalf("suspended: %v", err)
	}
}

func TestSend_PublishesToBothParticipants(t *testing.T) {
	f := newFixture()
	msg, created, err := f.svc.Send(context.Background(), me, conv, SendInput{ClientID: client, Body: " hi "})
	if err != nil || !created {
		t.Fatalf("send: %v created=%v", err, created)
	}
	for _, u := range []string{me, peer} {
		evs := f.bus.events[u]
		if len(evs) != 1 || evs[0].Type != "dm.message" || evs[0].ConversationID != conv || evs[0].MessageID != msg.ID {
			t.Fatalf("events for %s = %+v", u, evs)
		}
		var got MessageDTO
		if err := json.Unmarshal(evs[0].Message, &got); err != nil || got.Body != "hi" || got.SenderID != me || got.ClientID != client {
			t.Fatalf("payload for %s = %s (%v)", u, evs[0].Message, err)
		}
	}
	if d := f.bus.events[peer][0].DMUnread; d == nil || *d != 3 {
		t.Fatalf("recipient dm_unread = %v, want 3", d)
	}
	if d := f.bus.events[me][0].DMUnread; d != nil {
		t.Fatalf("sender event carries dm_unread %d", *d)
	}
}

func TestSend_RetryDoesNotPublishTwice(t *testing.T) {
	f := newFixture()
	f.repo.created = false
	if _, created, err := f.svc.Send(context.Background(), me, conv, SendInput{ClientID: client, Body: "hi"}); err != nil || created {
		t.Fatalf("retry: %v created=%v", err, created)
	}
	if len(f.bus.events) != 0 {
		t.Fatalf("retry published: %+v", f.bus.events)
	}
}

func TestMediaURL_NonParticipant_NotFound(t *testing.T) {
	f := newFixture()
	if _, err := f.svc.MediaURL(context.Background(), "77777777-7777-4777-8777-777777777777", media); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if f.pre.key != "" {
		t.Fatal("presigned for a non participant")
	}
	got, err := f.svc.MediaURL(context.Background(), peer, media)
	if err != nil || f.pre.key != "photo/2026/12/m_1080.webp" || !got.ExpiresAt.Equal(testNow.Add(5*time.Minute)) {
		t.Fatalf("participant: %+v %v key=%s", got, err, f.pre.key)
	}
}

func TestMarkRead_PublishesReadAndUnread(t *testing.T) {
	f := newFixture()
	f.svc.repo = &markReadRepo{fakeRepo: f.repo, total: 2}
	n, err := f.svc.MarkRead(context.Background(), me, conv, "66666666-6666-4666-8666-666666666666")
	if err != nil || n != 2 {
		t.Fatalf("mark read = %d %v", n, err)
	}
	if evs := f.bus.events[peer]; len(evs) != 1 || evs[0].Type != "dm.read" || evs[0].UserID != me || evs[0].MessageID == "" {
		t.Fatalf("peer events = %+v", evs)
	}
	if evs := f.bus.events[me]; len(evs) != 1 || evs[0].Type != "unread" || evs[0].DMUnread == nil || *evs[0].DMUnread != 2 {
		t.Fatalf("self events = %+v", evs)
	}
}

type markReadRepo struct {
	*fakeRepo
	total int
}

func (m *markReadRepo) MarkRead(context.Context, string, string, string) (int, error) {
	return m.total, nil
}

func TestStart_Suspended(t *testing.T) {
	f := newFixture()
	f.svc.suspension = fakeSuspension{suspended: true}
	if _, _, err := f.svc.Start(context.Background(), me, peer); !errors.Is(err, domain.ErrSuspended) {
		t.Fatalf("err = %v, want ErrSuspended", err)
	}
}

func TestSend_MediaInUseRace_Invalid(t *testing.T) {
	f := newFixture()
	f.repo.sendErr = domain.ErrMediaInUse
	m := media
	if _, _, err := f.svc.Send(context.Background(), me, conv, SendInput{ClientID: client, MediaID: &m}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	if len(f.bus.events) != 0 {
		t.Fatalf("published: %+v", f.bus.events)
	}
}

func TestMarkRead_BlockedPeerGetsNoReadReceipt(t *testing.T) {
	for _, pair := range [][2]string{{me, peer}, {peer, me}} {
		f := newFixture()
		f.block.blocked[pair] = true
		f.svc.repo = &markReadRepo{fakeRepo: f.repo, total: 1}
		if _, err := f.svc.MarkRead(context.Background(), me, conv, "66666666-6666-4666-8666-666666666666"); err != nil {
			t.Fatal(err)
		}
		if evs := f.bus.events[peer]; len(evs) != 0 {
			t.Fatalf("%v: blocked peer got %+v", pair, evs)
		}
		if evs := f.bus.events[me]; len(evs) != 1 || evs[0].Type != "unread" || evs[0].DMUnread == nil || *evs[0].DMUnread != 1 {
			t.Fatalf("%v: self events = %+v", pair, evs)
		}
	}
}
