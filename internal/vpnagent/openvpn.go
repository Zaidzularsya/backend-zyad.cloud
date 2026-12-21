package vpnagent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// openVPNNetmask belongs to openVPNSubnet (topology subnet).
const openVPNNetmask = "255.255.192.0"

// stateFileMode lets the group OpenVPN dropped to read the files. The group
// comes from the state directory, which must be setgid to that group.
const stateFileMode fs.FileMode = 0o640

// OpenVPN controls the server through users.json (logins), the ccd directory
// (addresses, and with ccd-exclusive the list of allowed names) and the
// management socket (live sessions).
type OpenVPN struct {
	usersPath   string
	ccdDir      string
	socket      string
	readTimeout time.Duration
	now         func() time.Time
	log         *slog.Logger

	desired []OpenVPNPeer
}

func NewOpenVPN(stateDir, socket string, log *slog.Logger) *OpenVPN {
	return &OpenVPN{
		usersPath:   filepath.Join(stateDir, usersFile),
		ccdDir:      filepath.Join(stateDir, "ccd"),
		socket:      socket,
		readTimeout: 2 * time.Second,
		now:         time.Now,
		log:         log,
	}
}

// EnsureDirs creates the state directories. OpenVPN refuses to start without
// its client-config-dir, so this must not wait for the first peer list.
func (o *OpenVPN) EnsureDirs() error {
	return os.MkdirAll(o.ccdDir, 0o750)
}

// Apply updates the files first and kills sessions last, so a killed client
// cannot log back in with what it had.
func (o *OpenVPN) Apply(ctx context.Context, desired Peers) error {
	o.desired = desired.OpenVPN
	users, err := o.writeFiles(ctx, desired.OpenVPN)
	if err != nil {
		err = fmt.Errorf("openvpn files: %w", err)
	}
	if killErr := o.killStale(ctx, users, err == nil); killErr != nil {
		err = errors.Join(err, fmt.Errorf("openvpn sessions: %w", killErr))
	}
	return err
}

// writeFiles does as much as it can and returns the users it wanted to write.
func (o *OpenVPN) writeFiles(ctx context.Context, desired []OpenVPNPeer) (map[string]user, error) {
	var errs []error
	previous, err := loadUsers(o.usersPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, err)
	}
	now := o.now().Unix()
	users := make(map[string]user, len(desired))
	for _, p := range desired {
		u := user{PasswordSHA256: p.PasswordSHA256}
		if old, ok := previous[p.Name]; ok {
			// min: after the clock was set back, a time in the future would
			// make every new session look too old.
			u.ChangedAt = min(old.ChangedAt, now)
			if old.PasswordSHA256 != u.PasswordSHA256 {
				u.ChangedAt = now
			}
		}
		users[p.Name] = u
	}
	if err := o.EnsureDirs(); err != nil {
		return users, errors.Join(append(errs, err)...)
	}
	changed, err := writeFileIfChanged(o.usersPath, encodeUsers(users))
	if err != nil {
		errs = append(errs, err)
	} else if changed {
		o.log.Info("openvpn users updated", "peers", len(users))
	}

	entries, err := os.ReadDir(o.ccdDir)
	if err != nil {
		errs = append(errs, err)
	}
	for _, e := range entries {
		if _, wanted := users[e.Name()]; wanted || !peerNamePattern.MatchString(e.Name()) {
			continue
		}
		if err := os.Remove(filepath.Join(o.ccdDir, e.Name())); err != nil {
			errs = append(errs, err)
		}
	}
	for _, p := range desired {
		if err := ctx.Err(); err != nil {
			return users, errors.Join(append(errs, err)...)
		}
		content := "ifconfig-push " + p.Address.String() + " " + openVPNNetmask + "\n"
		if _, err := writeFileIfChanged(filepath.Join(o.ccdDir, p.Name), []byte(content)); err != nil {
			errs = append(errs, err)
		}
	}
	return users, errors.Join(errs...)
}

// killStale compares the live sessions with the desired peers on every cycle,
// so a kill that failed is simply tried again. filesOK is false when the new
// credentials or addresses may not be on disk yet: then only sessions of
// removed peers are killed, because the others would come back unchanged.
func (o *OpenVPN) killStale(ctx context.Context, users map[string]user, filesOK bool) error {
	m, err := dialManagement(ctx, o.socket, o.readTimeout)
	if err != nil {
		return err
	}
	defer m.close()
	sessions, err := m.sessions()
	if err != nil {
		return err
	}
	addresses := make(map[string]string, len(o.desired))
	for _, p := range o.desired {
		addresses[p.Name] = p.Address.String()
	}
	var errs []error
	done := map[string]bool{}
	for _, s := range sessions {
		// A client that has not logged in yet is listed as UNDEF. No other name
		// can pass `vpnagent auth`.
		if done[s.Name] || !peerNamePattern.MatchString(s.Name) {
			continue
		}
		var reason string
		u, wanted := users[s.Name]
		switch {
		case !wanted:
			reason = "peer removed"
		case filesOK && s.Since <= u.ChangedAt:
			reason = "password changed"
		case filesOK && s.Address != "" && s.Address != addresses[s.Name]:
			reason = "address changed"
		default:
			continue
		}
		done[s.Name] = true
		if err := m.kill(s.Name); err != nil {
			errs = append(errs, fmt.Errorf("kill %s: %w", s.Name, err))
			if !errors.Is(err, errRefused) {
				break // the connection is broken
			}
			continue
		}
		o.log.Info("openvpn session closed", "peer", s.Name, "reason", reason)
	}
	return errors.Join(errs...)
}

// Status reports a peer as connected once its session has the right address.
func (o *OpenVPN) Status(ctx context.Context) ([]PeerStatus, error) {
	m, err := dialManagement(ctx, o.socket, o.readTimeout)
	if err != nil {
		return nil, fmt.Errorf("openvpn status: %w", err)
	}
	defer m.close()
	sessions, err := m.sessions()
	if err != nil {
		return nil, fmt.Errorf("openvpn status: %w", err)
	}
	live := make(map[session]bool, len(sessions))
	for _, s := range sessions {
		live[session{Name: s.Name, Address: s.Address}] = true
	}
	now := o.now().UTC()
	out := make([]PeerStatus, 0, len(o.desired))
	for _, p := range o.desired {
		st := PeerStatus{Name: p.Name}
		if live[session{Name: p.Name, Address: p.Address.String()}] {
			st.Connected, st.LastSeenAt = true, &now
		}
		out = append(out, st)
	}
	return out, nil
}

// writeFileIfChanged replaces path atomically, unless it already is a regular
// file with this content and mode.
func writeFileIfChanged(path string, data []byte) (changed bool, err error) {
	if info, err := os.Lstat(path); err == nil && info.Mode() == stateFileMode {
		if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
			return false, nil
		}
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".vpnagent-*")
	if err != nil {
		return false, err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if _, err = f.Write(data); err != nil {
		return false, err
	}
	if err = f.Chmod(stateFileMode); err != nil {
		return false, err
	}
	if err = f.Sync(); err != nil {
		return false, err
	}
	if err = f.Close(); err != nil {
		return false, err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return false, err
	}
	return true, nil
}
