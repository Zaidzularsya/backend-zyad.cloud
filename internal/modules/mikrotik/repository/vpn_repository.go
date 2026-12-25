package repository

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/mikrotik"
	"zyad.cloud/internal/modules/mikrotik/domain"
	"zyad.cloud/internal/platform/database"
)

// vpnStatusFreshness is how long a reported status counts as current. The hub
// agent reports every few seconds; a silent agent must not leave routers "connected".
const vpnStatusFreshness = 60 * time.Second

// VPNCredential holds the peer credential; exactly one field is set, matching the protocol.
type VPNCredential struct {
	PasswordSHA256     string
	WireGuardPublicKey string
}

func (c VPNCredential) validate(protocol domain.VPNProtocol) error {
	switch protocol {
	case domain.VPNOpenVPN:
		if c.PasswordSHA256 != "" && c.WireGuardPublicKey == "" {
			return nil
		}
	case domain.VPNWireGuard:
		if c.WireGuardPublicKey != "" && c.PasswordSHA256 == "" {
			return nil
		}
	default:
		return fmt.Errorf("unknown vpn protocol %q", protocol)
	}
	return fmt.Errorf("vpn credential does not match protocol %q", protocol)
}

type CreateVPNRouterParams struct {
	Name              string
	Port              int
	Username          string
	PasswordEncrypted string
	Protocol          domain.VPNProtocol
	PeerName          string
	Credential        VPNCredential
	CreatedBy         string
}

// RotateVPNParams: a zero Port keeps the current port and an empty Username the
// current username.
type RotateVPNParams struct {
	Port              int
	Username          string
	PasswordEncrypted string
	Protocol          domain.VPNProtocol
	PeerName          string
	Credential        VPNCredential
	UpdatedBy         string
}

// EnableVPNParams attaches a VPN peer to an existing non-VPN router. A zero
// Port keeps the router's current port.
type EnableVPNParams struct {
	Port              int
	Username          string
	PasswordEncrypted string
	Protocol          domain.VPNProtocol
	PeerName          string
	Credential        VPNCredential
	UpdatedBy         string
}

// VPNPeer is one active peer as the hub agent needs it.
type VPNPeer struct {
	Name       string
	Protocol   domain.VPNProtocol
	Address    netip.Addr
	Credential VPNCredential
}

// VPNPeerStatus is one status report from the hub agent, keyed by peer name.
type VPNPeerStatus struct {
	Name       string
	Connected  bool
	LastSeenAt *time.Time
}

type VPNRepository interface {
	// CreateRouter stores the router and its VPN peer in one transaction.
	CreateRouter(ctx context.Context, scope coretenant.Scope, p CreateVPNRouterParams) (domain.Router, error)
	// Enable attaches a VPN peer to an existing non-VPN router without resetting
	// isolir state; ErrRouterNotFound when the router is not live in the scope,
	// ErrAlreadyVPNRouter when it already has a VPN peer.
	Enable(ctx context.Context, scope coretenant.Scope, routerID string, p EnableVPNParams) (domain.Router, error)
	// Rotate replaces the peer credential (and protocol/address when the protocol
	// changes) without resetting isolir state; ErrRouterNotFound when the router is
	// not live in the scope, ErrNotVPNRouter when it has no active peer.
	Rotate(ctx context.Context, scope coretenant.Scope, routerID string, p RotateVPNParams) (domain.Router, error)
	// ByRouterIDs returns the active peers of the given routers, keyed by router id.
	ByRouterIDs(ctx context.Context, scope coretenant.Scope, ids []string, now time.Time) (map[string]domain.RouterVPN, error)
	// ActivePeers lists every non-revoked peer across tenants; only for the hub agent.
	ActivePeers(ctx context.Context) ([]VPNPeer, error)
	// SaveStatus stores agent reports; unknown or revoked peer names are ignored.
	SaveStatus(ctx context.Context, now time.Time, statuses []VPNPeerStatus) error
}

type vpnRepository struct {
	db *database.Pool
}

func NewVPNRepository(db *database.Pool) VPNRepository {
	return &vpnRepository{db: db}
}

