package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/social/service"
	"zyad.cloud/internal/shared/response"
)

// EventAPI is the client event use case (service.EventService).
type EventAPI interface {
	Record(ctx context.Context, userID string, in []service.EventInput) error
}

// Spec §6.11: 30 calls per minute per user.
const (
	eventUserLimit = 30
	eventWindow    = time.Minute
)

// EventHandler serves POST /social/events; mounted only when SOCIAL_FEED_ENABLED.
type EventHandler struct {
	svc     EventAPI
	limiter writeLimiter
}

func NewEventHandler(svc EventAPI, counter middleware.RateCounter, ages AccountAges) *EventHandler {
	return &EventHandler{svc: svc, limiter: writeLimiter{counter: counter, ages: ages, now: time.Now}}
}

// RegisterRoutes mounts on the protected group: auth only, no verified-email gate.
func (h *EventHandler) RegisterRoutes(protected *gin.RouterGroup) {
	chain := append(h.limiter.limits("event", eventUserLimit, eventWindow), h.Record)
	protected.POST("/social/events", chain...)
}

type eventItem struct {
	PostID  string `json:"post_id"`
	Type    string `json:"type"`
	Surface string `json:"surface"`
	DwellMS *int   `json:"dwell_ms"`
}

type recordEventsRequest struct {
	Events []eventItem `json:"events"`
}

func (h *EventHandler) Record(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	var req recordEventsRequest
	if !bindFeedJSON(c, &req) {
		return
	}
	in := make([]service.EventInput, len(req.Events))
	for i, e := range req.Events {
		in[i] = service.EventInput{PostID: e.PostID, Type: e.Type, Surface: e.Surface, DwellMS: e.DwellMS}
	}
	if err := h.svc.Record(c.Request.Context(), user.ID, in); err != nil {
		failSocial(c, "record social events", err)
		return
	}
	response.JSON(c, http.StatusAccepted, "accepted", nil, nil)
}
