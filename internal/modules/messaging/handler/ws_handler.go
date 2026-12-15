package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/core/realtime/userbus"
	"zyad.cloud/internal/modules/messaging/domain"
	"zyad.cloud/internal/modules/messaging/service"
)

const (
	// wsMaxConnsPerUser bounds the sockets of one user on one API process.
	wsMaxConnsPerUser = 5
	// wsCloseTooManyConnections is sent to the connection over the limit.
	wsCloseTooManyConnections websocket.StatusCode = 4429
	// wsMaxFrameBytes: a larger client frame closes the socket with StatusMessageTooBig.
	wsMaxFrameBytes = 4096
	// wsTypingInterval: at most one typing event per (user, conversation) per interval.
	wsTypingInterval = 3 * time.Second
	// wsMaxTypingEntries caps the throttle state of one user (garbage conversation ids).
	wsMaxTypingEntries = 64
	wsWriteTimeout     = 10 * time.Second

	defaultWSPingInterval = 25 * time.Second
	defaultWSIdleTimeout  = 60 * time.Second
	defaultWSMaxLifetime  = 30 * time.Minute
)

// WSBus delivers this user's events and carries typing events to peers.
type WSBus interface {
	userbus.Publisher
	userbus.Subscriber
}

// WSConversations is the part of the DM repository the socket needs.
type WSConversations interface {
	// IsParticipant returns the other participant, or domain.ErrNotFound.
	IsParticipant(ctx context.Context, convID, userID string) (peerID string, err error)
	UnreadTotal(ctx context.Context, userID string) (int, error)
}

// WSNotifications reads the notification inbox unread count.
type WSNotifications interface {
	UnreadCount(ctx context.Context, userID string) (int, error)
}

// WSDeps are the collaborators of WSHandler. Notifications may be nil (the
// notification count is then left out of the unread frame).
type WSDeps struct {
	Bus           WSBus
	Conversations WSConversations
	Blocks        service.BlockChecker
	Notifications WSNotifications
	// OriginPatterns are the browser origins (host patterns, no scheme)
	// allowed besides same-origin; requests without Origin (native apps) pass.
	OriginPatterns []string
	// Clock drives the typing throttle; defaults to time.Now.
	Clock func() time.Time
	Log   *slog.Logger
}

// WSHandler serves GET /me/ws: one socket per device carrying the user's DM
// and notification events. Delivery is at-most-once; clients refetch state
// after every (re)connect.
type WSHandler struct {
	// PingInterval is how often the server pings; a failed ping closes the socket.
	PingInterval time.Duration
	// IdleTimeout closes a socket with no client frame, ping or pong for this long.
	IdleTimeout time.Duration
	// MaxLifetime closes every socket after this long (1013, client reconnects):
	// the token, session and suspension are only checked at connect, and DM
	// events carry message content.
	MaxLifetime time.Duration

	deps  WSDeps
	clock func() time.Time
	log   *slog.Logger

	mu    sync.Mutex
	users map[string]*wsUserState
}

// wsUserState is shared by all sockets of one user on this process.
type wsUserState struct {
	conns int
	// typing holds the last forwarded typing time per conversation id.
	typing map[string]time.Time
}

func NewWSHandler(deps WSDeps) *WSHandler {
	clock := deps.Clock
	if clock == nil {
		clock = time.Now
	}
	log := deps.Log
	if log == nil {
		log = slog.Default()
	}
	return &WSHandler{
		PingInterval: defaultWSPingInterval,
		IdleTimeout:  defaultWSIdleTimeout,
		MaxLifetime:  defaultWSMaxLifetime,
		deps:         deps,
		clock:        clock,
		log:          log,
		users:        make(map[string]*wsUserState),
	}
}

// RegisterRoutes mounts on the protected group: authentication runs before
// the upgrade, so a request without a valid token gets a plain 401.
func (h *WSHandler) RegisterRoutes(protected *gin.RouterGroup) {
	protected.GET("/me/ws", h.Serve)
}

// clientFrame is a frame sent by the client.
type clientFrame struct {
	Type           string `json:"type"`
	ConversationID string `json:"conversation_id"`
}

func (h *WSHandler) Serve(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}

	var lastActivity atomic.Int64
	touch := func() { lastActivity.Store(time.Now().UnixNano()) }
	touch()

	conn, err := websocket.Accept(c.Writer, c.Request, &websocket.AcceptOptions{
		OriginPatterns: h.deps.OriginPatterns,
		OnPingReceived: func(context.Context, []byte) bool { touch(); return true },
		OnPongReceived: func(context.Context, []byte) { touch() },
	})
	if err != nil {
		return // Accept has written the HTTP error response.
	}
	defer conn.CloseNow()

	// Accept first so the client can read the close code.
	if !h.acquire(user.ID) {
		_ = conn.Close(wsCloseTooManyConnections, "too many connections")
		return
	}
	defer h.release(user.ID)
	conn.SetReadLimit(wsMaxFrameBytes)

	// The request context must not be relied on after the hijack; keep its
	// values (request id) without its cancellation.
	ctx, cancel := context.WithCancel(context.WithoutCancel(c.Request.Context()))
	defer cancel()

	events, unsubscribe, err := h.deps.Bus.SubscribeUser(ctx, user.ID)
	if err != nil {
		h.log.WarnContext(ctx, "ws: subscribe failed", "error", err)
		_ = conn.Close(websocket.StatusTryAgainLater, "realtime unavailable")
		return
	}
	defer unsubscribe()

	out := &wsWriter{conn: conn}
	if err := out.write(ctx, h.unreadEvent(ctx, user.ID)); err != nil {
		return
	}

	go h.readLoop(ctx, cancel, conn, out, user.ID, touch)
	go h.pingLoop(ctx, cancel, conn, touch)

	idleCheck := time.NewTicker(h.IdleTimeout / 4)
	defer idleCheck.Stop()
	lifetime := time.NewTimer(h.MaxLifetime)
	defer lifetime.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-events:
			if !ok {
				_ = conn.Close(websocket.StatusTryAgainLater, "realtime unavailable")
				return
			}
			if err := out.write(ctx, ev); err != nil {
				return
			}
		case <-lifetime.C:
			_ = conn.Close(websocket.StatusTryAgainLater, "reconnect required")
			return
		case <-idleCheck.C:
			if time.Since(time.Unix(0, lastActivity.Load())) > h.IdleTimeout {
				_ = conn.Close(websocket.StatusPolicyViolation, "idle timeout")
				return
			}
		}
	}
}

