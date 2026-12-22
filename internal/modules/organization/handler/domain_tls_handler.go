package handler

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/organization/model"
	"zyad.cloud/internal/modules/organization/repository"
	"zyad.cloud/internal/modules/organization/service"
)

// DomainTLSStore resolves active domains for On-Demand TLS gating.
type DomainTLSStore interface {
	ResolveActiveHost(ctx context.Context, host string) (repository.ResolvedDomain, error)
}

// DomainTLSHandler serves the internal Caddy On-Demand TLS `ask` endpoint:
// GET /api/v1/internal/domains/allow?domain=<host>
//
// Security properties:
//   - Only loopback TCP peers (127.0.0.1 / ::1) are accepted (never X-Forwarded-For).
//   - When askToken is non-empty, requires a constant-time match via X-Domain-Ask-Token
//     or Authorization: Bearer <token>.
//   - Returns 200 ONLY for active, verified custom domains owned by an active
//     organization, and never for the platform domain or its subdomains.
type DomainTLSHandler struct {
	store                 DomainTLSStore
	platformPrimaryDomain string
	askToken              string
}

func NewDomainTLSHandler(store DomainTLSStore, platformPrimaryDomain, askToken string) *DomainTLSHandler {
	return &DomainTLSHandler{
		store:                 store,
		platformPrimaryDomain: strings.TrimSuffix(strings.ToLower(strings.TrimSpace(platformPrimaryDomain)), "."),
		askToken:              strings.TrimSpace(askToken),
	}
}

func (h *DomainTLSHandler) RegisterRoutes(api *gin.RouterGroup) {
	api.GET("/internal/domains/allow", h.Allow)
}

func (h *DomainTLSHandler) Allow(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	// Reject any non-loopback peer or reverse-proxied external request (Caddy's
	// direct on_demand_tls ask call comes straight from 127.0.0.1 without
	// X-Forwarded-For).
	if !isLoopbackRemote(c.Request.RemoteAddr) ||
		strings.TrimSpace(c.GetHeader("X-Forwarded-For")) != "" ||
		strings.TrimSpace(c.GetHeader("X-Real-IP")) != "" {
		c.String(http.StatusForbidden, "forbidden")
		return
	}
	if h.askToken != "" && !h.validToken(c) {
		c.String(http.StatusUnauthorized, "unauthorized")
		return
	}
	raw := strings.TrimSpace(c.Query("domain"))
	host, err := service.NormalizePublicHost(raw)
	if err != nil {
		c.String(http.StatusBadRequest, "invalid domain")
		return
	}
	if h.platformPrimaryDomain != "" &&
		(host == h.platformPrimaryDomain || strings.HasSuffix(host, "."+h.platformPrimaryDomain)) {
		c.String(http.StatusForbidden, "platform domain not eligible")
		return
	}
	if h.store == nil {
		c.String(http.StatusServiceUnavailable, "store unavailable")
		return
	}
	resolved, err := h.store.ResolveActiveHost(c.Request.Context(), host)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			c.String(http.StatusNotFound, "domain not allowed")
			return
		}
		c.String(http.StatusInternalServerError, "lookup failed")
		return
	}
	if resolved.Domain.Type != model.DomainTypeCustom ||
		!resolved.Domain.CanResolvePublicly() ||
		!resolved.Organization.IsActive() {
		c.String(http.StatusNotFound, "domain not allowed")
		return
	}
	c.String(http.StatusOK, "ok")
}

func (h *DomainTLSHandler) validToken(c *gin.Context) bool {
	got := strings.TrimSpace(c.GetHeader("X-Domain-Ask-Token"))
	if got == "" {
		auth := strings.TrimSpace(c.GetHeader("Authorization"))
		if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			got = strings.TrimSpace(auth[7:])
		}
	}
	return len(got) == len(h.askToken) &&
		subtle.ConstantTimeCompare([]byte(got), []byte(h.askToken)) == 1
}

func isLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		host = strings.TrimSpace(remoteAddr)
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
