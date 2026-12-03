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

// PagePublicAPI is the follow/public-page use case (service.PagePublicService).
type PagePublicAPI interface {
	Follow(ctx context.Context, userID, orgID string) (service.FollowResult, error)
	Unfollow(ctx context.Context, userID, orgID string) (service.FollowResult, error)
	Get(ctx context.Context, viewerID, orgID string) (service.PublicPageDTO, error)
	ListPosts(ctx context.Context, viewerID, orgID, cursor string, limit int) (service.FeedPage, error)
}

// PagePublicHandler serves public pages and page follows; mounted only when
// SOCIAL_FEED_ENABLED is true. Page follows share the user-follow rate bucket.
type PagePublicHandler struct {
	svc     PagePublicAPI
	limiter writeLimiter
	share   *service.ShareLinks
}

// WithShareLinks enables share_url on pages and their posts (nil-safe, see FeedHandler).
func (h *PagePublicHandler) WithShareLinks(l *service.ShareLinks) *PagePublicHandler {
	if h != nil {
		h.share = l
	}
	return h
}

func NewPagePublicHandler(svc PagePublicAPI, counter middleware.RateCounter, ages AccountAges) *PagePublicHandler {
	return &PagePublicHandler{svc: svc, limiter: writeLimiter{counter: counter, ages: ages, now: time.Now}}
}

// RegisterRoutes mounts on the protected group (auth, no tenant middleware).
func (h *PagePublicHandler) RegisterRoutes(protected *gin.RouterGroup) {
	follow := append([]gin.HandlerFunc{middleware.RequireVerifiedEmail()}, h.limiter.limits("follow", followUserLimit, followWindow)...)
	protected.GET("/social/pages/:org_id", h.Get)
	protected.GET("/social/pages/:org_id/posts", h.ListPosts)
	protected.PUT("/social/pages/:org_id/follow", append(follow, h.Follow)...)
	protected.DELETE("/social/pages/:org_id/follow", append(follow, h.Unfollow)...)
}

// pageTarget reads :org_id; a malformed id is a 404 before any SQL.
func pageTarget(c *gin.Context, op string) (middleware.AuthenticatedUser, string, bool) {
	user, ok := requireUser(c)
	if !ok {
		return user, "", false
	}
	id := c.Param("org_id")
	if !isUUID(id) {
		failSocial(c, op, domain.ErrPageNotFound)
		return user, "", false
	}
	return user, id, true
}

func (h *PagePublicHandler) Get(c *gin.Context) {
	user, id, ok := pageTarget(c, "get social page")
	if !ok {
		return
	}
	p, err := h.svc.Get(c.Request.Context(), user.ID, id)
	if err != nil {
		failSocial(c, "get social page", err)
		return
	}
	corehttp.OK(c, "success", toPublicPageResponse(p, newShareCtx(c, h.share, user.ID)))
}

func (h *PagePublicHandler) ListPosts(c *gin.Context) {
	user, id, ok := pageTarget(c, "list social page posts")
	if !ok {
		return
	}
	page, err := h.svc.ListPosts(c.Request.Context(), user.ID, id, c.Query("cursor"), queryLimit(c))
	if err != nil {
		failSocial(c, "list social page posts", err)
		return
	}
	corehttp.OK(c, "success", toFeedPageResponse(page, newShareCtx(c, h.share, user.ID)))
}

func (h *PagePublicHandler) Follow(c *gin.Context) {
	h.setFollow(c, "follow social page", h.svc.Follow)
}

func (h *PagePublicHandler) Unfollow(c *gin.Context) {
	h.setFollow(c, "unfollow social page", h.svc.Unfollow)
}

func (h *PagePublicHandler) setFollow(c *gin.Context, op string, fn func(context.Context, string, string) (service.FollowResult, error)) {
	user, id, ok := pageTarget(c, op)
	if !ok {
		return
	}
	res, err := fn(c.Request.Context(), user.ID, id)
	if err != nil {
		failSocial(c, op, err)
		return
	}
	corehttp.OK(c, "success", followResponse{Following: res.Following, FollowerCount: res.FollowerCount})
}