// readLoop handles client frames until the socket fails, then cancels ctx.
// A frame over the read limit makes the library close with StatusMessageTooBig.
func (h *WSHandler) readLoop(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn, out *wsWriter, userID string, touch func()) {
	defer cancel()
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		touch()
		if typ != websocket.MessageText {
			continue
		}
		var frame clientFrame
		if err := json.Unmarshal(data, &frame); err != nil {
			continue // unknown or malformed frames are ignored
		}
		switch frame.Type {
		case "ping":
			if err := out.write(ctx, userbus.Event{Type: "pong"}); err != nil {
				return
			}
		case "typing":
			h.typing(ctx, userID, strings.TrimSpace(frame.ConversationID))
		}
	}
}

func (h *WSHandler) pingLoop(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn, touch func()) {
	ticker := time.NewTicker(h.PingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, done := context.WithTimeout(ctx, wsWriteTimeout)
			err := conn.Ping(pingCtx)
			done()
			if err != nil {
				cancel()
				return
			}
			touch()
		}
	}
}

// typing forwards a typing hint to the peer. Throttled, non-participant and
// blocked typing is dropped silently.
func (h *WSHandler) typing(ctx context.Context, userID, convID string) {
	if !domain.IsUUID(convID) {
		return
	}
	convID = strings.ToLower(convID)
	if !h.allowTyping(userID, convID) {
		return
	}
	peerID, err := h.deps.Conversations.IsParticipant(ctx, convID, userID)
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			h.log.WarnContext(ctx, "ws: typing participant check", "error", err)
		}
		return
	}
	blocked, err := h.deps.Blocks.IsBlockedEitherWay(ctx, userID, peerID)
	if err != nil {
		h.log.WarnContext(ctx, "ws: typing block check", "error", err)
		return
	}
	if blocked {
		return
	}
	h.deps.Bus.PublishUser(ctx, peerID, userbus.Event{Type: service.EventTyping, ConversationID: convID, UserID: userID})
}

// unreadEvent is the first frame; a count that cannot be read is left out.
func (h *WSHandler) unreadEvent(ctx context.Context, userID string) userbus.Event {
	ev := userbus.Event{Type: service.EventUnread}
	if n, err := h.deps.Conversations.UnreadTotal(ctx, userID); err != nil {
		h.log.WarnContext(ctx, "ws: dm unread total", "error", err)
	} else {
		ev.DMUnread = &n
	}
	if h.deps.Notifications != nil {
		if n, err := h.deps.Notifications.UnreadCount(ctx, userID); err != nil {
			h.log.WarnContext(ctx, "ws: notification unread count", "error", err)
		} else {
			ev.NotificationUnread = &n
		}
	}
	return ev
}

func (h *WSHandler) acquire(userID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.users[userID]
	if st == nil {
		st = &wsUserState{typing: make(map[string]time.Time)}
		h.users[userID] = st
	}
	if st.conns >= wsMaxConnsPerUser {
		return false
	}
	st.conns++
	return true
}

func (h *WSHandler) release(userID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.users[userID]
	if st == nil {
		return
	}
	st.conns--
	if st.conns <= 0 {
		delete(h.users, userID)
	}
}

// allowTyping applies the per-user throttle across all the user's sockets.
func (h *WSHandler) allowTyping(userID, convID string) bool {
	now := h.clock()
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.users[userID]
	if st == nil {
		return false // no open socket: nothing to throttle against
	}
	if last, ok := st.typing[convID]; ok && now.Sub(last) < wsTypingInterval {
		return false
	}
	for id, last := range st.typing {
		if now.Sub(last) >= wsTypingInterval {
			delete(st.typing, id)
		}
	}
	if len(st.typing) >= wsMaxTypingEntries {
		return false
	}
	st.typing[convID] = now
	return true
}

// wsWriter serializes data frames from the event loop and the read loop.
type wsWriter struct {
	mu   sync.Mutex
	conn *websocket.Conn
}

func (w *wsWriter) write(ctx context.Context, ev userbus.Event) error {
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	writeCtx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
	defer cancel()
	return w.conn.Write(writeCtx, websocket.MessageText, data)
}
