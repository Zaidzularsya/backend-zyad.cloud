package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/core/realtime/userbus"
	"zyad.cloud/internal/modules/messaging"
	"zyad.cloud/internal/modules/messaging/domain"
	"zyad.cloud/internal/modules/messaging/handler"
)

const (
	wsAlice    = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	wsBob      = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	wsCarol    = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	wsConvAB   = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	wsWaitTime = 2 * time.Second
)

// wsAuth treats the bearer token as the user id.
type wsAuth struct{}

func (wsAuth) AuthenticateAccessToken(_ context.Context, token string) (middleware.AuthenticatedUser, error) {
	return middleware.AuthenticatedUser{ID: token}, nil
}

// wsConversations knows one conversation between alice and bob.
type wsConversations struct{}

func (wsConversations) IsParticipant(_ context.Context, convID, userID string) (string, error) {
	if convID != wsConvAB {
		return "", domain.ErrNotFound
	}
	switch userID {
	case wsAlice:
		return wsBob, nil
	case wsBob:
		return wsAlice, nil
	}
	return "", domain.ErrNotFound
}

func (wsConversations) UnreadTotal(context.Context, string) (int, error) { return 3, nil }

type wsNotifications struct{}

func (wsNotifications) UnreadCount(context.Context, string) (int, error) { return 7, nil }

type wsBlocks struct{ blocked bool }

func (b wsBlocks) IsBlockedEitherWay(context.Context, string, string) (bool, error) {
	return b.blocked, nil
}

// fakeClock is advanced by hand so the typing throttle is deterministic.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type wsEnv struct {
	server *httptest.Server
	bus    *userbus.MemoryBus
	clock  *fakeClock
}

func newWSEnv(t *testing.T, blocked bool) *wsEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	bus := userbus.NewMemoryBus()
	clock := &fakeClock{now: time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)}
	ws := handler.NewWSHandler(handler.WSDeps{
		Bus:           bus,
		Conversations: wsConversations{},
		Blocks:        wsBlocks{blocked: blocked},
		Notifications: wsNotifications{},
		Clock:         clock.Now,
	})
	router := gin.New()
	protected := router.Group("/api/v1")
	protected.Use(middleware.Authenticate(wsAuth{}))
	messaging.RegisterRoutes(protected, messaging.Handlers{WS: ws})
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	return &wsEnv{server: server, bus: bus, clock: clock}
}

func (e *wsEnv) url() string {
	return "ws" + strings.TrimPrefix(e.server.URL, "http") + "/api/v1/me/ws"
}

// dial connects as userID and consumes the initial unread frame.
func (e *wsEnv) dial(t *testing.T, userID string) *websocket.Conn {
	t.Helper()
	conn := e.dialRaw(t, userID)
	ev := readEvent(t, conn)
	if ev.Type != "unread" {
		t.Fatalf("first frame = %+v, want unread", ev)
	}
	return conn
}

func (e *wsEnv) dialRaw(t *testing.T, userID string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wsWaitTime)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, e.url(), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + userID}},
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func readEvent(t *testing.T, conn *websocket.Conn) userbus.Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wsWaitTime)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var ev userbus.Event
	if err := json.Unmarshal(data, &ev); err != nil {
		t.Fatalf("decode %q: %v", data, err)
	}
	return ev
}

// expectNoEvent fails if a frame arrives within d. The read is abandoned by
// closing the connection, so conn must not be used afterwards.
func expectNoEvent(t *testing.T, conn *websocket.Conn, d time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err == nil {
		t.Fatalf("unexpected frame: %s", data)
	}
}

func writeFrame(t *testing.T, conn *websocket.Conn, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), wsWaitTime)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// roundTrip sends a ping frame and waits for the pong, proving every frame
// sent before it was handled.
func roundTrip(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	writeFrame(t, conn, map[string]string{"type": "ping"})
	if ev := readEvent(t, conn); ev.Type != "pong" {
		t.Fatalf("got %+v, want pong", ev)
	}
}

