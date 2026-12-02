package handler

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	corehttp "zyad.cloud/internal/core/http"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/service"
)

// ModerationAPI is the moderation use case (service.ModerationService).
type ModerationAPI interface {
	Queue(ctx context.Context, status, targetType, cursor string, limit int) (service.QueuePage, error)
	Target(ctx context.Context, targetType, targetID string) (domain.TargetDetail, error)
	Summary(ctx context.Context) (domain.ModerationSummary, error)
	RestorePost(ctx context.Context, actorID, postID, reason string) error
	RemovePost(ctx context.Context, actorID, postID, reason string) error
	RemoveComment(ctx context.Context, actorID, commentID, reason string) error
	RestoreComment(ctx context.Context, actorID, commentID, reason string) error
	Suspend(ctx context.Context, actorID, userID, reason string, until *time.Time) error
	Unsuspend(ctx context.Context, actorID, userID, reason string) error
	DismissReport(ctx context.Context, actorID, reportID, reason string) error
	MediaContent(ctx context.Context, mediaID, variant string) (io.ReadCloser, string, error)
}

// moderationPermission is the global permission that gates every moderation route.
const moderationPermission = "platform.social.moderate"

// ModerationHandler serves /social/moderation/*; mounted only when
// SOCIAL_FEED_ENABLED is true. It has no tenant context: moderators are
// platform users and the permission is checked globally.
type ModerationHandler struct {
	svc ModerationAPI
}

func NewModerationHandler(svc ModerationAPI) *ModerationHandler {
	return &ModerationHandler{svc: svc}
}

// RegisterRoutes mounts on the protected group (auth, no tenant middleware).
// A nil checker mounts nothing: a missing checker must never open the routes.
func (h *ModerationHandler) RegisterRoutes(protected *gin.RouterGroup, checker permissionmiddleware.PermissionChecker) {
	if checker == nil {
		return
	}
	g := protected.Group("/social/moderation", permissionmiddleware.Require(checker, moderationPermission))
	g.GET("/reports", h.Queue)
	g.GET("/summary", h.Summary)
	g.GET("/targets/:type/:id", h.Target)
	g.GET("/media/:media_id/content", h.MediaContent)
	g.POST("/posts/:id/restore", h.action(func(c *gin.Context, actor string, r reasonRequest) error {
		return h.svc.RestorePost(c.Request.Context(), actor, c.Param("id"), r.Reason)
	}))
	g.POST("/posts/:id/remove", h.action(func(c *gin.Context, actor string, r reasonRequest) error {
		return h.svc.RemovePost(c.Request.Context(), actor, c.Param("id"), r.Reason)
	}))
	g.POST("/comments/:id/remove", h.action(func(c *gin.Context, actor string, r reasonRequest) error {
		return h.svc.RemoveComment(c.Request.Context(), actor, c.Param("id"), r.Reason)
	}))
	g.POST("/comments/:id/restore", h.action(func(c *gin.Context, actor string, r reasonRequest) error {
		return h.svc.RestoreComment(c.Request.Context(), actor, c.Param("id"), r.Reason)
	}))
	g.POST("/users/:id/suspend", h.action(func(c *gin.Context, actor string, r reasonRequest) error {
		return h.svc.Suspend(c.Request.Context(), actor, c.Param("id"), r.Reason, r.Until)
	}))
	g.POST("/users/:id/unsuspend", h.action(func(c *gin.Context, actor string, r reasonRequest) error {
		return h.svc.Unsuspend(c.Request.Context(), actor, c.Param("id"), r.Reason)
	}))
	g.POST("/reports/:id/dismiss", h.action(func(c *gin.Context, actor string, r reasonRequest) error {
		return h.svc.DismissReport(c.Request.Context(), actor, c.Param("id"), r.Reason)
	}))
}

type reasonRequest struct {
	Reason string     `json:"reason"`
	Until  *time.Time `json:"until"`
}

// action binds {reason, until?}, runs fn as the authenticated moderator and answers 204.
func (h *ModerationHandler) action(fn func(c *gin.Context, actor string, r reasonRequest) error) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, ok := requireUser(c)
		if !ok {
			return
		}
		var req reasonRequest
		if !bindFeedJSON(c, &req) {
			return
		}
		if err := fn(c, user.ID, req); err != nil {
			failSocial(c, "moderation action", err)
			return
		}
		corehttp.NoContent(c)
	}
}

type queueResponse struct {
	Items      []domain.QueueItem `json:"items"`
	NextCursor *string            `json:"next_cursor"`
}

func (h *ModerationHandler) Queue(c *gin.Context) {
	limit := 0
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			failSocial(c, "moderation queue", domain.ErrModerationInvalid)
			return
		}
		limit = n
	}
	page, err := h.svc.Queue(c.Request.Context(), c.Query("status"), c.Query("target_type"), c.Query("cursor"), limit)
	if err != nil {
		failSocial(c, "moderation queue", err)
		return
	}
	out := queueResponse{Items: page.Items}
	if out.Items == nil {
		out.Items = []domain.QueueItem{}
	}
	if page.NextCursor != "" {
		out.NextCursor = &page.NextCursor
	}
	corehttp.OK(c, "success", out)
}

func (h *ModerationHandler) Summary(c *gin.Context) {
	s, err := h.svc.Summary(c.Request.Context())
	if err != nil {
		failSocial(c, "moderation summary", err)
		return
	}
	corehttp.OK(c, "success", s)
}

func (h *ModerationHandler) Target(c *gin.Context) {
	d, err := h.svc.Target(c.Request.Context(), c.Param("type"), c.Param("id"))
	if err != nil {
		failSocial(c, "moderation target", err)
		return
	}
	corehttp.OK(c, "success", d)
}

// MediaContent streams a photo (active or quarantined) to the moderator. It is
// never cacheable: quarantined bytes must not linger in shared caches.
func (h *ModerationHandler) MediaContent(c *gin.Context) {
	rc, contentType, err := h.svc.MediaContent(c.Request.Context(), c.Param("media_id"), c.Query("variant"))
	if err != nil {
		failSocial(c, "moderation media content", err)
		return
	}
	defer rc.Close()
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	c.DataFromReader(http.StatusOK, -1, contentType, rc, nil)
}
