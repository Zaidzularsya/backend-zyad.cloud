// Package handler is the HTTP delivery of direct messages.
package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/messaging/domain"
	"zyad.cloud/internal/modules/messaging/service"
)

// Send rate limit: 60 messages per minute per user; the per-IP bucket allows
// sendIPFactor times that (several users behind one NAT), like social writes.
const (
	sendUserLimit = 60
	sendWindow    = time.Minute
	sendIPFactor  = 3
	// startUserLimit caps new conversations per user per minute (sendWindow).
	startUserLimit = 30
)

// DMAPI is the direct-message use case (service.DMService).
type DMAPI interface {
	List(ctx context.Context, userID, cursor string, limit int) (service.ConversationPage, error)
	Start(ctx context.Context, userID, otherID string) (service.ConversationDTO, bool, error)
	UnreadCount(ctx context.Context, userID string) (int, error)
	Messages(ctx context.Context, userID, convID, before, after string, limit int) (service.MessagePage, error)
	Send(ctx context.Context, userID, convID string, in service.SendInput) (service.MessageDTO, bool, error)
	MarkRead(ctx context.Context, userID, convID, messageID string) (int, error)
	Delete(ctx context.Context, userID, convID string) error
	MediaURL(ctx context.Context, userID, mediaID string) (service.MediaURLDTO, error)
	CompleteMedia(ctx context.Context, userID, mediaID string) (service.MediaStatusDTO, error)
}

// DMHandler serves /me/conversations and /me/dm/media. It is only mounted
// when SOCIAL_FEED_ENABLED is true.
type DMHandler struct {
	svc     DMAPI
	counter middleware.RateCounter
}

// NewDMHandler: a nil counter disables the send rate limit (no Redis).
func NewDMHandler(svc DMAPI, counter middleware.RateCounter) *DMHandler {
	return &DMHandler{svc: svc, counter: counter}
}

// RegisterRoutes mounts on the protected group (auth, no tenant middleware).
func (h *DMHandler) RegisterRoutes(protected *gin.RouterGroup) {
	verified := middleware.RequireVerifiedEmail()
	userKey := func(c *gin.Context) string {
		if user, ok := middleware.AuthenticatedUserFromContext(c); ok && user.ID != "" {
			return user.ID
		}
		return "unknown"
	}
	perIP := middleware.RateLimit(h.counter, "rl:dm:send:ip:", sendIPFactor*sendUserLimit, sendWindow,
		func(c *gin.Context) string { return c.ClientIP() })
	perUser := middleware.RateLimit(h.counter, "rl:dm:send:user:", sendUserLimit, sendWindow, userKey)
	startPerUser := middleware.RateLimit(h.counter, "rl:dm:start:user:", startUserLimit, sendWindow, userKey)

	protected.GET("/me/conversations", h.List)
	protected.POST("/me/conversations", verified, startPerUser, h.Start)
	protected.GET("/me/conversations/unread-count", h.UnreadCount)
	protected.GET("/me/conversations/:id/messages", h.Messages)
	protected.POST("/me/conversations/:id/messages", verified, perIP, perUser, h.Send)
	protected.POST("/me/conversations/:id/read", h.MarkRead)
	protected.DELETE("/me/conversations/:id", h.Delete)
	protected.GET("/me/dm/media/:id", h.MediaURL)
	protected.POST("/me/dm/media/:id/complete", verified, h.CompleteMedia)
}

func (h *DMHandler) List(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	page, err := h.svc.List(c.Request.Context(), user.ID, c.Query("cursor"), queryLimit(c))
	if err != nil {
		failDM(c, "list conversations", err)
		return
	}
	corehttp.OK(c, "success", conversationPageResponse{Items: page.Items, NextCursor: page.NextCursor})
}

func (h *DMHandler) Start(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	var req startConversationRequest
	if !bindJSON(c, &req) {
		return
	}
	cv, created, err := h.svc.Start(c.Request.Context(), user.ID, strings.TrimSpace(req.UserID))
	if err != nil {
		failDM(c, "start conversation", err)
		return
	}
	if created {
		corehttp.Created(c, "success", cv)
		return
	}
	corehttp.OK(c, "success", cv)
}

func (h *DMHandler) UnreadCount(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	n, err := h.svc.UnreadCount(c.Request.Context(), user.ID)
	if err != nil {
		failDM(c, "dm unread count", err)
		return
	}
	corehttp.OK(c, "success", countResponse{Count: n})
}

