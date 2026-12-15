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

// ReportAPI is the report use case (service.ReportService).
type ReportAPI interface {
	Report(ctx context.Context, reporterID string, in domain.ReportInput) (service.ReportDTO, bool, error)
}

// Reports have their own bucket, rl:social:report:{ip,user}:.
const (
	reportUserLimit = 20
	reportWindow    = time.Hour
)

// ReportHandler serves POST /social/reports; mounted only when SOCIAL_FEED_ENABLED is true.
type ReportHandler struct {
	svc     ReportAPI
	limiter writeLimiter
}

func NewReportHandler(svc ReportAPI, counter middleware.RateCounter, ages AccountAges) *ReportHandler {
	return &ReportHandler{svc: svc, limiter: writeLimiter{counter: counter, ages: ages, now: time.Now}}
}

// RegisterRoutes mounts on the protected group (auth, no tenant middleware).
func (h *ReportHandler) RegisterRoutes(protected *gin.RouterGroup) {
	chain := append([]gin.HandlerFunc{middleware.RequireVerifiedEmail()},
		h.limiter.limitsWithPrefix("rl:social:report:", reportUserLimit, reportWindow)...)
	protected.POST("/social/reports", append(chain, h.Create)...)
}

type createReportRequest struct {
	TargetType string  `json:"target_type"`
	TargetID   string  `json:"target_id"`
	Reason     string  `json:"reason"`
	Note       *string `json:"note"`
}

type reportResponse struct {
	ID         string    `json:"id"`
	TargetType string    `json:"target_type"`
	TargetID   string    `json:"target_id"`
	Reason     string    `json:"reason"`
	Note       *string   `json:"note"`
	CreatedAt  time.Time `json:"created_at"`
}

// Create answers 201 for a new report and 200 when the reporter already has an
// open report on the target.
func (h *ReportHandler) Create(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	var req createReportRequest
	if !bindFeedJSON(c, &req) {
		return
	}
	dto, created, err := h.svc.Report(c.Request.Context(), user.ID, domain.ReportInput{
		TargetType: req.TargetType, TargetID: req.TargetID, Reason: req.Reason, Note: req.Note,
	})
	if err != nil {
		failSocial(c, "create social report", err)
		return
	}
	body := reportResponse{ID: dto.ID, TargetType: dto.TargetType, TargetID: dto.TargetID, Reason: dto.Reason, Note: dto.Note, CreatedAt: dto.CreatedAt.UTC()}
	if created {
		corehttp.Created(c, "success", body)
		return
	}
	corehttp.OK(c, "success", body)
}
