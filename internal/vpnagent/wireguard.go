package vpnagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// wgConnectedWithin is how recent a handshake must be. An active tunnel makes a
// new one about every two minutes.
const wgConnectedWithin = 180 * time.Second

// wgEndpointsFile keeps the last address of every router, by public key.
const wgEndpointsFile = "wireguard-endpoints.json"

type commandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

// runCommand runs a program without a shell. The error carries the first line
// of stderr; stdout may hold a private key and never becomes part of an error.
func runCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if line, _, _ := strings.Cut(strings.TrimSpace(string(exit.Stderr)), "\n"); line != "" {
				return nil, fmt.Errorf("%w: %s", err, line)
			}
		}
		return nil, err
	}
	return out, nil
}

// WireGuard manages the peers of one existing interface with the wg tool.
type WireGuard struct {
	iface    string
	stateDir string
	run      commandRunner
	now      func() time.Time
	log      *slog.Logger

	desired   []WireGuardPeer
	endpoints map[string]string // nil until read from the state directory
}

func NewWireGuard(iface, stateDir string, log *slog.Logger) *WireGuard {
	return &WireGuard{iface: iface, stateDir: stateDir, run: runCommand, now: time.Now, log: log}
}

func (w *WireGuard) Apply(ctx context.Context, desired Peers) error {
	w.desired = desired.WireGuard
	live, err := w.dump(ctx)
	if err != nil {
		return err
	}
	wanted := make(map[string]bool, len(w.desired))
	for _, p := range w.desired {
		wanted[p.PublicKey] = true
	}
	var errs []error
	if err := w.rememberEndpoints(live); err != nil {
		errs = append(errs, err)
	}
	removed, set := 0, 0
	for _, p := range live {
		if wanted[p.publicKey] {
			continue
		}
		if err := w.setPeer(ctx, p.publicKey, "remove"); err != nil {
			errs = append(errs, fmt.Errorf("wireguard: remove an unknown peer: %w", err))
			continue
		}
		removed++
	}
	allowed := make(map[string]string, len(live))
	for _, p := range live {
		allowed[p.publicKey] = p.allowedIPs
	}
	for _, p := range w.desired {
		want := p.Address.String() + "/32"
		if allowed[p.PublicKey] == want {
			continue
		}
		args := []string{"allowed-ips", want}
		_, exists := allowed[p.PublicKey]
		endpoint := w.endpoints[p.PublicKey]
		callBack := !exists && endpoint != ""
		if callBack {
			// The hub restarted. The router keeps using its dead session for up to
			// two minutes; switching keepalive on makes the hub start a new one now.
			args = append(args, "endpoint", endpoint, "persistent-keepalive", "25")
		}
		err := w.setPeer(ctx, p.PublicKey, args...)
		if err == nil && callBack {
			err = w.setPeer(ctx, p.PublicKey, "persistent-keepalive", "0")
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("wireguard: set peer %s: %w", p.Name, err))
			continue
		}
		set++
	}
	if removed+set > 0 {
		w.log.Info("wireguard peers updated", "set", set, "removed", removed)
	}
	return errors.Join(errs...)
}

// rememberEndpoints records where the wanted routers are, for the next restart.
// A missing or damaged file only means a slower reconnect.
func (w *WireGuard) rememberEndpoints(live []wgLivePeer) error {
	path := filepath.Join(w.stateDir, wgEndpointsFile)
	if w.endpoints == nil {
		w.endpoints = map[string]string{}
		if data, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(data, &w.endpoints)
		}
	}
	current := make(map[string]string, len(live))
	for _, p := range live {
		current[p.publicKey] = p.endpoint
	}
	next := make(map[string]string, len(w.desired))
	for _, p := range w.desired {
		for _, endpoint := range []string{current[p.PublicKey], w.endpoints[p.PublicKey]} {
			if _, err := netip.ParseAddrPort(endpoint); err == nil { // "(none)" before the first packet
				next[p.PublicKey] = endpoint
				break
			}
		}
	}
	if maps.Equal(next, w.endpoints) {
		return nil
	}
	w.endpoints = next
	data, err := json.Marshal(next)
	if err == nil {
		_, err = writeFileIfChanged(path, data)
	}
	if err != nil {
		return fmt.Errorf("wireguard: save endpoints: %w", err)
	}
	return nil
}

// setPeer keeps the public key out of errors: wg quotes a bad argument.
func (w *WireGuard) setPeer(ctx context.Context, publicKey string, args ...string) error {
	_, err := w.run(ctx, "wg", append([]string{"set", w.iface, "peer", publicKey}, args...)...)
	if err != nil {
		return errors.New(strings.ReplaceAll(err.Error(), publicKey, "<key>"))
	}
	return nil
}

func (w *WireGuard) Status(ctx context.Context) ([]PeerStatus, error) {
	live, err := w.dump(ctx)
	if err != nil {
		return nil, err
	}
	handshakes := make(map[string]int64, len(live))
	for _, p := range live {
		handshakes[p.publicKey] = p.handshake
	}
	now := w.now()
	out := make([]PeerStatus, 0, len(w.desired))
	for _, p := range w.desired {
		st := PeerStatus{Name: p.Name}
		if at := handshakes[p.PublicKey]; at > 0 {
			seen := time.Unix(at, 0).UTC()
			st.LastSeenAt = &seen
			st.Connected = now.Sub(seen) <= wgConnectedWithin
		}
		out = append(out, st)
	}
	return out, nil
}

type wgLivePeer struct {
	publicKey, endpoint, allowedIPs string
	handshake                       int64 // unix seconds, 0 for never
}

func (w *WireGuard) dump(ctx context.Context) ([]wgLivePeer, error) {
	out, err := w.run(ctx, "wg", "show", w.iface, "dump")
	if err != nil {
		return nil, fmt.Errorf("wireguard: show %s: %w", w.iface, err)
	}
	return parseWireGuardDump(out)
}

// parseWireGuardDump reads `wg show <interface> dump`. The first line describes
// the interface and holds its private key, so errors never quote the input.
func parseWireGuardDump(out []byte) ([]wgLivePeer, error) {
	errFormat := errors.New("wireguard: dump has an unexpected format")
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(strings.Split(lines[0], "\t")) != 4 {
		return nil, errFormat
	}
	peers := make([]wgLivePeer, 0, len(lines)-1)
	for _, line := range lines[1:] {
		// public key, preshared key, endpoint, allowed ips, handshake, rx, tx, keepalive
		f := strings.Split(line, "\t")
		if len(f) != 8 {
			return nil, errFormat
		}
		handshake, err := strconv.ParseInt(f[4], 10, 64)
		if err != nil {
			return nil, errFormat
		}
		peers = append(peers, wgLivePeer{publicKey: f[0], endpoint: f[2], allowedIPs: f[3], handshake: handshake})
	}
	return peers, nil
}