// sequenceLimitExceeded is the SQLSTATE of nextval() past MAXVALUE.
const sequenceLimitExceeded = "2200H"

// Addresses are base + nextval, so they are unique and never reused: sequences only move forward.
func allocateVPNAddress(ctx context.Context, tx pgx.Tx, protocol domain.VPNProtocol) (netip.Addr, error) {
	var query string
	switch protocol {
	case domain.VPNOpenVPN:
		query = `SELECT host(inet '198.18.0.0' + nextval('mikrotik_vpn_openvpn_seq')::int)`
	case domain.VPNWireGuard:
		query = `SELECT host(inet '198.18.64.0' + nextval('mikrotik_vpn_wireguard_seq')::int)`
	default:
		return netip.Addr{}, fmt.Errorf("unknown vpn protocol %q", protocol)
	}
	var s string
	if err := tx.QueryRow(ctx, query).Scan(&s); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == sequenceLimitExceeded {
			return netip.Addr{}, mikrotik.ErrVPNAddressExhausted
		}
		return netip.Addr{}, err
	}
	return netip.ParseAddr(s)
}

// credentialArgs maps a credential to the nullable columns (password_sha256, wg_public_key).
func credentialArgs(c VPNCredential) (interface{}, interface{}) {
	return nullableString(c.PasswordSHA256), nullableString(c.WireGuardPublicKey)
}

func (r *vpnRepository) CreateRouter(ctx context.Context, scope coretenant.Scope, p CreateVPNRouterParams) (domain.Router, error) {
	if err := p.Credential.validate(p.Protocol); err != nil {
		return domain.Router{}, err
	}
	pw, wg := credentialArgs(p.Credential)
	var out domain.Router
	err := withScopedTx(ctx, r.db, scope, func(tx pgx.Tx) error {
		addr, err := allocateVPNAddress(ctx, tx, p.Protocol)
		if err != nil {
			return err
		}
		out, err = scanRouter(tx.QueryRow(ctx, `
			INSERT INTO mikrotik_routers (
				organization_id, name, host, port, api_type, use_tls, username, password_encrypted, created_by, updated_by
			) VALUES ($1, $2, $3, $4, $5, false, $6, $7, $8, $8)
			RETURNING `+routerColumns,
			scope.OrganizationID(), p.Name, addr.String(), p.Port, string(domain.APITypeBinary),
			p.Username, p.PasswordEncrypted, nullableString(p.CreatedBy)))
		if err != nil {
			return err
		}
		vpn := domain.RouterVPN{
			RouterID: out.ID, OrganizationID: out.OrganizationID,
			Protocol: p.Protocol, Address: addr, PeerName: p.PeerName,
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO mikrotik_router_vpns (router_id, organization_id, protocol, address, peer_name, password_sha256, wg_public_key)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			out.ID, out.OrganizationID, string(p.Protocol), addr, p.PeerName, pw, wg); err != nil {
			return err
		}
		out.VPN = &vpn
		return nil
	})
	if err != nil {
		return domain.Router{}, mapRouterError(err)
	}
	return out, nil
}

