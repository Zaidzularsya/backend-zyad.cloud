// Package handler is the HTTP delivery of the notification inbox.
package handler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/inbox/domain"
	"zyad.cloud/internal/modules/inbox/service"
)

// maxReadIDs bounds one POST /me/notifications/read call.
const maxReadIDs = 200

// InboxAPI is the inbox use case (service.InboxService).
type InboxAPI interface {
	List(ctx context.Context, userID, cursor string, limit int) (service.Page, error)
	UnreadCount(ctx context.Context, userID string) (int, error)
	MarkRead(ctx context.Context, userID string, ids []string) (int, error)
}

// InboxHandler serves /me/notifications. It is only mounted when
// SOCIAL_FEED_ENABLED is true.
type InboxHandler struct {
	svc InboxAPI
}

func NewInboxHandler(svc InboxAPI) *InboxHandler { return &InboxHandler{svc: svc} }

// RegisterRoutes mounts on the protected group (auth, no tenant middleware).
func (h *InboxHandler) RegisterRoutes(protected *gin.RouterGroup) {
	protected.GET("/me/notifications", h.List)
	protected.GET("/me/notifications/unread-count", h.UnreadCount)
	protected.POST("/me/notifications/read", h.MarkRead)
}

type actorDTO struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Username  string  `json:"username"`
	AvatarURL *string `json:"avatar_url"`
}

// NotificationDTO is the wire shape of one notification. data keeps the shape
// written by the producer of its type (see api/openapi.yaml).
type NotificationDTO struct {
	ID             string         `json:"id"`
	Type           string         `json:"type"`
	Actor          *actorDTO      `json:"actor"`
	ActorCount     int            `json:"actor_count"`
	OrganizationID *string        `json:"organization_id"`
	TargetType     string         `json:"target_type"`
	TargetID       *string        `json:"target_id"`
	Data           map[string]any `json:"data"`
	Read           bool           `json:"read"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

type pageResponse struct {
	Items      []NotificationDTO `json:"items"`
	NextCursor *string           `json:"next_cursor"`
}

type countResponse struct {
	Count int `json:"count"`
}

type unreadCountResponse struct {
	UnreadCount int `json:"unread_count"`
}

type readRequest struct {
	IDs []string `json:"ids"`
}

func nilIfEmpty(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	return s
}

func toDTO(n domain.Notification) NotificationDTO {
	dto := NotificationDTO{
		ID: n.ID, Type: string(n.Type), ActorCount: n.ActorCount,
		OrganizationID: nilIfEmpty(n.OrganizationID), TargetType: n.TargetType, TargetID: nilIfEmpty(n.TargetID),
		Data: n.Data, Read: n.Read, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt,
	}
	if dto.Data == nil {
		dto.Data = map[string]any{}
	}
	if n.Actor != nil {
		dto.Actor = &actorDTO{ID: n.Actor.ID, Name: n.Actor.Name, Username: n.Actor.Username, AvatarURL: n.Actor.AvatarURL}
	}
	return dto
}

func (h *InboxHandler) List(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(c.Query("limit"))
	page, err := h.svc.List(c.Request.Context(), user.ID, c.Query("cursor"), limit)
	if err != nil {
		fail(c, "list notifications", err)
		return
	}
	resp := pageResponse{Items: make([]NotificationDTO, 0, len(page.Items))}
	for _, n := range page.Items {
		resp.Items = append(resp.Items, toDTO(n))
	}
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.NextCursor = &next
	}
	corehttp.OK(c, "success", resp)
}

func (h *InboxHandler) UnreadCount(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	n, err := h.svc.UnreadCount(c.Request.Context(), user.ID)
	if err != nil {
		fail(c, "notification unread count", err)
		return
	}
	corehttp.OK(c, "success", countResponse{Count: n})
}

// MarkRead marks the given ids read; an empty or missing ids marks all.
func (h *InboxHandler) MarkRead(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	var req readRequest
	// An empty body is allowed and means "all".
	if err := c.ShouldBindJSON(&req); (err != nil && !errors.Is(err, io.EOF)) || len(req.IDs) > maxReadIDs {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", "Format permintaan tidak valid.", http.StatusUnprocessableEntity))
		return
	}
	unread, err := h.svc.MarkRead(c.Request.Context(), user.ID, req.IDs)
	if err != nil {
		fail(c, "mark notifications read", err)
		return
	}
	corehttp.OK(c, "success", unreadCountResponse{UnreadCount: unread})
}

func fail(c *gin.Context, op string, err error) {
	if errors.Is(err, domain.ErrCursorInvalid) {
		corehttp.Fail(c, coreerrors.New("CURSOR_INVALID", "Kursor halaman tidak valid.", http.StatusUnprocessableEntity))
		return
	}
	slog.ErrorContext(c.Request.Context(), "inbox request failed", "op", op, "error", err)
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
