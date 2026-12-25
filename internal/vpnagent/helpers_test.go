package vpnagent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func peerName(c string) string { return "r-" + strings.Repeat(c, 20) }

func passwordHash(password string) string {
	sum := sha256.Sum256([]byte(password))
	return hex.EncodeToString(sum[:])
}

func publicKey(b byte) string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32))
}

func ovpnPeer(c, password, addr string) OpenVPNPeer {
	return OpenVPNPeer{Name: peerName(c), PasswordSHA256: passwordHash(password), Address: netip.MustParseAddr(addr)}
}

func wgPeer(c string, key byte, addr string) WireGuardPeer {
	return WireGuardPeer{Name: peerName(c), PublicKey: publicKey(key), Address: netip.MustParseAddr(addr)}
}

func bufferLogger() (*slog.Logger, *bytes.Buffer) {
	buf := &bytes.Buffer{}
	return slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})), buf
}

type fakeSession struct {
	name, address string
	since         int64
}

// fakeManagement is a real unix socket server that speaks the subset of the
// OpenVPN management protocol the agent uses, with async lines mixed in.
type fakeManagement struct {
	path string

	mu       sync.Mutex
	sessions []fakeSession
	commands []string
	onKill   func()            // runs before a kill is answered
	replies  map[string]string // command -> raw reply, overrides the default
}

func newFakeManagement(t *testing.T, sessions ...fakeSession) *fakeManagement {
	t.Helper()
	dir, err := os.MkdirTemp("", "ovpn") // t.TempDir can exceed the socket path limit
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeManagement{path: filepath.Join(dir, "m.sock"), sessions: sessions, replies: map[string]string{}}
	ln, err := net.Listen("unix", f.path)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Go(func() { f.serve(conn) })
		}
	})
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
		_ = os.RemoveAll(dir)
	})
	return f
}

func (f *fakeManagement) serve(conn net.Conn) {
	defer conn.Close()
	fmt.Fprint(conn, ">INFO:OpenVPN Management Interface Version 5 -- type 'help' for more info\r\n")
	in := bufio.NewScanner(conn)
	for in.Scan() {
		fmt.Fprint(conn, f.reply(in.Text()))
	}
}

func (f *fakeManagement) reply(cmd string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = append(f.commands, cmd)
	if r, ok := f.replies[cmd]; ok {
		return r
	}
	if cmd == "status 2" {
		return statusText(f.sessions)
	}
	if name, ok := strings.CutPrefix(cmd, "kill "); ok {
		if f.onKill != nil {
			f.onKill()
		}
		kept := f.sessions[:0:0]
		for _, s := range f.sessions {
			if s.name != name {
				kept = append(kept, s)
			}
		}
		n := len(f.sessions) - len(kept)
		f.sessions = kept
		if n == 0 {
			return fmt.Sprintf("ERROR: common name '%s' not found\r\n", name)
		}
		return fmt.Sprintf(">CLIENT:DISCONNECT,1\r\nSUCCESS: common name '%s' found, %d client(s) killed\r\n", name, n)
	}
	return "ERROR: unknown command, enter 'help' for more options\r\n"
}

// kills returns the kill commands received since the last call.
func (f *fakeManagement) kills() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.commands {
		if c != "status 2" {
			out = append(out, c)
		}
	}
	f.commands = nil
	return out
}

func (f *fakeManagement) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

const clientListHeader = "HEADER,CLIENT_LIST,Common Name,Real Address,Virtual Address,Virtual IPv6 Address,Bytes Received,Bytes Sent,Connected Since,Connected Since (time_t),Username,Client ID,Peer ID,Data Channel Cipher\r\n"

func statusText(sessions []fakeSession) string {
	var b strings.Builder
	b.WriteString("TITLE,OpenVPN 2.6.14 x86_64-pc-linux-gnu [SSL (OpenSSL)] [LZO] [LZ4] [EPOLL]\r\n")
	b.WriteString("TIME,2026-12-21 10:00:00,1797847200\r\n")
	b.WriteString(clientListHeader)
	for i, s := range sessions {
		fmt.Fprintf(&b, "CLIENT_LIST,%s,192.0.2.%d:50000,%s,,1024,2048,2026-12-21 09:00:00,%d,%s,%d,%d,AES-256-GCM\r\n",
			s.name, i+1, s.address, s.since, s.name, i, i)
		if i == 0 {
			b.WriteString(">LOG:1797847200,I,something happened\r\n")
		}
	}
	b.WriteString("HEADER,ROUTING_TABLE,Virtual Address,Common Name,Real Address,Last Ref,Last Ref (time_t)\r\n")
	for i, s := range sessions {
		fmt.Fprintf(&b, "ROUTING_TABLE,%s,%s,192.0.2.%d:50000,2026-12-21 09:59:00,1797847140\r\n", s.address, s.name, i+1)
	}
	b.WriteString("GLOBAL_STATS,Max bcast/mcast queue length,0\r\nEND\r\n")
	return b.String()
}

// fakeWG emulates `wg show <if> dump` and `wg set <if> peer ...`.
type fakeWG struct {
	peers    map[string]*fakeWGPeer
	order    []string
	commands []string
	failShow error
	failSet  string // public key whose set/remove fails
}

type fakeWGPeer struct {
	allowed   string
	handshake int64
}

const fakePrivateKey = "PRIVATEKEYPRIVATEKEYPRIVATEKEYPRIVATEKEYPRI="

func newFakeWG() *fakeWG { return &fakeWG{peers: map[string]*fakeWGPeer{}} }

func (f *fakeWG) add(key, allowed string, handshake int64) {
	if f.peers[key] == nil {
		f.order = append(f.order, key)
	}
	f.peers[key] = &fakeWGPeer{allowed: allowed, handshake: handshake}
}

func (f *fakeWG) run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	if line == "wg show wg-routers dump" {
		if f.failShow != nil {
			return nil, f.failShow
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s\t%s\t51820\toff\n", fakePrivateKey, publicKey(255))
		for _, k := range f.order {
			if p := f.peers[k]; p != nil {
				fmt.Fprintf(&b, "%s\t(none)\t192.0.2.9:4000\t%s\t%d\t10\t20\toff\n", k, p.allowed, p.handshake)
			}
		}
		return []byte(b.String()), nil
	}
	f.commands = append(f.commands, line)
	if len(args) < 4 || args[0] != "set" || args[1] != "wg-routers" || args[2] != "peer" {
		return nil, fmt.Errorf("unexpected command %q", line)
	}
	key := args[3]
	if key == f.failSet {
		return nil, fmt.Errorf("exit status 1: bad key `%s'", key)
	}
	switch {
	case len(args) == 5 && args[4] == "remove":
		delete(f.peers, key)
	case len(args) == 6 && args[4] == "persistent-keepalive" && args[5] == "0" && f.peers[key] != nil:
	case len(args) == 6 && args[4] == "allowed-ips",
		len(args) == 10 && args[4] == "allowed-ips" && args[6] == "endpoint" && args[8] == "persistent-keepalive":
		old := f.peers[key]
		f.add(key, args[5], 0)
		if old != nil {
			f.peers[key].handshake = old.handshake
		}
	default:
		return nil, fmt.Errorf("unexpected command %q", line)
	}
	return nil, nil
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}
