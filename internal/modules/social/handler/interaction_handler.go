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

// InteractionAPI is the like/comment use case (service.InteractionService).
type InteractionAPI interface {
	Like(ctx context.Context, userID, postID string) (service.LikeResult, error)
	Unlike(ctx context.Context, userID, postID string) (service.LikeResult, error)
	CreateComment(ctx context.Context, userID, postID, body string, parentID *string) (service.CommentDTO, error)
	ListComments(ctx context.Context, viewerID, postID, cursor string, limit int) (service.CommentPage, error)
	ListReplies(ctx context.Context, viewerID, commentID, cursor string, limit int) (service.CommentPage, error)
	DeleteComment(ctx context.Context, userID, commentID string) error
}

// Per-user limits (spec §6.11); like and unlike share one bucket.
const (
	likeUserLimit    = 120
	likeWindow       = time.Minute
	commentUserLimit = 30
	commentWindow    = 10 * time.Minute
)

// InteractionHandler serves likes and comments; mounted only when
// SOCIAL_FEED_ENABLED is true.
type InteractionHandler struct {
	svc     InteractionAPI
	limiter writeLimiter
}

func NewInteractionHandler(svc InteractionAPI, counter middleware.RateCounter, ages AccountAges) *InteractionHandler {
	return &InteractionHandler{svc: svc, limiter: writeLimiter{counter: counter, ages: ages, now: time.Now}}
}

// RegisterRoutes mounts on the protected group (auth, no tenant middleware).
func (h *InteractionHandler) RegisterRoutes(protected *gin.RouterGroup) {
	verified := middleware.RequireVerifiedEmail()
	like := append([]gin.HandlerFunc{verified}, h.limiter.limits("like", likeUserLimit, likeWindow)...)
	comment := append([]gin.HandlerFunc{verified}, h.limiter.limits("comment", commentUserLimit, commentWindow)...)
	protected.PUT("/social/posts/:id/like", append(like, h.Like)...)
	protected.DELETE("/social/posts/:id/like", append(like, h.Unlike)...)
	protected.POST("/social/posts/:id/comments", append(comment, h.CreateComment)...)
	protected.GET("/social/posts/:id/comments", h.ListComments)
	protected.GET("/social/comments/:id/replies", h.ListReplies)
	protected.DELETE("/social/comments/:id", verified, h.DeleteComment)
}

func (h *InteractionHandler) Like(c *gin.Context) {
	h.setLike(c, "like social post", h.svc.Like)
}

func (h *InteractionHandler) Unlike(c *gin.Context) {
	h.setLike(c, "unlike social post", h.svc.Unlike)
}

func (h *InteractionHandler) setLike(c *gin.Context, op string, fn func(context.Context, string, string) (service.LikeResult, error)) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	postID := c.Param("id")
	if !isUUID(postID) {
		failSocial(c, op, domain.ErrPostNotFound)
		return
	}
	res, err := fn(c.Request.Context(), user.ID, postID)
	if err != nil {
		failSocial(c, op, err)
		return
	}
	corehttp.OK(c, "success", likeResponse{LikeCount: res.LikeCount, LikedByMe: res.LikedByMe})
}

func (h *InteractionHandler) CreateComment(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	postID := c.Param("id")
	if !isUUID(postID) {
		failSocial(c, "create social comment", domain.ErrPostNotFound)
		return
	}
	var req createCommentRequest
	if !bindFeedJSON(c, &req) {
		return
	}
	comment, err := h.svc.CreateComment(c.Request.Context(), user.ID, postID, req.Body, req.ParentID)
	if err != nil {
		failSocial(c, "create social comment", err)
		return
	}
	corehttp.Created(c, "success", toCommentResponse(comment))
}

func (h *InteractionHandler) ListComments(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	postID := c.Param("id")
	if !isUUID(postID) {
		failSocial(c, "list social comments", domain.ErrPostNotFound)
		return
	}
	page, err := h.svc.ListComments(c.Request.Context(), user.ID, postID, c.Query("cursor"), queryLimit(c))
	if err != nil {
		failSocial(c, "list social comments", err)
		return
	}
	corehttp.OK(c, "success", toCommentPageResponse(page))
}

func (h *InteractionHandler) ListReplies(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	commentID := c.Param("id")
	if !isUUID(commentID) {
		failSocial(c, "list social replies", domain.ErrCommentNotFound)
		return
	}
	page, err := h.svc.ListReplies(c.Request.Context(), user.ID, commentID, c.Query("cursor"), queryLimit(c))
	if err != nil {
		failSocial(c, "list social replies", err)
		return
	}
	corehttp.OK(c, "success", toCommentPageResponse(page))
}

func (h *InteractionHandler) DeleteComment(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	commentID := c.Param("id")
	if !isUUID(commentID) {
		failSocial(c, "delete social comment", domain.ErrCommentNotFound)
		return
	}
	if err := h.svc.DeleteComment(c.Request.Context(), user.ID, commentID); err != nil {
		failSocial(c, "delete social comment", err)
		return
	}
	corehttp.NoContent(c)
}
