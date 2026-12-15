package handler

import (
	"context"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/service"
)

// PagePostAPI is what the page post endpoints need from FeedService.
type PagePostAPI interface {
	CreatePagePost(ctx context.Context, scope coretenant.Context, userID, body string, mediaIDs []string, idemKey string) (service.PostDTO, bool, error)
	DeletePagePost(ctx context.Context, scope coretenant.Context, userID, postID string, canManage bool) error
}

const pageManagePermission = "social.page.manage"

// PagePostHandler publishes and deletes posts as the tenant's page on
// /app/social/page/posts. The organization always comes from the verified tenant context.
type PagePostHandler struct {
	svc     PagePostAPI
	counter middleware.RateCounter
	ages    AccountAges
	now     func() time.Time
	share   *service.ShareLinks
}

// WithShareLinks enables share_url on created posts (nil-safe, see FeedHandler).
func (h *PagePostHandler) WithShareLinks(l *service.ShareLinks) *PagePostHandler {
	if h != nil {
		h.share = l
	}
	return h
}

func NewPagePostHandler(svc PagePostAPI, counter middleware.RateCounter, ages AccountAges) *PagePostHandler {
	return &PagePostHandler{svc: svc, counter: counter, ages: ages, now: time.Now}
}

// RegisterRoutes mounts on /app/social (tenant middleware applied by the router).
// Posting needs social.post and shares the personal "post" rate-limit bucket;
// deleting has no permission gate because an author whose social.post was
// revoked may still delete their own post (the service decides author-or-manager).
func (h *PagePostHandler) RegisterRoutes(router *gin.RouterGroup, p permissionmiddleware.CombinedPermissionChecker) {
	verified := middleware.RequireVerifiedEmail()
	post := permissionmiddleware.RequireOrganizationOrGlobal(p, "social.post")
	limits := writeLimiter{counter: h.counter, ages: h.ages, now: h.now}.limits("post", postUserLimit, feedWriteWindow)
	chain := []gin.HandlerFunc{post, verified}
	chain = append(chain, limits...)
	chain = append(chain, h.Create)
	router.POST("/page/posts", chain...)
	router.DELETE("/page/posts/:id", verified, h.deleteHandler(p))
}

func (h *PagePostHandler) Create(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	tc, ok := tenantContext(c)
	if !ok {
		return
	}
	var req createPostRequest
	if !bindFeedJSON(c, &req) {
		return
	}
	post, created, err := h.svc.CreatePagePost(c.Request.Context(), tc, user.ID, req.Body, req.MediaIDs,
		strings.TrimSpace(c.GetHeader("Idempotency-Key")))
	if err != nil {
		failSocial(c, "create social page post", err)
		return
	}
	if created {
		corehttp.Created(c, "success", toPostResponse(post, newShareCtx(c, h.share, user.ID)))
		return
	}
	corehttp.OK(c, "success", toPostResponse(post, newShareCtx(c, h.share, user.ID)))
}

// deleteHandler computes canManage with the same checker the middleware uses:
// the tenant-scoped check first, then the global one (platform admins).
func (h *PagePostHandler) deleteHandler(p permissionmiddleware.CombinedPermissionChecker) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, ok := requireUser(c)
		if !ok {
			return
		}
		tc, ok := tenantContext(c)
		if !ok {
			return
		}
		postID := c.Param("id")
		if !isUUID(postID) {
			failSocial(c, "delete social page post", domain.ErrPostNotFound)
			return
		}
		ctx := c.Request.Context()
		perms := []string{pageManagePermission}
		canManage := p != nil &&
			(p.CanOrganization(ctx, user.ID, tc.OrganizationID(), perms) == nil || p.Can(ctx, user.ID, perms) == nil)
		if err := h.svc.DeletePagePost(ctx, tc, user.ID, postID, canManage); err != nil {
			failSocial(c, "delete social page post", err)
			return
		}
		corehttp.NoContent(c)
	}
}
