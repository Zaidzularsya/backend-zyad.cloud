package handler

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"

	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/service"
)

// RelationAPI is the follow/block/mute use case (service.RelationService).
type RelationAPI interface {
	Follow(ctx context.Context, userID, targetID string) (service.FollowResult, error)
	Unfollow(ctx context.Context, userID, targetID string) (service.FollowResult, error)
	Block(ctx context.Context, userID, targetID string) error
	Unblock(ctx context.Context, userID, targetID string) error
	Mute(ctx context.Context, userID, targetID string) error
	Unmute(ctx context.Context, userID, targetID string) error
	ListBlocks(ctx context.Context, userID, cursor string, limit int) (service.UserPage, error)
	ListMutes(ctx context.Context, userID, cursor string, limit int) (service.UserPage, error)
	ListFollowers(ctx context.Context, viewerID, targetID, cursor string, limit int) (service.UserPage, error)
	ListFollowing(ctx context.Context, viewerID, targetID, cursor string, limit int) (service.UserPage, error)
}

// Per-user limits (spec §6.2, §6.3). Block and mute share one bucket.
const (
	followUserLimit = 60
	followWindow    = time.Hour
	blockUserLimit  = 60
	blockWindow     = time.Hour
)

// RelationHandler serves follow, block, mute and the user lists; mounted only
// when SOCIAL_FEED_ENABLED is true.
type RelationHandler struct {
	svc     RelationAPI
	limiter writeLimiter
}

func NewRelationHandler(svc RelationAPI, counter middleware.RateCounter, ages AccountAges) *RelationHandler {
	return &RelationHandler{svc: svc, limiter: writeLimiter{counter: counter, ages: ages, now: time.Now}}
}

// RegisterRoutes mounts on the protected group (auth, no tenant middleware).
func (h *RelationHandler) RegisterRoutes(protected *gin.RouterGroup) {
	verified := middleware.RequireVerifiedEmail()
	follow := append([]gin.HandlerFunc{verified}, h.limiter.limits("follow", followUserLimit, followWindow)...)
	block := append([]gin.HandlerFunc{verified}, h.limiter.limits("block", blockUserLimit, blockWindow)...)
	protected.PUT("/social/users/:id/follow", append(follow, h.Follow)...)
	protected.DELETE("/social/users/:id/follow", append(follow, h.Unfollow)...)
	protected.PUT("/social/users/:id/block", append(block, h.relationAction("block social user", h.svc.Block))...)
	protected.DELETE("/social/users/:id/block", append(block, h.relationAction("unblock social user", h.svc.Unblock))...)
	protected.PUT("/social/users/:id/mute", append(block, h.relationAction("mute social user", h.svc.Mute))...)
	protected.DELETE("/social/users/:id/mute", append(block, h.relationAction("unmute social user", h.svc.Unmute))...)
	protected.GET("/social/me/blocks", h.ListBlocks)
	protected.GET("/social/me/mutes", h.ListMutes)
	protected.GET("/social/users/:id/followers", h.ListFollowers)
	protected.GET("/social/users/:id/following", h.ListFollowing)
}

// targetID reads and validates :id; a malformed id is a 404 before any SQL.
func relationTarget(c *gin.Context, op string) (middleware.AuthenticatedUser, string, bool) {
	user, ok := requireUser(c)
	if !ok {
		return user, "", false
	}
	id := c.Param("id")
	if !isUUID(id) {
		failSocial(c, op, domain.ErrSocialUserNotFound)
		return user, "", false
	}
	return user, id, true
}

func (h *RelationHandler) Follow(c *gin.Context) {
	h.setFollow(c, "follow social user", h.svc.Follow)
}

func (h *RelationHandler) Unfollow(c *gin.Context) {
	h.setFollow(c, "unfollow social user", h.svc.Unfollow)
}

func (h *RelationHandler) setFollow(c *gin.Context, op string, fn func(context.Context, string, string) (service.FollowResult, error)) {
	user, target, ok := relationTarget(c, op)
	if !ok {
		return
	}
	res, err := fn(c.Request.Context(), user.ID, target)
	if err != nil {
		failSocial(c, op, err)
		return
	}
	corehttp.OK(c, "success", followResponse{Following: res.Following, FollowerCount: res.FollowerCount})
}

func (h *RelationHandler) relationAction(op string, fn func(context.Context, string, string) error) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, target, ok := relationTarget(c, op)
		if !ok {
			return
		}
		if err := fn(c.Request.Context(), user.ID, target); err != nil {
			failSocial(c, op, err)
			return
		}
		corehttp.NoContent(c)
	}
}

func (h *RelationHandler) ListBlocks(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	page, err := h.svc.ListBlocks(c.Request.Context(), user.ID, c.Query("cursor"), queryLimit(c))
	if err != nil {
		failSocial(c, "list social blocks", err)
		return
	}
	corehttp.OK(c, "success", toUserPageResponse(page))
}

func (h *RelationHandler) ListMutes(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	page, err := h.svc.ListMutes(c.Request.Context(), user.ID, c.Query("cursor"), queryLimit(c))
	if err != nil {
		failSocial(c, "list social mutes", err)
		return
	}
	corehttp.OK(c, "success", toUserPageResponse(page))
}

func (h *RelationHandler) ListFollowers(c *gin.Context) {
	h.listUsers(c, "list social followers", h.svc.ListFollowers)
}

func (h *RelationHandler) ListFollowing(c *gin.Context) {
	h.listUsers(c, "list social following", h.svc.ListFollowing)
}

func (h *RelationHandler) listUsers(c *gin.Context, op string, fn func(context.Context, string, string, string, int) (service.UserPage, error)) {
	user, target, ok := relationTarget(c, op)
	if !ok {
		return
	}
	page, err := fn(c.Request.Context(), user.ID, target, c.Query("cursor"), queryLimit(c))
	if err != nil {
		failSocial(c, op, err)
		return
	}
	corehttp.OK(c, "success", toUserPageResponse(page))
}
