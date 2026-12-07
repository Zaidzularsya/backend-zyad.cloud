// Package messaging is direct messages (1:1) between users.
package messaging

import (
	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/modules/messaging/handler"
)

// Handlers are the HTTP entry points of the messaging module; nil ones are
// skipped, so their routes do not exist (404).
type Handlers struct {
	// DM is nil when SOCIAL_FEED_ENABLED=false.
	DM *handler.DMHandler
}

// RegisterRoutes mounts on the authenticated group without tenant middleware
// (data is keyed by user).
func RegisterRoutes(protected *gin.RouterGroup, h Handlers) {
	if h.DM != nil {
		h.DM.RegisterRoutes(protected)
	}
}
