package vpnagent

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"regexp"
	"time"
)

type Peers struct {
	OpenVPN   []OpenVPNPeer
	WireGuard []WireGuardPeer
}

type OpenVPNPeer struct {
	Name, PasswordSHA256 string
	Address              netip.Addr
}

type WireGuardPeer struct {
	Name, PublicKey string
	Address         netip.Addr
}

type PeerStatus struct {
	Name       string     `json:"name"`
	Connected  bool       `json:"connected"`
	LastSeenAt *time.Time `json:"last_seen_at"`
}

// API is the source of the desired peers and the receiver of their status.
type API interface {
	Peers(ctx context.Context) (Peers, error)
	SendStatus(ctx context.Context, statuses []PeerStatus) error
}

// Backend is one VPN server. Status covers the peers of the last Apply.
type Backend interface {
	Apply(ctx context.Context, desired Peers) error
	Status(ctx context.Context) ([]PeerStatus, error)
}

// maxSkipDetails bounds how many skipped entries one error describes.
const maxSkipDetails = 20

// Each backend call has its own limit, so a hung server cannot use up the
// cycle of the other one. cycleTimeout leaves room for both plus the API calls.
var (
	applyTimeout  = 8 * time.Second
	statusTimeout = 3 * time.Second
	cycleTimeout  = 40 * time.Second
)

var (
	peerNamePattern = regexp.MustCompile(`^r-[a-z0-9]{20}$`)
	sha256Pattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)

	// The first address of each subnet is the hub itself.
	openVPNSubnet   = netip.MustParsePrefix("198.18.0.0/18")
	wireGuardSubnet = netip.MustParsePrefix("198.18.64.0/18")
)

// Reconcile runs one cycle: read the desired peers, apply them, report status.
// If the lists cannot be read or trusted, nothing is applied or reported.
// Otherwise everything that went wrong, skipped entries included, is in the
// returned error and the rest is still done.
func Reconcile(ctx context.Context, api API, backends []Backend) error {
	received, err := api.Peers(ctx)
	if err != nil {
		return fmt.Errorf("get peers: %w", err)
	}
	desired, skipped := validPeers(received)
	if n := len(skipped); n > maxSkipDetails {
		skipped = append(skipped[:maxSkipDetails:maxSkipDetails], fmt.Errorf("skipped %d more", n-maxSkipDetails))
	}
	// Entries but no valid one means a broken API, not that every peer was
	// revoked: applying it would disconnect all routers.
	if len(received.OpenVPN) > 0 && len(desired.OpenVPN) == 0 || len(received.WireGuard) > 0 && len(desired.WireGuard) == 0 {
		return fmt.Errorf("get peers: a list has no valid entry, nothing applied: %w", errors.Join(skipped...))
	}
	errs := skipped

	var statuses []PeerStatus
	readable := false
	for _, b := range backends {
		if err := withTimeout(ctx, applyTimeout, func(ctx context.Context) error { return b.Apply(ctx, desired) }); err != nil {
			errs = append(errs, err)
		}
		err := withTimeout(ctx, statusTimeout, func(ctx context.Context) error {
			got, err := b.Status(ctx)
			if err == nil {
				readable = true
				statuses = append(statuses, got...)
			}
			return err
		})
		if err != nil {
			// Unknown is not disconnected: leave these peers out of the report.
			errs = append(errs, err)
		}
	}
	if readable {
		if err := api.SendStatus(ctx, statuses); err != nil {
			errs = append(errs, fmt.Errorf("send status: %w", err))
		}
	}
	return errors.Join(errs...)
}

func withTimeout(ctx context.Context, d time.Duration, fn func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	return fn(ctx)
}

// validPeers drops entries that must not reach a server. Names, addresses and
// keys are unique; on a duplicate the first entry wins.
func validPeers(in Peers) (Peers, []error) {
	var out Peers
	var skipped []error
	seen := map[string]bool{}
	check := func(list string, i int, name string, credentialOK bool, addr netip.Addr, subnet netip.Prefix, key string) bool {
		var reason string
		switch {
		case !peerNamePattern.MatchString(name):
			skipped = append(skipped, fmt.Errorf("skipped %s[%d]: invalid name", list, i))
			return false
		case !credentialOK:
			reason = "invalid credential"
		case !isClientAddress(subnet, addr):
			reason = "address is not a client address of its subnet"
		case seen[name]:
			reason = "duplicate name"
		case seen[addr.String()]:
			reason = "duplicate address"
		case key != "" && seen[key]:
			reason = "duplicate public key"
		default:
			seen[name], seen[addr.String()] = true, true
			if key != "" {
				seen[key] = true
			}
			return true
		}
		skipped = append(skipped, fmt.Errorf("skipped %s peer %s: %s", list, name, reason))
		return false
	}
	for i, p := range in.OpenVPN {
		if check("openvpn", i, p.Name, sha256Pattern.MatchString(p.PasswordSHA256), p.Address, openVPNSubnet, "") {
			out.OpenVPN = append(out.OpenVPN, p)
		}
	}
	for i, p := range in.WireGuard {
		if check("wireguard", i, p.Name, isPublicKey(p.PublicKey), p.Address, wireGuardSubnet, p.PublicKey) {
			out.WireGuard = append(out.WireGuard, p)
		}
	}
	return out, skipped
}

// isClientAddress excludes the network, hub (first) and broadcast addresses.
func isClientAddress(subnet netip.Prefix, a netip.Addr) bool {
	return subnet.Contains(a) && subnet.Contains(a.Next()) && a != subnet.Addr() && a != subnet.Addr().Next()
}

// isPublicKey accepts only the canonical form, which is what `wg` prints back.
func isPublicKey(s string) bool {
	raw, err := base64.StdEncoding.DecodeString(s)
	return err == nil && len(raw) == 32 && base64.StdEncoding.EncodeToString(raw) == s
}

// portPattern matches the ephemeral ports in network errors, which differ on
// every attempt.
var portPattern = regexp.MustCompile(`:\d+`)

// errorReminder is how often an error that does not change is logged again.
const errorReminder = 10 * time.Minute

// Run reconciles until ctx ends. Cycles never overlap. Stopping leaves the
// servers as they are, so routers stay connected while the agent restarts.
func Run(ctx context.Context, api API, backends []Backend, interval time.Duration, log *slog.Logger) {
	log.Info("vpn agent started", "interval", interval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var lastError string
	var loggedAt time.Time
	for ctx.Err() == nil {
		err := withTimeout(ctx, cycleTimeout, func(ctx context.Context) error { return Reconcile(ctx, api, backends) })
		if ctx.Err() != nil {
			break // the error, if any, is only the shutdown
		}
		switch {
		case err != nil:
			key := portPattern.ReplaceAllString(err.Error(), "")
			if key != lastError || time.Since(loggedAt) >= errorReminder {
				log.Error("vpn reconcile failed", "error", err)
				lastError, loggedAt = key, time.Now()
			}
		case lastError != "":
			log.Info("vpn reconcile recovered")
			lastError = ""
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	log.Info("vpn agent stopped")
}