func (r *vpnRepository) Enable(ctx context.Context, scope coretenant.Scope, routerID string, p EnableVPNParams) (domain.Router, error) {
	if err := p.Credential.validate(p.Protocol); err != nil {
		return domain.Router{}, err
	}
	pw, wg := credentialArgs(p.Credential)
	orgID := scope.OrganizationID()
	var out domain.Router
	err := withScopedTx(ctx, r.db, scope, func(tx pgx.Tx) error {
		// Router row first, peer table second: matches SoftDelete and Rotate lock order.
		var found bool
		if err := tx.QueryRow(ctx, `
			SELECT true FROM mikrotik_routers
			WHERE id = $1 AND organization_id = $2 AND deleted_at IS NULL
			FOR NO KEY UPDATE`, routerID, orgID).Scan(&found); err != nil {
			return err // pgx.ErrNoRows -> ErrRouterNotFound
		}
		var exists bool
		err := tx.QueryRow(ctx, `
			SELECT true FROM mikrotik_router_vpns
			WHERE router_id = $1 AND organization_id = $2
			FOR UPDATE`, routerID, orgID).Scan(&exists)
		if err == nil {
			return mikrotik.ErrAlreadyVPNRouter
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		addr, err := allocateVPNAddress(ctx, tx, p.Protocol)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO mikrotik_router_vpns (router_id, organization_id, protocol, address, peer_name, password_sha256, wg_public_key)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			routerID, orgID, string(p.Protocol), addr, p.PeerName, pw, wg); err != nil {
			return err
		}
		// Own UPDATE instead of RouterRepository.Update: switching an existing router
		// to the VPN tunnel preserves isolir_ready and paired secrets while clearing
		// stale TLS/check state from the old path.
		out, err = scanRouter(tx.QueryRow(ctx, `
			UPDATE mikrotik_routers
			SET host = $3, port = COALESCE(NULLIF($4::integer, 0), port), api_type = $5,
				use_tls = false, tls_fingerprint = NULL, username = $6, password_encrypted = $7,
				last_check_at = NULL, last_check_status = NULL,
				updated_at = now(), updated_by = COALESCE($8, updated_by)
			WHERE id = $1 AND organization_id = $2 AND deleted_at IS NULL
			RETURNING `+routerColumns,
			routerID, orgID, addr.String(), p.Port, string(domain.APITypeBinary),
			p.Username, p.PasswordEncrypted, nullableString(p.UpdatedBy)))
		if err != nil {
			return err
		}
		out.VPN = &domain.RouterVPN{
			RouterID: routerID, OrganizationID: orgID, Protocol: p.Protocol,
			Address: addr, PeerName: p.PeerName,
		}
		return nil
	})
	if err != nil {
		return domain.Router{}, mapRouterError(err)
	}
	return out, nil
}

func (r *vpnRepository) Rotate(ctx context.Context, scope coretenant.Scope, routerID string, p RotateVPNParams) (domain.Router, error) {
	if err := p.Credential.validate(p.Protocol); err != nil {
		return domain.Router{}, err
	}
	pw, wg := credentialArgs(p.Credential)
	orgID := scope.OrganizationID()
	var out domain.Router
	err := withScopedTx(ctx, r.db, scope, func(tx pgx.Tx) error {
		// Router row first, peer row second: the order SoftDelete uses, so the two cannot deadlock.
		var found bool
		if err := tx.QueryRow(ctx, `
			SELECT true FROM mikrotik_routers
			WHERE id = $1 AND organization_id = $2 AND deleted_at IS NULL
			FOR NO KEY UPDATE`, routerID, orgID).Scan(&found); err != nil {
			return err // pgx.ErrNoRows -> ErrRouterNotFound
		}
		var oldProtocol string
		var addr netip.Addr
		var lastConnected *time.Time
		err := tx.QueryRow(ctx, `
			SELECT protocol, address, last_connected_at
			FROM mikrotik_router_vpns
			WHERE router_id = $1 AND organization_id = $2 AND revoked_at IS NULL
			FOR UPDATE`, routerID, orgID).Scan(&oldProtocol, &addr, &lastConnected)
		if errors.Is(err, pgx.ErrNoRows) {
			return mikrotik.ErrNotVPNRouter
		}
		if err != nil {
			return err
		}
		if domain.VPNProtocol(oldProtocol) != p.Protocol {
			if addr, err = allocateVPNAddress(ctx, tx, p.Protocol); err != nil {
				return err
			}
		}
		// The old session belongs to the replaced credential: reset what the agent reported.
		if _, err := tx.Exec(ctx, `
			UPDATE mikrotik_router_vpns
			SET protocol = $3, address = $4, peer_name = $5, password_sha256 = $6, wg_public_key = $7,
				connected = false, status_at = NULL, last_seen_at = NULL, updated_at = now()
			WHERE router_id = $1 AND organization_id = $2`,
			routerID, orgID, string(p.Protocol), addr, p.PeerName, pw, wg); err != nil {
			return err
		}
		// Own UPDATE instead of RouterRepository.Update: a new tunnel address must not reset isolir_ready.
		out, err = scanRouter(tx.QueryRow(ctx, `
			UPDATE mikrotik_routers
			SET host = $3, port = COALESCE(NULLIF($4::integer, 0), port), password_encrypted = $5, updated_at = now(),
				updated_by = COALESCE($6, updated_by), username = COALESCE($7, username)
			WHERE id = $1 AND organization_id = $2 AND deleted_at IS NULL
			RETURNING `+routerColumns,
			routerID, orgID, addr.String(), p.Port, p.PasswordEncrypted, nullableString(p.UpdatedBy),
			nullableString(p.Username)))
		if err != nil {
			return err
		}
		out.VPN = &domain.RouterVPN{
			RouterID: routerID, OrganizationID: orgID, Protocol: p.Protocol,
			Address: addr, PeerName: p.PeerName, LastConnectedAt: lastConnected,
		}
		return nil
	})
	if err != nil {
		return domain.Router{}, mapRouterError(err)
	}
	return out, nil
}

