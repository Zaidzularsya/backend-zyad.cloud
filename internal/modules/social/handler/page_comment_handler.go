package handler

import (
	"context"

	"github.com/gin-gonic/gin"

	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
)

// PageCommentAPI is the tenant moderation use case (service.ModerationService).
type PageCommentAPI interface {
	RemovePageComment(ctx context.Context, organizationID, actorID, commentID, reason string) error
}

const tenantModeratePermission = "social.moderate"

// PageCommentHandler lets a tenant moderator remove comments on the posts of
// its own page (DELETE /app/social/page/comments/:id). The organization comes
// from the verified tenant context, never from the request.
type PageCommentHandler struct {
	svc PageCommentAPI
}

func NewPageCommentHandler(svc PageCommentAPI) *PageCommentHandler {
	return &PageCommentHandler{svc: svc}
}

// RegisterRoutes mounts on /app/social (tenant middleware applied by the router).
func (h *PageCommentHandler) RegisterRoutes(router *gin.RouterGroup, p permissionmiddleware.CombinedPermissionChecker) {
	router.DELETE("/page/comments/:id",
		permissionmiddleware.RequireOrganizationOrGlobal(p, tenantModeratePermission),
		middleware.RequireVerifiedEmail(), h.Delete)
}

func (h *PageCommentHandler) Delete(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	tc, ok := tenantContext(c)
	if !ok {
		return
	}
	var req reasonRequest
	if !bindFeedJSON(c, &req) {
		return
	}
	if err := h.svc.RemovePageComment(c.Request.Context(), tc.OrganizationID(), user.ID, c.Param("id"), req.Reason); err != nil {
		failSocial(c, "remove page comment", err)
		return
	}
	corehttp.NoContent(c)
}
