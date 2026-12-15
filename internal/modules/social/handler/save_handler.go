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

// SaveAPI is the saved-post use case (service.SaveService).
type SaveAPI interface {
	Save(ctx context.Context, userID, postID string) error
	Unsave(ctx context.Context, userID, postID string) error
	ListSaved(ctx context.Context, userID, cursor string, limit int) (service.FeedPage, error)
}

// Save and unsave share one per-user bucket (spec: 120/min).
const (
	saveUserLimit = 120
	saveWindow    = time.Minute
)

type saveResponse struct {
	Saved bool `json:"saved"`
}

// SaveHandler serves saved posts; mounted only when SOCIAL_FEED_ENABLED is true.
type SaveHandler struct {
	svc     SaveAPI
	limiter writeLimiter
	share   *service.ShareLinks
}

// WithShareLinks enables share_url on saved posts (nil-safe, see FeedHandler).
func (h *SaveHandler) WithShareLinks(l *service.ShareLinks) *SaveHandler {
	if h != nil {
		h.share = l
	}
	return h
}

func NewSaveHandler(svc SaveAPI, counter middleware.RateCounter, ages AccountAges) *SaveHandler {
	return &SaveHandler{svc: svc, limiter: writeLimiter{counter: counter, ages: ages, now: time.Now}}
}

// RegisterRoutes mounts on the protected group (auth, no tenant middleware).
func (h *SaveHandler) RegisterRoutes(protected *gin.RouterGroup) {
	save := append([]gin.HandlerFunc{middleware.RequireVerifiedEmail()}, h.limiter.limits("save", saveUserLimit, saveWindow)...)
	protected.PUT("/social/posts/:id/save", append(save, h.setSaved("save social post", true))...)
	protected.DELETE("/social/posts/:id/save", append(save, h.setSaved("unsave social post", false))...)
	protected.GET("/social/me/saved", h.List)
}

func (h *SaveHandler) setSaved(op string, saved bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, ok := requireUser(c)
		if !ok {
			return
		}
		postID := c.Param("id")
		if !isUUID(postID) {
			failSocial(c, op, domain.ErrPostNotFound)
			return
		}
		var err error
		if saved {
			err = h.svc.Save(c.Request.Context(), user.ID, postID)
		} else {
			err = h.svc.Unsave(c.Request.Context(), user.ID, postID)
		}
		if err != nil {
			failSocial(c, op, err)
			return
		}
		corehttp.OK(c, "success", saveResponse{Saved: saved})
	}
}

func (h *SaveHandler) List(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	page, err := h.svc.ListSaved(c.Request.Context(), user.ID, c.Query("cursor"), queryLimit(c))
	if err != nil {
		failSocial(c, "list saved social posts", err)
		return
	}
	corehttp.OK(c, "success", toFeedPageResponse(page, newShareCtx(c, h.share, user.ID)))
}
