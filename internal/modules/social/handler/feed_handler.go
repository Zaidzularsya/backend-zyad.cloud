package handler

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/service"
)

// FeedAPI is the feed use case (service.FeedService).
type FeedAPI interface {
	CreateUploadFor(ctx context.Context, userID, purpose, contentType string, size int64) (service.UploadTicket, error)
	CreatePost(ctx context.Context, userID, body string, mediaIDs []string, idemKey string) (service.PostDTO, bool, error)
	Feed(ctx context.Context, viewerID, scope, cursor string, limit int) (service.FeedPage, error)
	Get(ctx context.Context, viewerID, postID string) (service.PostDTO, error)
	Mine(ctx context.Context, userID, cursor string, limit int) (service.FeedPage, error)
	Delete(ctx context.Context, userID, postID string) error
	Edit(ctx context.Context, userID, postID, body string, mediaIDs []string) (service.PostDTO, error)
	Reels(ctx context.Context, viewerID, cursor string, limit int) (service.FeedPage, error)
}

// AccountAges reads users.created_at (the auth context does not carry it).
type AccountAges interface {
	UserCreatedAt(ctx context.Context, userID string) (time.Time, error)
}

// Per-user write limits (spec §6.11). Accounts younger than newAccountAge get
// half; the per-IP bucket allows ipLimitFactor times the user limit.
const (
	uploadUserLimit = 40
	postUserLimit   = 10
	editUserLimit   = 30
	feedWriteWindow = time.Hour
	newAccountAge   = 24 * time.Hour
	ipLimitFactor   = 3
)

// FeedHandler serves uploads, posts and the global feed. It is only mounted
// when SOCIAL_FEED_ENABLED is true.
type FeedHandler struct {
	svc     FeedAPI
	counter middleware.RateCounter
	ages    AccountAges
	now     func() time.Time
	share   *service.ShareLinks
}

// WithShareLinks enables share_url on post responses. Safe on a nil handler
// (feed disabled); a nil links keeps the field omitted.
func (h *FeedHandler) WithShareLinks(l *service.ShareLinks) *FeedHandler {
	if h != nil {
		h.share = l
	}
	return h
}

func NewFeedHandler(svc FeedAPI, counter middleware.RateCounter, ages AccountAges) *FeedHandler {
	return &FeedHandler{svc: svc, counter: counter, ages: ages, now: time.Now}
}

// RegisterRoutes mounts on the protected group (auth, no tenant middleware).
func (h *FeedHandler) RegisterRoutes(protected *gin.RouterGroup) {
	verified := middleware.RequireVerifiedEmail()
	protected.POST("/social/media/uploads", h.chain(verified, h.writeLimits("upload", uploadUserLimit), h.CreateUpload)...)
	protected.POST("/social/posts", h.chain(verified, h.writeLimits("post", postUserLimit), h.CreatePost)...)
	protected.GET("/social/feed", h.Feed)
	protected.GET("/social/reels", h.Reels)
	protected.GET("/social/posts/:id", h.Get)
	protected.GET("/social/me/posts", h.Mine)
	protected.DELETE("/social/posts/:id", verified, h.Delete)
	protected.PATCH("/social/posts/:id", h.chain(verified, h.writeLimits("edit", editUserLimit), h.Edit)...)
}

func (h *FeedHandler) chain(first gin.HandlerFunc, mid []gin.HandlerFunc, last gin.HandlerFunc) []gin.HandlerFunc {
	out := append([]gin.HandlerFunc{first}, mid...)
	return append(out, last)
}

// writeLimits returns the per-IP and per-user buckets for one action.
func (h *FeedHandler) writeLimits(action string, userLimit int) []gin.HandlerFunc {
	return h.limiter().limits(action, userLimit, feedWriteWindow)
}

func (h *FeedHandler) limiter() writeLimiter {
	return writeLimiter{counter: h.counter, ages: h.ages, now: h.now}
}

// writeLimiter builds the shared write rate limits of the feed endpoints.
type writeLimiter struct {
	counter middleware.RateCounter
	ages    AccountAges
	now     func() time.Time
}

// limits returns the per-IP and per-user buckets for one action, keyed
// rl:social:feed:<action>:{ip,user}:. Young accounts share the user bucket at
// half the limit.
func (l writeLimiter) limits(action string, userLimit int, window time.Duration) []gin.HandlerFunc {
	return l.limitsWithPrefix("rl:social:feed:"+action+":", userLimit, window)
}

// limitsWithPrefix is limits with a caller-chosen key prefix (ending in ":"),
// for endpoints that own a bucket outside rl:social:feed:.
func (l writeLimiter) limitsWithPrefix(prefix string, userLimit int, window time.Duration) []gin.HandlerFunc {
	userKey := func(c *gin.Context) string {
		if user, ok := middleware.AuthenticatedUserFromContext(c); ok && user.ID != "" {
			return user.ID
		}
		return "unknown"
	}
	perIP := middleware.RateLimit(l.counter, prefix+"ip:", ipLimitFactor*userLimit, window,
		func(c *gin.Context) string { return c.ClientIP() })
	full := middleware.RateLimit(l.counter, prefix+"user:", userLimit, window, userKey)
	half := middleware.RateLimit(l.counter, prefix+"user:", userLimit/2, window, userKey)
	perUser := func(c *gin.Context) {
		if l.counter != nil && l.isNewAccount(c) {
			half(c)
			return
		}
		full(c)
	}
	return []gin.HandlerFunc{perIP, perUser}
}