func (h *DMHandler) Messages(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	page, err := h.svc.Messages(c.Request.Context(), user.ID, c.Param("id"), c.Query("before"), c.Query("after"), queryLimit(c))
	if err != nil {
		failDM(c, "list messages", err)
		return
	}
	corehttp.OK(c, "success", messagePageResponse{Items: page.Items, NextCursor: page.NextCursor})
}

func (h *DMHandler) Send(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	var req sendMessageRequest
	if !bindJSON(c, &req) {
		return
	}
	msg, created, err := h.svc.Send(c.Request.Context(), user.ID, c.Param("id"), service.SendInput{
		ClientID: strings.TrimSpace(req.ClientID), Body: req.Body, MediaID: req.MediaID,
	})
	if err != nil {
		failDM(c, "send message", err)
		return
	}
	if created {
		corehttp.Created(c, "success", msg)
		return
	}
	corehttp.OK(c, "success", msg)
}

func (h *DMHandler) MarkRead(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	var req markReadRequest
	if !bindJSON(c, &req) {
		return
	}
	n, err := h.svc.MarkRead(c.Request.Context(), user.ID, c.Param("id"), strings.TrimSpace(req.MessageID))
	if err != nil {
		failDM(c, "mark conversation read", err)
		return
	}
	corehttp.OK(c, "success", unreadCountResponse{UnreadCount: n})
}

func (h *DMHandler) Delete(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	if err := h.svc.Delete(c.Request.Context(), user.ID, c.Param("id")); err != nil {
		failDM(c, "delete conversation", err)
		return
	}
	corehttp.OK(c, "success", gin.H{})
}

func (h *DMHandler) MediaURL(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	out, err := h.svc.MediaURL(c.Request.Context(), user.ID, c.Param("id"))
	if err != nil {
		failDM(c, "dm media url", err)
		return
	}
	c.Header("Cache-Control", "no-store")
	corehttp.OK(c, "success", out)
}

func (h *DMHandler) CompleteMedia(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	out, err := h.svc.CompleteMedia(c.Request.Context(), user.ID, c.Param("id"))
	if err != nil {
		failDM(c, "complete dm media", err)
		return
	}
	corehttp.OK(c, "success", out)
}

// dmErrors maps messaging sentinel errors to their HTTP contract.
var dmErrors = []struct {
	err    error
	code   string
	msg    string
	status int
}{
	{domain.ErrInvalid, "DM_INVALID", "Permintaan pesan tidak valid.", http.StatusUnprocessableEntity},
	{domain.ErrSelfConversation, "DM_INVALID", "Anda tidak dapat mengirim pesan ke diri sendiri.", http.StatusUnprocessableEntity},
	{domain.ErrClientIDConflict, "DM_INVALID", "client_id sudah dipakai di percakapan lain.", http.StatusUnprocessableEntity},
	{domain.ErrCursorInvalid, "DM_INVALID", "Kursor halaman tidak valid.", http.StatusUnprocessableEntity},
	{domain.ErrNotFound, "DM_NOT_FOUND", "Percakapan atau pengguna tidak ditemukan.", http.StatusNotFound},
	{domain.ErrBlocked, "DM_BLOCKED", "Anda tidak bisa mengirim pesan ke pengguna ini.", http.StatusForbidden},
	{domain.ErrSuspended, "SOCIAL_SUSPENDED", "Akun Anda sedang dibatasi dari fitur sosial.", http.StatusForbidden},
}

func failDM(c *gin.Context, op string, err error) {
	for _, d := range dmErrors {
		if errors.Is(err, d.err) {
			corehttp.Fail(c, coreerrors.New(d.code, d.msg, d.status))
			return
		}
	}
	slog.ErrorContext(c.Request.Context(), "dm request failed", "op", op, "error", err)
	corehttp.Fail(c, coreerrors.New("INTERNAL_ERROR", "internal server error", http.StatusInternalServerError))
}

func requireUser(c *gin.Context) (middleware.AuthenticatedUser, bool) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authenticated user is required", http.StatusUnauthorized))
		return middleware.AuthenticatedUser{}, false
	}
	return user, true
}

func bindJSON(c *gin.Context, dst any) bool {
	if err := c.ShouldBindJSON(dst); err != nil {
		corehttp.Fail(c, coreerrors.New("DM_INVALID", "Format permintaan tidak valid.", http.StatusUnprocessableEntity))
		return false
	}
	return true
}

func queryLimit(c *gin.Context) int {
	n, err := strconv.Atoi(c.Query("limit"))
	if err != nil {
		return 0
	}
	return n
}
