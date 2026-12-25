package service

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"time"

	"zyad.cloud/internal/config"
	corecrypto "zyad.cloud/internal/core/crypto"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/mikrotik"
	"zyad.cloud/internal/modules/mikrotik/domain"
	"zyad.cloud/internal/modules/mikrotik/repository"
)

const (
	vpnDefaultAPIPort = 8728

	// Stand-in addresses to validate a script before the real one is allocated.
	vpnOpenVPNSampleIP   = "198.18.0.2"
	vpnWireGuardSampleIP = "198.18.64.2"
)

// VPNAuditor writes audit entries; satisfied by repository.RouterRepository.
type VPNAuditor interface {
	InsertAudit(ctx context.Context, scope coretenant.Scope, entry repository.AuditEntry) error
}

type VPNCreateInput struct {
	Name        string
	Version     string // "v6" or "v7"
	Protocol    string // "" = default of the version
	Port        int    // router API port, 0 = 8728
	ActorUserID string
}

type VPNRotateInput struct {
	Version     string
	Protocol    string
	Port        int // 0 = keep the current port
	ActorUserID string
}

// VPNScriptResult carries the only copy of the script. It holds secrets: return
// it once and never log it.
type VPNScriptResult struct {
	Router domain.Router
	Script string
}

// VPNService onboards routers without a public IP through the VPN hub.
type VPNService struct {
	cfg    config.MikrotikVPNConfig
	caPEM  string
	secret string
	repo   repository.VPNRepository
	audit  VPNAuditor
	quota  RouterQuotaEnforcer // nil until SetQuotaEnforcer
}

func NewVPNService(cfg config.MikrotikVPNConfig, caPEM, appSecret string, repo repository.VPNRepository, audit VPNAuditor) *VPNService {
	return &VPNService{cfg: cfg, caPEM: caPEM, secret: appSecret, repo: repo, audit: audit}
}

// SetQuotaEnforcer enforces mikrotik.max_routers before allocating a VPN router.
func (s *VPNService) SetQuotaEnforcer(q RouterQuotaEnforcer) { s.quota = q }

func (s *VPNService) Enabled() bool { return s.cfg.Enabled }