// isNewAccount fails open (full limit) when the age cannot be read.
func (l writeLimiter) isNewAccount(c *gin.Context) bool {
	if l.ages == nil {
		return false
	}
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		return false
	}
	created, err := l.ages.UserCreatedAt(c.Request.Context(), user.ID)
	if err != nil {
		slog.WarnContext(c.Request.Context(), "social account age lookup failed, using full rate limit", "error", err)
		return false
	}
	return l.now().Sub(created) < newAccountAge
}

func (h *FeedHandler) CreateUpload(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	var req createUploadRequest
	if !bindFeedJSON(c, &req) {
		return
	}
	ticket, err := h.svc.CreateUploadFor(c.Request.Context(), user.ID, strings.TrimSpace(req.Purpose),
		strings.TrimSpace(req.ContentType), req.SizeBytes)
	if err != nil {
		failSocial(c, "create social upload", err)
		return
	}
	corehttp.Created(c, "success", uploadResponse{
		MediaID: ticket.MediaID,
		Upload:  uploadTarget{URL: ticket.URL, Method: ticket.Method, Headers: ticket.Headers, ExpiresAt: ticket.ExpiresAt.UTC()},
	})
}

func (h *FeedHandler) CreatePost(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	var req createPostRequest
	if !bindFeedJSON(c, &req) {
		return
	}
	post, created, err := h.svc.CreatePost(c.Request.Context(), user.ID, req.Body, req.MediaIDs,
		strings.TrimSpace(c.GetHeader("Idempotency-Key")))
	if err != nil {
		failSocial(c, "create social post", err)
		return
	}
	if created {
		corehttp.Created(c, "success", toPostResponse(post, newShareCtx(c, h.share, user.ID)))
		return
	}
	corehttp.OK(c, "success", toPostResponse(post, newShareCtx(c, h.share, user.ID)))
}

func (h *FeedHandler) Feed(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	page, err := h.svc.Feed(c.Request.Context(), user.ID, c.Query("scope"), c.Query("cursor"), queryLimit(c))
	if err != nil {
		failSocial(c, "social feed", err)
		return
	}
	corehttp.OK(c, "success", toFeedPageResponse(page, newShareCtx(c, h.share, user.ID)))
}

// Reels lists posts with a vertical video of at most 3 minutes, newest first.
func (h *FeedHandler) Reels(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	page, err := h.svc.Reels(c.Request.Context(), user.ID, c.Query("cursor"), queryLimit(c))
	if err != nil {
		failSocial(c, "social reels", err)
		return
	}
	corehttp.OK(c, "success", toFeedPageResponse(page, newShareCtx(c, h.share, user.ID)))
}

func (h *FeedHandler) Get(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	postID := c.Param("id")
	if !isUUID(postID) {
		failSocial(c, "get social post", domain.ErrPostNotFound)
		return
	}
	post, err := h.svc.Get(c.Request.Context(), user.ID, postID)
	if err != nil {
		failSocial(c, "get social post", err)
		return
	}
	corehttp.OK(c, "success", toPostResponse(post, newShareCtx(c, h.share, user.ID)))
}

func (h *FeedHandler) Mine(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	page, err := h.svc.Mine(c.Request.Context(), user.ID, c.Query("cursor"), queryLimit(c))
	if err != nil {
		failSocial(c, "my social posts", err)
		return
	}
	corehttp.OK(c, "success", toFeedPageResponse(page, newShareCtx(c, h.share, user.ID)))
}

func (h *FeedHandler) Delete(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	postID := c.Param("id")
	if !isUUID(postID) {
		failSocial(c, "delete social post", domain.ErrPostNotFound)
		return
	}
	if err := h.svc.Delete(c.Request.Context(), user.ID, postID); err != nil {
		failSocial(c, "delete social post", err)
		return
	}
	corehttp.NoContent(c)
}

// queryLimit: a missing or malformed limit means the default (the service clamps).
func queryLimit(c *gin.Context) int {
	n, err := strconv.Atoi(c.Query("limit"))
	if err != nil {
		return 0
	}
	return n
}

func bindFeedJSON(c *gin.Context, dst any) bool {
	if err := c.ShouldBindJSON(dst); err != nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", "Format permintaan tidak valid.", http.StatusUnprocessableEntity))
		return false
	}
	return true
}

// Edit replaces the body and media of the caller's own post. Both fields are
// required: the request is the post's complete new state, so a client that
// forgets media_ids cannot drop the photos by accident.
func (h *FeedHandler) Edit(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	postID := c.Param("id")
	if !isUUID(postID) {
		failSocial(c, "edit social post", domain.ErrPostNotFound)
		return
	}
	var req editPostRequest
	if !bindFeedJSON(c, &req) {
		return
	}
	if req.Body == nil || req.MediaIDs == nil {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", "body dan media_ids wajib diisi.", http.StatusUnprocessableEntity))
		return
	}
	post, err := h.svc.Edit(c.Request.Context(), user.ID, postID, *req.Body, *req.MediaIDs)
	if err != nil {
		failSocial(c, "edit social post", err)
		return
	}
	corehttp.OK(c, "success", toPostResponse(post, newShareCtx(c, h.share, user.ID)))
}
