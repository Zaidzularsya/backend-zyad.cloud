package handler

import (
	"context"
	"regexp"

	"github.com/gin-gonic/gin"

	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/service"
)

// ProfileAPI is the profile use case (service.ProfileService).
type ProfileAPI interface {
	Get(ctx context.Context, viewerID, targetID string) (service.ProfileDTO, error)
	GetByUsername(ctx context.Context, viewerID, username string) (service.ProfileDTO, error)
	ListUserPosts(ctx context.Context, viewerID, targetID, cursor string, limit int) (service.FeedPage, error)
}

// usernamePattern bounds what may reach the database as a username lookup.
var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

// ProfileHandler serves public profiles; mounted only when SOCIAL_FEED_ENABLED is true.
type ProfileHandler struct {
	svc   ProfileAPI
	share *service.ShareLinks
}

// WithShareLinks enables share_url on profiles and their posts (nil-safe, see FeedHandler).
func (h *ProfileHandler) WithShareLinks(l *service.ShareLinks) *ProfileHandler {
	if h != nil {
		h.share = l
	}
	return h
}

func NewProfileHandler(svc ProfileAPI) *ProfileHandler { return &ProfileHandler{svc: svc} }

// RegisterRoutes mounts on the protected group (auth, no tenant middleware).
func (h *ProfileHandler) RegisterRoutes(protected *gin.RouterGroup) {
	protected.GET("/social/users/by-username/:username", h.GetByUsername)
	protected.GET("/social/users/:id", h.Get)
	protected.GET("/social/users/:id/posts", h.ListPosts)
}

func (h *ProfileHandler) Get(c *gin.Context) {
	user, id, ok := relationTarget(c, "get social profile")
	if !ok {
		return
	}
	p, err := h.svc.Get(c.Request.Context(), user.ID, id)
	if err != nil {
		failSocial(c, "get social profile", err)
		return
	}
	corehttp.OK(c, "success", toProfileResponse(p, newShareCtx(c, h.share, user.ID)))
}

func (h *ProfileHandler) GetByUsername(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	username := c.Param("username")
	if !usernamePattern.MatchString(username) {
		failSocial(c, "get social profile by username", domain.ErrSocialUserNotFound)
		return
	}
	p, err := h.svc.GetByUsername(c.Request.Context(), user.ID, username)
	if err != nil {
		failSocial(c, "get social profile by username", err)
		return
	}
	corehttp.OK(c, "success", toProfileResponse(p, newShareCtx(c, h.share, user.ID)))
}

func (h *ProfileHandler) ListPosts(c *gin.Context) {
	user, id, ok := relationTarget(c, "list social user posts")
	if !ok {
		return
	}
	page, err := h.svc.ListUserPosts(c.Request.Context(), user.ID, id, c.Query("cursor"), queryLimit(c))
	if err != nil {
		failSocial(c, "list social user posts", err)
		return
	}
	corehttp.OK(c, "success", toFeedPageResponse(page, newShareCtx(c, h.share, user.ID)))
}
