package handler

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/modules/mikrotik/domain"
	"zyad.cloud/internal/modules/mikrotik/dto"
	"zyad.cloud/internal/modules/mikrotik/repository"
	"zyad.cloud/internal/shared/response"
)

const (
	// maxHubStatusPeers and maxHubStatusBytes bound one agent report so a bad or
	// hijacked agent cannot make the API allocate without limit.
	maxHubStatusPeers = 20000
	maxHubStatusBytes = 4 << 20
)

// VPNHubService is the subset of service.VPNService the hub agent uses.
type VPNHubService interface {
	Peers(ctx context.Context) ([]repository.VPNPeer, error)
	SaveStatus(ctx context.Context, statuses []repository.VPNPeerStatus) error
}

// VPNHubHandler serves the hub agent. It sits outside the JWT and tenant
// groups: the shared hub token is the only credential. Peers carries password
// hashes and the status body names peers, so nothing here is logged or cached.
type VPNHubHandler struct {
	svc       VPNHubService
	tokenHash [sha256.Size]byte
	hasToken  bool
	now       func() time.Time
}

func NewVPNHubHandler(svc VPNHubService, token string) *VPNHubHandler {
	h := &VPNHubHandler{svc: svc, hasToken: token != "", now: time.Now}
	h.tokenHash = sha256.Sum256([]byte(token))
	return h
}

func (h *VPNHubHandler) RegisterRoutes(api *gin.RouterGroup) {
	group := api.Group("/internal/vpn", h.authenticate)
	group.GET("/peers", h.Peers)
	group.POST("/status", h.Status)
}

// authenticate compares SHA-256 digests in constant time. Every failure gives
// the same response, so a caller learns nothing about why it was refused.
func (h *VPNHubHandler) authenticate(c *gin.Context) {
	const prefix = "Bearer "
	header := c.GetHeader("Authorization")
	given := ""
	if strings.HasPrefix(header, prefix) {
		given = header[len(prefix):]
	}
	givenHash := sha256.Sum256([]byte(given))
	if !h.hasToken || subtle.ConstantTimeCompare(givenHash[:], h.tokenHash[:]) != 1 {
		response.Error(c, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized")
		c.Abort()
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Next()
}

func (h *VPNHubHandler) Peers(c *gin.Context) {
	peers, err := h.svc.Peers(c.Request.Context())
	if err != nil {
		c.Error(err) // logged by middleware, not exposed
		response.Error(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	out := dto.VPNHubPeersResponse{OpenVPN: []dto.VPNHubOpenVPNPeer{}, WireGuard: []dto.VPNHubWireGuardPeer{}}
	for _, p := range peers {
		switch p.Protocol {
		case domain.VPNOpenVPN:
			out.OpenVPN = append(out.OpenVPN, dto.VPNHubOpenVPNPeer{
				Name: p.Name, PasswordSHA256: p.Credential.PasswordSHA256, Address: p.Address.String(),
			})
		case domain.VPNWireGuard:
			out.WireGuard = append(out.WireGuard, dto.VPNHubWireGuardPeer{
				Name: p.Name, PublicKey: p.Credential.WireGuardPublicKey, Address: p.Address.String(),
			})
		}
	}
	corehttp.OK(c, "success", out)
}

func (h *VPNHubHandler) Status(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxHubStatusBytes)
	var req dto.VPNHubStatusRequest
	dec := json.NewDecoder(c.Request.Body)
	if err := dec.Decode(&req); err != nil {
		hubStatusInvalid(c, "invalid status body")
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		hubStatusInvalid(c, "invalid status body")
		return
	}
	if req.Peers == nil {
		hubStatusInvalid(c, "peers is required")
		return
	}
	if len(req.Peers) > maxHubStatusPeers {
		hubStatusInvalid(c, "too many peers")
		return
	}
	now := h.now().UTC()
	statuses := make([]repository.VPNPeerStatus, 0, len(req.Peers))
	for _, p := range req.Peers {
		if p.Name == "" {
			continue
		}
		seen := p.LastSeenAt
		if seen != nil && seen.After(now) {
			// A clock-skewed agent must not keep a peer "connected" into the future.
			seen = &now
		}
		statuses = append(statuses, repository.VPNPeerStatus{Name: p.Name, Connected: p.Connected, LastSeenAt: seen})
	}
	if err := h.svc.SaveStatus(c.Request.Context(), statuses); err != nil {
		c.Error(err)
		response.Error(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	corehttp.NoContent(c)
}

func hubStatusInvalid(c *gin.Context, msg string) {
	corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", msg, http.StatusUnprocessableEntity))
}
