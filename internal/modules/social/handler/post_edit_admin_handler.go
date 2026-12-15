package handler

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"

	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/modules/social/domain"
)

// PostEditAdminAPI is the moderator side of post edits: the platform edit
// window and the revision history of a post (service.PostEditAdmin).
type PostEditAdminAPI interface {
	Get(ctx context.Context) (domain.PlatformSettings, error)
	SetEditWindow(ctx context.Context, minutes int, actorID string) (domain.PlatformSettings, error)
	Revisions(ctx context.Context, postID string) ([]domain.PostRevision, error)
}

// WithPostEdits mounts /social/moderation/settings and
// /social/moderation/posts/:id/revisions behind the moderation permission.
// Safe on a nil handler (feed disabled).
func (h *ModerationHandler) WithPostEdits(api PostEditAdminAPI) *ModerationHandler {
	if h != nil {
		h.edits = api
	}
	return h
}

type platformSettingsResponse struct {
	PostEditWindowMinutes int        `json:"post_edit_window_minutes"`
	UpdatedBy             *string    `json:"updated_by"`
	UpdatedAt             *time.Time `json:"updated_at"`
}

func toPlatformSettingsResponse(s domain.PlatformSettings) platformSettingsResponse {
	return platformSettingsResponse{PostEditWindowMinutes: s.PostEditWindowMinutes, UpdatedBy: s.UpdatedBy, UpdatedAt: utcPtr(s.UpdatedAt)}
}

type platformSettingsRequest struct {
	PostEditWindowMinutes *int `json:"post_edit_window_minutes"`
}

type postRevisionResponse struct {
	Revision  int       `json:"revision"`
	Body      string    `json:"body"`
	MediaIDs  []string  `json:"media_ids"`
	EditedBy  *string   `json:"edited_by"`
	CreatedAt time.Time `json:"created_at"`
}

func (h *ModerationHandler) Settings(c *gin.Context) {
	s, err := h.edits.Get(c.Request.Context())
	if err != nil {
		failSocial(c, "moderation social settings", err)
		return
	}
	corehttp.OK(c, "success", toPlatformSettingsResponse(s))
}

func (h *ModerationHandler) SetSettings(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	var req platformSettingsRequest
	if !bindFeedJSON(c, &req) {
		return
	}
	if req.PostEditWindowMinutes == nil {
		failSocial(c, "moderation set social settings", domain.ErrPlatformSettingInvalid)
		return
	}
	s, err := h.edits.SetEditWindow(c.Request.Context(), *req.PostEditWindowMinutes, user.ID)
	if err != nil {
		failSocial(c, "moderation set social settings", err)
		return
	}
	corehttp.OK(c, "success", toPlatformSettingsResponse(s))
}

func (h *ModerationHandler) Revisions(c *gin.Context) {
	postID := c.Param("id")
	if !isUUID(postID) {
		failSocial(c, "moderation post revisions", domain.ErrPostNotFound)
		return
	}
	revs, err := h.edits.Revisions(c.Request.Context(), postID)
	if err != nil {
		failSocial(c, "moderation post revisions", err)
		return
	}
	out := make([]postRevisionResponse, 0, len(revs))
	for _, r := range revs {
		ids := r.MediaIDs
		if ids == nil {
			ids = []string{}
		}
		out = append(out, postRevisionResponse{Revision: r.Revision, Body: r.Body, MediaIDs: ids, EditedBy: r.EditedBy, CreatedAt: r.CreatedAt.UTC()})
	}
	corehttp.OK(c, "success", out)
}