func (r *vpnRepository) ByRouterIDs(ctx context.Context, scope coretenant.Scope, ids []string, now time.Time) (map[string]domain.RouterVPN, error) {
	out := make(map[string]domain.RouterVPN, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	err := withScopedTx(ctx, r.db, scope, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT router_id, organization_id, protocol, address, peer_name,
				connected, status_at, last_seen_at, last_connected_at
			FROM mikrotik_router_vpns
			WHERE organization_id = $1 AND router_id = ANY($2::uuid[]) AND revoked_at IS NULL`,
			scope.OrganizationID(), ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v domain.RouterVPN
			var protocol string
			var connected bool
			var statusAt *time.Time
			if err := rows.Scan(&v.RouterID, &v.OrganizationID, &protocol, &v.Address, &v.PeerName,
				&connected, &statusAt, &v.LastSeenAt, &v.LastConnectedAt); err != nil {
				return err
			}
			v.Protocol = domain.VPNProtocol(protocol)
			v.Connected = connected && statusAt != nil && now.UTC().Sub(*statusAt) <= vpnStatusFreshness
			out[v.RouterID] = v
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ActivePeers reads only mikrotik_router_vpns (no RLS). SoftDelete revokes the
// peer in the same transaction as the router, so revoked_at alone is enough.
func (r *vpnRepository) ActivePeers(ctx context.Context) ([]VPNPeer, error) {
	rows, err := r.db.Query(ctx, `
		SELECT peer_name, protocol, address, password_sha256, wg_public_key
		FROM mikrotik_router_vpns
		WHERE revoked_at IS NULL
		ORDER BY peer_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	peers := []VPNPeer{}
	for rows.Next() {
		var p VPNPeer
		var protocol string
		var pw, wg *string
		if err := rows.Scan(&p.Name, &protocol, &p.Address, &pw, &wg); err != nil {
			return nil, err
		}
		p.Protocol = domain.VPNProtocol(protocol)
		p.Credential = VPNCredential{PasswordSHA256: derefString(pw), WireGuardPublicKey: derefString(wg)}
		peers = append(peers, p)
	}
	return peers, rows.Err()
}

func (r *vpnRepository) SaveStatus(ctx context.Context, now time.Time, statuses []VPNPeerStatus) error {
	if len(statuses) == 0 {
		return nil
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, s := range statuses {
		var seen interface{}
		if s.LastSeenAt != nil {
			seen = s.LastSeenAt.UTC()
		}
		// last_connected_at moves only on the false -> true transition (SET reads the old row).
		if _, err := tx.Exec(ctx, `
			UPDATE mikrotik_router_vpns
			SET last_connected_at = CASE WHEN $2::boolean AND NOT connected THEN $3::timestamp ELSE last_connected_at END,
				connected = $2, status_at = $3::timestamp,
				last_seen_at = COALESCE($4::timestamp, last_seen_at), updated_at = now()
			WHERE peer_name = $1 AND revoked_at IS NULL`,
			s.Name, s.Connected, now.UTC(), seen); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
