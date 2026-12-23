package mailsender

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
)

const (
	permRead   = "platform.mail.sender.read"
	permManage = "platform.mail.sender.manage"

	testRateLimit  = 5
	testRateWindow = 10 * time.Minute
)

// ServicePort memudahkan handler diuji tanpa database.
type ServicePort interface {
	ListTransports(ctx context.Context) ([]TransportResponse, error)
	CreateTransport(ctx context.Context, req TransportRequest, audit AuditContext) (TransportResponse, error)
	UpdateTransport(ctx context.Context, id string, req TransportRequest, audit AuditContext) (TransportResponse, error)
	SendTransportTest(ctx context.Context, id, to, fromEmail, userEmail string) (TestResult, error)
	ListSenders(ctx context.Context) ([]CategorySenderItem, error)
	SaveSender(ctx context.Context, category string, req SenderRequest, audit AuditContext) (SenderResponse, error)
	SendCategoryTest(ctx context.Context, category, to, userEmail string) (TestResult, error)
}

type Handler struct {
	svc     ServicePort
	checker permissionmiddleware.PermissionChecker
	counter middleware.RateCounter
}

// NewHandler: counter boleh nil (rate limit dimatikan, fail open seperti middleware.RateLimit).
func NewHandler(svc ServicePort, checker permissionmiddleware.PermissionChecker, counter middleware.RateCounter) *Handler {
	return &Handler{svc: svc, checker: checker, counter: counter}
}

func (h *Handler) RegisterRoutes(router *gin.RouterGroup) {
	group := router.Group("/platform/mail")
	group.Use(middleware.RequirePlatformTenant())

	read := permissionmiddleware.Require(h.checker, permRead)
	manage := permissionmiddleware.Require(h.checker, permManage)
	testLimit := middleware.RateLimit(h.counter, "rl:platform-mail-test:user:", testRateLimit, testRateWindow, func(c *gin.Context) string {
		return permissionmiddleware.UserID(c)
	})

	group.GET("/transports", read, h.ListTransports)
	group.POST("/transports", manage, h.CreateTransport)
	group.PUT("/transports/:id", manage, h.UpdateTransport)
	group.POST("/transports/:id/test", manage, testLimit, h.TestTransport)

	group.GET("/senders", read, h.ListSenders)
	group.PUT("/senders/:category", manage, h.SaveSender)
	group.POST("/senders/:category/test", manage, testLimit, h.TestSender)
}

func auditFrom(c *gin.Context) AuditContext {
	return AuditContext{
		ActorUserID: permissionmiddleware.UserID(c),
		IPAddress:   c.ClientIP(),
		UserAgent:   c.Request.UserAgent(),
	}
}

func userEmail(c *gin.Context) string {
	if u, ok := middleware.AuthenticatedUserFromContext(c); ok {
		return u.Email
	}
	return ""
}

func badJSON() error {
	return coreerrors.New("MAIL_VALIDATION_FAILED", "Body permintaan tidak valid", http.StatusUnprocessableEntity)
}

func (h *Handler) ListTransports(c *gin.Context) {
	items, err := h.svc.ListTransports(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "mail transports retrieved successfully", items)
}

func (h *Handler) CreateTransport(c *gin.Context) {
	var req TransportRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, badJSON())
		return
	}
	item, err := h.svc.CreateTransport(c.Request.Context(), req, auditFrom(c))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.Created(c, "mail transport created successfully", item)
}

func (h *Handler) UpdateTransport(c *gin.Context) {
	var req TransportRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, badJSON())
		return
	}
	item, err := h.svc.UpdateTransport(c.Request.Context(), c.Param("id"), req, auditFrom(c))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "mail transport updated successfully", item)
}

// bindTestRequest: body kosong diperbolehkan (to default = email pengguna).
func bindTestRequest(c *gin.Context) (TestRequest, error) {
	var req TestRequest
	if c.Request.ContentLength == 0 {
		return req, nil
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		return req, badJSON()
	}
	return req, nil
}

func (h *Handler) TestTransport(c *gin.Context) {
	req, err := bindTestRequest(c)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	result, err := h.svc.SendTransportTest(c.Request.Context(), c.Param("id"), req.To, req.FromEmail, userEmail(c))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "mail transport test finished", result)
}

func (h *Handler) ListSenders(c *gin.Context) {
	items, err := h.svc.ListSenders(c.Request.Context())
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "mail senders retrieved successfully", items)
}

func (h *Handler) SaveSender(c *gin.Context) {
	var req SenderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		corehttp.Fail(c, badJSON())
		return
	}
	item, err := h.svc.SaveSender(c.Request.Context(), c.Param("category"), req, auditFrom(c))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "mail sender saved successfully", item)
}

func (h *Handler) TestSender(c *gin.Context) {
	req, err := bindTestRequest(c)
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	result, err := h.svc.SendCategoryTest(c.Request.Context(), c.Param("category"), req.To, userEmail(c))
	if err != nil {
		corehttp.Fail(c, err)
		return
	}
	corehttp.OK(c, "mail sender test finished", result)
}