// Create stores a VPN router and returns the script that connects it. The
// router is not probed: it is unreachable until the script has run.
func (s *VPNService) Create(ctx context.Context, scope coretenant.Scope, in VPNCreateInput) (VPNScriptResult, error) {
	if !s.Enabled() {
		return VPNScriptResult{}, mikrotik.ErrVPNDisabled
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > maxNameLength {
		return VPNScriptResult{}, invalid("name is required and must be at most 100 characters")
	}
	if in.Port == 0 {
		in.Port = vpnDefaultAPIPort
	}
	if s.quota != nil {
		if err := s.quota.RequireRoom(ctx, scope.OrganizationID(), domain.FeatureMikrotikMaxRouters); err != nil {
			return VPNScriptResult{}, err
		}
	}
	peer, err := s.newPeer(in.Version, in.Protocol, in.Port)
	if err != nil {
		return VPNScriptResult{}, err
	}
	router, err := s.repo.CreateRouter(ctx, scope, repository.CreateVPNRouterParams{
		Name: in.Name, Port: in.Port, Username: peer.script.APIUser, PasswordEncrypted: peer.passwordEncrypted,
		Protocol: peer.script.Protocol, PeerName: peer.script.PeerName, Credential: peer.credential, CreatedBy: in.ActorUserID,
	})
	if err != nil {
		return VPNScriptResult{}, storeError(err, peer.secrets()...)
	}
	return s.finish(ctx, scope, "router.created", in.ActorUserID, router, peer)
}

// Enable migrates an existing non-VPN router to the VPN hub and returns the
// script that connects it. Paired secrets and isolir state are preserved.
func (s *VPNService) Enable(ctx context.Context, scope coretenant.Scope, routerID string, in VPNRotateInput) (VPNScriptResult, error) {
	if !s.Enabled() {
		return VPNScriptResult{}, mikrotik.ErrVPNDisabled
	}
	if !validID(routerID) {
		return VPNScriptResult{}, mikrotik.ErrRouterNotFound
	}
	port := in.Port
	if port == 0 {
		port = vpnDefaultAPIPort
	}
	peer, err := s.newPeer(in.Version, in.Protocol, port)
	if err != nil {
		return VPNScriptResult{}, err
	}
	router, err := s.repo.Enable(ctx, scope, routerID, repository.EnableVPNParams{
		Port: in.Port, Username: peer.script.APIUser, PasswordEncrypted: peer.passwordEncrypted,
		Protocol: peer.script.Protocol, PeerName: peer.script.PeerName, Credential: peer.credential, UpdatedBy: in.ActorUserID,
	})
	if err != nil {
		return VPNScriptResult{}, storeError(err, peer.secrets()...)
	}
	return s.finish(ctx, scope, "router.vpn_enabled", in.ActorUserID, router, peer)
}

// Rotate replaces every credential of a VPN router and returns a new script;
// the old tunnel stops working. Isolir state is kept.
func (s *VPNService) Rotate(ctx context.Context, scope coretenant.Scope, routerID string, in VPNRotateInput) (VPNScriptResult, error) {
	if !s.Enabled() {
		return VPNScriptResult{}, mikrotik.ErrVPNDisabled
	}
	if !validID(routerID) {
		return VPNScriptResult{}, mikrotik.ErrRouterNotFound
	}
	// Port 0 is resolved by the repository; until then any valid port will do.
	port := in.Port
	if port == 0 {
		port = vpnDefaultAPIPort
	}
	peer, err := s.newPeer(in.Version, in.Protocol, port)
	if err != nil {
		return VPNScriptResult{}, err
	}
	router, err := s.repo.Rotate(ctx, scope, routerID, repository.RotateVPNParams{
		Port: in.Port, Username: peer.script.APIUser, PasswordEncrypted: peer.passwordEncrypted,
		Protocol: peer.script.Protocol, PeerName: peer.script.PeerName, Credential: peer.credential, UpdatedBy: in.ActorUserID,
	})
	if err != nil {
		return VPNScriptResult{}, storeError(err, peer.secrets()...)
	}
	return s.finish(ctx, scope, "router.vpn_rotated", in.ActorUserID, router, peer)
}

// Peers lists every active peer across tenants, for the hub agent only.
func (s *VPNService) Peers(ctx context.Context) ([]repository.VPNPeer, error) {
	return s.repo.ActivePeers(ctx)
}

// SaveStatus stores a hub agent report.
func (s *VPNService) SaveStatus(ctx context.Context, statuses []repository.VPNPeerStatus) error {
	return s.repo.SaveStatus(ctx, time.Now().UTC(), statuses)
}

// vpnPeer is a freshly generated identity: the script input with the plain
// secrets, and the derived values that may be stored.
type vpnPeer struct {
	script            VPNScriptInput
	credential        repository.VPNCredential
	passwordEncrypted string
}

func (p vpnPeer) secrets() []string {
	return []string{p.script.Password, p.script.PrivateKey, p.script.APIPassword, p.passwordEncrypted}
}

// newPeer validates the request and generates new credentials. It renders the
// script once with a sample address, so a script that cannot be produced is
// discovered before anything is stored.
func (s *VPNService) newPeer(version, protocol string, apiPort int) (vpnPeer, error) {
	major, proto, err := chooseVPNProtocol(version, protocol)
	if err != nil {
		return vpnPeer{}, err
	}
	if err := validatePort(apiPort); err != nil {
		return vpnPeer{}, err
	}
	p := vpnPeer{script: VPNScriptInput{
		Major: major, Protocol: proto, Endpoint: s.cfg.Endpoint,
		PeerName: "r-" + randomHex(10), APIUser: vpnAPIUser, APIPassword: randomHex(16), APIPort: apiPort,
	}}
	if proto == domain.VPNWireGuard {
		key, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			return vpnPeer{}, errors.New("generate wireguard key")
		}
		p.script.Port, p.script.HubIP, p.script.Address = s.cfg.WireGuardPort, vpnWireGuardHubIP, vpnWireGuardSampleIP
		p.script.PrivateKey = base64.StdEncoding.EncodeToString(key.Bytes())
		p.script.HubPublicKey = s.cfg.WireGuardPubKey
		p.credential.WireGuardPublicKey = base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
	} else {
		p.script.Port, p.script.HubIP, p.script.Address = s.cfg.OpenVPNPort, vpnOpenVPNHubIP, vpnOpenVPNSampleIP
		p.script.Password, p.script.CAPEM = randomHex(16), s.caPEM
		sum := sha256.Sum256([]byte(p.script.Password))
		p.credential.PasswordSHA256 = hex.EncodeToString(sum[:])
	}
	if _, err := RenderVPNScript(p.script); err != nil {
		return vpnPeer{}, err
	}
	if p.passwordEncrypted, err = corecrypto.EncryptSecret(s.secret, p.script.APIPassword); err != nil {
		return vpnPeer{}, errors.New("encrypt router password")
	}
	return p, nil
}

// finish renders the script with the stored address and port, then audits. The
// audit entry names no peer, credential or script text.
func (s *VPNService) finish(ctx context.Context, scope coretenant.Scope, event, actor string, router domain.Router, peer vpnPeer) (VPNScriptResult, error) {
	peer.script.Address, peer.script.APIPort = router.Host, router.Port
	script, err := RenderVPNScript(peer.script)
	if err != nil {
		return VPNScriptResult{}, err
	}
	metadata := auditMetadata(router)
	metadata["vpn_protocol"] = string(peer.script.Protocol)
	// As in RouterService.audit: the change is committed, so a failure is only logged.
	if err := s.audit.InsertAudit(ctx, scope, repository.AuditEntry{
		Event: event, ActorUserID: actor, TargetID: router.ID, Metadata: metadata,
	}); err != nil {
		slog.Warn("mikrotik: audit insert failed", "router_id", router.ID, "event", event, "error", scrub(err.Error(), peer.secrets()...))
	}
	return VPNScriptResult{Router: router, Script: script}, nil
}

// chooseVPNProtocol: v6 has no WireGuard; v7 prefers it and falls back to OpenVPN on request.
func chooseVPNProtocol(version, protocol string) (int, domain.VPNProtocol, error) {
	major, proto := 0, domain.VPNProtocol(protocol)
	switch version {
	case "v6":
		major = 6
		if proto == "" {
			proto = domain.VPNOpenVPN
		}
		if proto == domain.VPNWireGuard {
			return 0, "", invalid("RouterOS v6 does not support wireguard; use openvpn")
		}
	case "v7":
		major = 7
		if proto == "" {
			proto = domain.VPNWireGuard
		}
	default:
		return 0, "", invalid("version must be v6 or v7")
	}
	if proto != domain.VPNOpenVPN && proto != domain.VPNWireGuard {
		return 0, "", invalid("protocol must be openvpn or wireguard")
	}
	return major, proto, nil
}

// randomHex returns n random bytes as hex. crypto/rand.Read never returns an error.
func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