func typing(conv string) map[string]string {
	return map[string]string{"type": "typing", "conversation_id": conv}
}

func TestWS_SendsUnreadOnConnect(t *testing.T) {
	env := newWSEnv(t, false)
	conn := env.dialRaw(t, wsAlice)

	ev := readEvent(t, conn)
	if ev.Type != "unread" || ev.DMUnread == nil || *ev.DMUnread != 3 ||
		ev.NotificationUnread == nil || *ev.NotificationUnread != 7 {
		t.Fatalf("unread frame = %+v, want dm 3 / notification 7", ev)
	}
	roundTrip(t, conn)
}

func TestWS_ForwardsBusEventsForThisUserOnly(t *testing.T) {
	env := newWSEnv(t, false)
	alice := env.dial(t, wsAlice)
	bob := env.dial(t, wsBob)
	roundTrip(t, alice) // subscriptions are active once the connection serves frames
	roundTrip(t, bob)

	env.bus.PublishUser(context.Background(), wsAlice, userbus.Event{Type: "dm.message", ConversationID: wsConvAB, MessageID: "m1"})

	ev := readEvent(t, alice)
	if ev.Type != "dm.message" || ev.ConversationID != wsConvAB || ev.MessageID != "m1" {
		t.Fatalf("alice got %+v", ev)
	}
	expectNoEvent(t, bob, 200*time.Millisecond)
}

func TestWS_TypingReachesPeerOnly(t *testing.T) {
	env := newWSEnv(t, false)
	alice := env.dial(t, wsAlice)
	bob := env.dial(t, wsBob)
	carol := env.dial(t, wsCarol)
	roundTrip(t, bob)
	roundTrip(t, carol)

	writeFrame(t, alice, typing(wsConvAB))
	ev := readEvent(t, bob)
	if ev.Type != "dm.typing" || ev.ConversationID != wsConvAB || ev.UserID != wsAlice {
		t.Fatalf("bob got %+v", ev)
	}

	// Carol is not in the conversation: her typing is dropped silently.
	writeFrame(t, carol, typing(wsConvAB))
	roundTrip(t, carol)
	roundTrip(t, alice)
	expectNoEvent(t, alice, 200*time.Millisecond)
}

func TestWS_TypingIgnoredWhenBlocked(t *testing.T) {
	env := newWSEnv(t, true)
	alice := env.dial(t, wsAlice)
	bob := env.dial(t, wsBob)
	roundTrip(t, bob)

	writeFrame(t, alice, typing(wsConvAB))
	roundTrip(t, alice)
	expectNoEvent(t, bob, 200*time.Millisecond)
}

func TestWS_TypingThrottled(t *testing.T) {
	env := newWSEnv(t, false)
	alice := env.dial(t, wsAlice)
	bob := env.dial(t, wsBob)
	roundTrip(t, bob)

	writeFrame(t, alice, typing(wsConvAB))
	env.clock.Advance(time.Second)
	writeFrame(t, alice, typing(wsConvAB))
	roundTrip(t, alice)

	if ev := readEvent(t, bob); ev.Type != "dm.typing" {
		t.Fatalf("bob got %+v", ev)
	}
	roundTrip(t, bob) // the pong comes next: the second typing was throttled

	// After the window a new typing event goes through again.
	env.clock.Advance(3 * time.Second)
	writeFrame(t, alice, typing(wsConvAB))
	if ev := readEvent(t, bob); ev.Type != "dm.typing" {
		t.Fatalf("bob got %+v after window", ev)
	}
}

func TestWS_SixthConnectionRejected(t *testing.T) {
	env := newWSEnv(t, false)
	for i := 0; i < 5; i++ {
		env.dial(t, wsAlice)
	}

	sixth := env.dialRaw(t, wsAlice)
	ctx, cancel := context.WithTimeout(context.Background(), wsWaitTime)
	defer cancel()
	_, _, err := sixth.Read(ctx)
	if got := websocket.CloseStatus(err); got != 4429 {
		t.Fatalf("close status = %d (err %v), want 4429", got, err)
	}

	// Another user is not affected by alice's limit.
	env.dial(t, wsBob)
}

