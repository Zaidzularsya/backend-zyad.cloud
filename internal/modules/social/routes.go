package social

import (
	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/modules/social/handler"
)

// Handlers are the HTTP entry points of the social module; nil ones are skipped.
type Handlers struct {
	Public *handler.PublicHandler
	Me     *handler.MeHandler
	// Tenant is mounted by the router on /app/social with tenant middleware.
	Tenant *handler.TenantHandler
	// PageTenant (/app/social/page) is nil when SOCIAL_FEED_ENABLED=false, so its routes do not exist (404).
	PageTenant *handler.PageTenantHandler
	// PagePost (/app/social/page/posts) is nil together with PageTenant.
	PagePost *handler.PagePostHandler
	// Feed is nil when SOCIAL_FEED_ENABLED=false, so its routes do not exist (404).
	Feed *handler.FeedHandler
	// Interaction (likes, comments) is nil together with Feed.
	Interaction *handler.InteractionHandler
	// Event (POST /social/events) is nil together with Feed.
	Event *handler.EventHandler
	// Relation (follow, block, mute, user lists) is nil together with Feed.
	Relation *handler.RelationHandler
	// Profile (public profiles, user post lists) is nil together with Feed.
	Profile *handler.ProfileHandler
	// PagePublic (public tenant pages, page follow) is nil together with Feed.
	PagePublic *handler.PagePublicHandler
	// Save (save/unsave, saved list) is nil together with Feed.
	Save *handler.SaveHandler
	// Report (POST /social/reports) is nil together with Feed.
	Report *handler.ReportHandler
	// Moderation (/social/moderation/*, super admin) is nil together with Feed. The
	// router mounts it with the permission checker, so RegisterRoutes skips it.
	Moderation *handler.ModerationHandler
	// PageComment (DELETE /app/social/page/comments/:id) is nil together with Feed;
	// the router mounts it on the tenant group.
	PageComment *handler.PageCommentHandler
	// SharePage (/p /u /t /r, server-rendered public pages) is nil together with
	// Feed. It lives on the engine root, outside /api/v1, so the router mounts it
	// (RegisterRoutes here does not).
	SharePage *handler.SharePageHandler
}

// RegisterRoutes mounts public routes on the plain api group and /social/me/* on
// the authenticated group (no tenant middleware: data is keyed by user).
func RegisterRoutes(api, protected *gin.RouterGroup, h Handlers) {
	if h.Public != nil {
		h.Public.RegisterRoutes(api)
	}
	if h.Me != nil {
		h.Me.RegisterRoutes(protected)
	}
	if h.Feed != nil {
		h.Feed.RegisterRoutes(protected)
	}
	if h.Interaction != nil {
		h.Interaction.RegisterRoutes(protected)
	}
	if h.Event != nil {
		h.Event.RegisterRoutes(protected)
	}
	if h.Relation != nil {
		h.Relation.RegisterRoutes(protected)
	}
	if h.Profile != nil {
		h.Profile.RegisterRoutes(protected)
	}
	if h.PagePublic != nil {
		h.PagePublic.RegisterRoutes(protected)
	}
	if h.Save != nil {
		h.Save.RegisterRoutes(protected)
	}
	if h.Report != nil {
		h.Report.RegisterRoutes(protected)
	}
}
