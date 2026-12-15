// Package inbox is the per-user notification inbox.
package inbox

import (
	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/modules/inbox/handler"
)

// Handlers are the HTTP entry points of the inbox module; nil ones are
// skipped, so their routes do not exist (404).
type Handlers struct {
	// Inbox is nil when SOCIAL_FEED_ENABLED=false.
	Inbox *handler.InboxHandler
}

// RegisterRoutes mounts on the authenticated group without tenant middleware
// (data is keyed by user).
func RegisterRoutes(protected *gin.RouterGroup, h Handlers) {
	if h.Inbox != nil {
		h.Inbox.RegisterRoutes(protected)
	}
}