func TestWS_SlotFreedAfterDisconnect(t *testing.T) {
	env := newWSEnv(t, false)
	conns := make([]*websocket.Conn, 0, 5)
	for i := 0; i < 5; i++ {
		conns = append(conns, env.dial(t, wsAlice))
	}
	if err := conns[0].Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Fatalf("close: %v", err)
	}
	// The server releases the slot asynchronously after the close handshake.
	deadline := time.Now().Add(wsWaitTime)
	for {
		conn := env.dialRaw(t, wsAlice)
		ctx, cancel := context.WithTimeout(context.Background(), wsWaitTime)
		_, _, err := conn.Read(ctx)
		cancel()
		if err == nil {
			return
		}
		if websocket.CloseStatus(err) != 4429 || time.Now().After(deadline) {
			t.Fatalf("reconnect after close: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWS_OversizedFrameClosesConnection(t *testing.T) {
	env := newWSEnv(t, false)
	alice := env.dial(t, wsAlice)

	ctx, cancel := context.WithTimeout(context.Background(), wsWaitTime)
	defer cancel()
	_ = alice.Write(ctx, websocket.MessageText, []byte(`{"type":"ping","pad":"`+strings.Repeat("x", 5000)+`"}`))
	_, _, err := alice.Read(ctx)
	if got := websocket.CloseStatus(err); got != websocket.StatusMessageTooBig {
		t.Fatalf("close status = %d (err %v), want %d", got, err, websocket.StatusMessageTooBig)
	}
}

func TestWS_IdleConnectionClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ws := handler.NewWSHandler(handler.WSDeps{
		Bus:           userbus.NewMemoryBus(),
		Conversations: wsConversations{},
		Blocks:        wsBlocks{},
		Notifications: wsNotifications{},
	})
	ws.PingInterval = time.Hour // no server pings, so no pongs count as activity
	ws.IdleTimeout = 100 * time.Millisecond
	router := gin.New()
	protected := router.Group("/api/v1")
	protected.Use(middleware.Authenticate(wsAuth{}))
	messaging.RegisterRoutes(protected, messaging.Handlers{WS: ws})
	server := httptest.NewServer(router)
	defer server.Close()
	env := &wsEnv{server: server}

	conn := env.dial(t, wsAlice)
	ctx, cancel := context.WithTimeout(context.Background(), wsWaitTime)
	defer cancel()
	_, _, err := conn.Read(ctx)
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("idle connection not closed: %v", err)
	}
}

func TestWS_ClosedAfterMaxLifetime(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ws := handler.NewWSHandler(handler.WSDeps{
		Bus:           userbus.NewMemoryBus(),
		Conversations: wsConversations{},
		Blocks:        wsBlocks{},
		Notifications: wsNotifications{},
	})
	ws.MaxLifetime = 150 * time.Millisecond
	router := gin.New()
	protected := router.Group("/api/v1")
	protected.Use(middleware.Authenticate(wsAuth{}))
	messaging.RegisterRoutes(protected, messaging.Handlers{WS: ws})
	server := httptest.NewServer(router)
	defer server.Close()
	env := &wsEnv{server: server}

	conn := env.dial(t, wsAlice)
	roundTrip(t, conn) // an active socket is still closed at the cap
	ctx, cancel := context.WithTimeout(context.Background(), wsWaitTime)
	defer cancel()
	_, _, err := conn.Read(ctx)
	if got := websocket.CloseStatus(err); got != websocket.StatusTryAgainLater {
		t.Fatalf("close status = %d (err %v), want %d", got, err, websocket.StatusTryAgainLater)
	}
}

func TestWS_Unauthenticated401(t *testing.T) {
	env := newWSEnv(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), wsWaitTime)
	defer cancel()
	_, resp, err := websocket.Dial(ctx, env.url(), nil)
	if err == nil {
		t.Fatal("dial without token must fail")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("response = %+v, want 401", resp)
	}
}
