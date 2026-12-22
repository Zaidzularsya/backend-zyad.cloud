package vpnagent

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var ovpnNow = time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

func newTestOpenVPN(t *testing.T, m *fakeManagement) *OpenVPN {
	t.Helper()
	log, _ := bufferLogger()
	o := NewOpenVPN(filepath.Join(t.TempDir(), "state"), m.path, log)
	o.now = func() time.Time { return ovpnNow }
	return o
}

func mustApply(t *testing.T, b Backend, p Peers) {
	t.Helper()
	if err := b.Apply(testContext(t), p); err != nil {
		t.Fatalf("Apply: %v", err)
	}
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Errorf("%s = %q, %v; want %q", filepath.Base(path), got, err, want)
	}
	if info, err := os.Lstat(path); err != nil || info.Mode() != 0o640 {
		t.Errorf("%s mode = %v, %v; want 0640", filepath.Base(path), info.Mode(), err)
	}
}

func TestOpenVPNApply(t *testing.T) {
	early := ovpnNow.Add(-time.Hour).Unix()
	m := newFakeManagement(t)
	o := newTestOpenVPN(t, m)
	kept, rotated, moved, removed := ovpnPeer("a", "a", "198.18.0.10"), ovpnPeer("b", "b", "198.18.0.11"),
		ovpnPeer("c", "c", "198.18.0.12"), ovpnPeer("d", "d", "198.18.0.13")

	o.now = func() time.Time { return ovpnNow.Add(-2 * time.Hour) }
	mustApply(t, o, Peers{OpenVPN: []OpenVPNPeer{kept, rotated, moved, removed}})
	assertFile(t, filepath.Join(o.ccdDir, kept.Name), "ifconfig-push 198.18.0.10 255.255.192.0\n")
	if got := m.kills(); got != nil {
		t.Fatalf("kills on first apply = %q", got)
	}

	foreign := filepath.Join(o.ccdDir, "README")
	if err := os.WriteFile(foreign, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.set(func() {
		m.sessions = []fakeSession{
			{kept.Name, "198.18.0.10", early}, {rotated.Name, "198.18.0.11", early},
			{moved.Name, "198.18.0.12", early}, {removed.Name, "198.18.0.13", early},
			{"UNDEF", "", early}, {"x kill " + kept.Name, "", early},
		}
		// Kills must only happen once a killed client can no longer log back in.
		m.onKill = func() {
			if _, err := os.Stat(filepath.Join(o.ccdDir, removed.Name)); !os.IsNotExist(err) {
				t.Errorf("ccd of the removed peer still there when killing: %v", err)
			}
			users, _ := loadUsers(o.usersPath)
			if _, ok := users[removed.Name]; ok || users[rotated.Name].PasswordSHA256 != passwordHash("new") {
				t.Error("users.json not updated before killing")
			}
		}
	})
	o.now = func() time.Time { return ovpnNow }
	rotated.PasswordSHA256 = passwordHash("new")
	moved = ovpnPeer("c", "c", "198.18.0.20")
	next := Peers{OpenVPN: []OpenVPNPeer{kept, rotated, moved}}
	mustApply(t, o, next)

	want := []string{"kill " + rotated.Name, "kill " + moved.Name, "kill " + removed.Name}
	if got := m.kills(); !reflect.DeepEqual(got, want) {
		t.Errorf("kills = %q, want %q", got, want)
	}
	assertFile(t, filepath.Join(o.ccdDir, moved.Name), "ifconfig-push 198.18.0.20 255.255.192.0\n")
	if got, err := os.ReadFile(foreign); err != nil || string(got) != "mine" {
		t.Errorf("foreign ccd file was touched: %q, %v", got, err)
	}
	users, err := loadUsers(o.usersPath)
	if err != nil || len(users) != 3 || users[kept.Name].PasswordSHA256 != passwordHash("a") {
		t.Errorf("users = %v, %v", users, err)
	}
	if info, err := os.Lstat(o.usersPath); err != nil || info.Mode() != 0o640 {
		t.Errorf("users.json mode: %v, %v", info, err)
	}

	// Clients that came back after the change are left alone.
	m.set(func() {
		m.sessions = append(m.sessions, fakeSession{rotated.Name, "198.18.0.11", ovpnNow.Unix() + 1})
	})
	mustApply(t, o, next)
	if got := m.kills(); got != nil {
		t.Errorf("kills when nothing changed = %q", got)
	}
}

func TestOpenVPNApplyIsIdempotentAndAtomic(t *testing.T) {
	m := newFakeManagement(t)
	o := newTestOpenVPN(t, m)
	p := ovpnPeer("a", "a", "198.18.0.10")
	mustApply(t, o, Peers{OpenVPN: []OpenVPNPeer{p}})
	before, _ := os.Stat(o.usersPath)
	ccdBefore, _ := os.Stat(filepath.Join(o.ccdDir, p.Name))
	o.now = func() time.Time { return ovpnNow.Add(time.Minute) }
	mustApply(t, o, Peers{OpenVPN: []OpenVPNPeer{p}})
	after, _ := os.Stat(o.usersPath)
	ccdAfter, _ := os.Stat(filepath.Join(o.ccdDir, p.Name))
	if !os.SameFile(before, after) || !os.SameFile(ccdBefore, ccdAfter) {
		t.Error("unchanged files were rewritten")
	}

	// A replaced file is a new inode (rename), and no temp file is left behind.
	mustApply(t, o, Peers{})
	after, _ = os.Stat(o.usersPath)
	if os.SameFile(before, after) {
		t.Error("users.json was edited in place")
	}
	for _, dir := range []string{filepath.Dir(o.usersPath), o.ccdDir} {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.Name() != usersFile && e.Name() != "ccd" {
				t.Errorf("leftover file %s", e.Name())
			}
		}
	}
}

func TestOpenVPNApplyRepairsDrift(t *testing.T) {
	m := newFakeManagement(t)
	o := newTestOpenVPN(t, m)
	p := ovpnPeer("a", "a", "198.18.0.10")
	desired := Peers{OpenVPN: []OpenVPNPeer{p}}
	mustApply(t, o, desired)
	path := filepath.Join(o.ccdDir, p.Name)
	if err := os.WriteFile(path, []byte("push \"route 0.0.0.0 0.0.0.0\"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(o.usersPath, 0o600); err != nil {
		t.Fatal(err)
	}
	mustApply(t, o, desired)
	assertFile(t, path, "ifconfig-push 198.18.0.10 255.255.192.0\n")
	if info, _ := os.Stat(o.usersPath); info.Mode() != 0o640 {
		t.Errorf("users.json mode = %v", info.Mode())
	}
}

func TestOpenVPNRetriesFailedKill(t *testing.T) {
	gone, rotated := ovpnPeer("a", "a", "198.18.0.10"), ovpnPeer("b", "b", "198.18.0.11")
	early := ovpnNow.Add(-time.Hour).Unix()
	m := newFakeManagement(t)
	o := newTestOpenVPN(t, m)
	o.now = func() time.Time { return ovpnNow.Add(-2 * time.Hour) }
	mustApply(t, o, Peers{OpenVPN: []OpenVPNPeer{gone, rotated}})

	m.set(func() {
		m.sessions = []fakeSession{{gone.Name, "198.18.0.10", early}, {rotated.Name, "198.18.0.11", early}}
		m.replies["kill "+gone.Name] = "ERROR: something went wrong\r\n"
		m.replies["kill "+rotated.Name] = "ERROR: something went wrong\r\n"
	})
	o.now = func() time.Time { return ovpnNow }
	rotated.PasswordSHA256 = passwordHash("new")
	desired := Peers{OpenVPN: []OpenVPNPeer{rotated}}
	if err := o.Apply(testContext(t), desired); err == nil {
		t.Fatal("a failed kill must be reported")
	}
	if got := m.kills(); len(got) != 2 {
		t.Fatalf("one failed kill must not stop the next: %q", got)
	}

	// A new agent process has no memory of the change, only the files.
	m.set(func() { m.replies = map[string]string{} })
	restarted := NewOpenVPN(filepath.Dir(o.usersPath), m.path, o.log)
	restarted.now = func() time.Time { return ovpnNow.Add(time.Minute) }
	mustApply(t, restarted, desired)
	if got, want := m.kills(), []string{"kill " + gone.Name, "kill " + rotated.Name}; !reflect.DeepEqual(got, want) {
		t.Errorf("kills after restart = %q, want %q", got, want)
	}
}

func TestOpenVPNKillNotFoundIsDone(t *testing.T) {
	p := ovpnPeer("a", "a", "198.18.0.10")
	m := newFakeManagement(t, fakeSession{p.Name, "198.18.0.10", 1})
	m.replies["kill "+p.Name] = "ERROR: common name '" + p.Name + "' not found\r\n"
	mustApply(t, newTestOpenVPN(t, m), Peers{})
	if got := m.kills(); len(got) != 1 {
		t.Errorf("kills = %q", got)
	}
}

func TestOpenVPNFilesAreUpdatedWhenServerIsDown(t *testing.T) {
	m := newFakeManagement(t)
	o := newTestOpenVPN(t, m)
	o.socket = filepath.Join(t.TempDir(), "none.sock")
	p := ovpnPeer("a", "a", "198.18.0.10")
	if err := o.Apply(testContext(t), Peers{OpenVPN: []OpenVPNPeer{p}}); err == nil {
		t.Fatal("want an error when the management socket is missing")
	}
	assertFile(t, filepath.Join(o.ccdDir, p.Name), "ifconfig-push 198.18.0.10 255.255.192.0\n")
	if _, err := o.Status(testContext(t)); err == nil {
		t.Fatal("Status must fail, not report peers as disconnected")
	}
}

func TestOpenVPNFailedWriteStillKillsRemovedOnly(t *testing.T) {
	kept, gone := ovpnPeer("a", "a", "198.18.0.10"), ovpnPeer("b", "b", "198.18.0.11")
	// kept has a stale address, but its new one may not be on disk.
	m := newFakeManagement(t, fakeSession{kept.Name, "198.18.0.99", 1}, fakeSession{gone.Name, "198.18.0.11", 1})
	o := newTestOpenVPN(t, m)
	// A directory in place of users.json makes the final rename fail.
	if err := os.MkdirAll(o.usersPath, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := o.Apply(testContext(t), Peers{OpenVPN: []OpenVPNPeer{kept}}); err == nil {
		t.Fatal("want the write error")
	}
	if got, want := m.kills(), []string{"kill " + gone.Name}; !reflect.DeepEqual(got, want) {
		t.Errorf("kills = %q, want %q", got, want)
	}
}

func TestOpenVPNStatusParsing(t *testing.T) {
	a, b, c, d := ovpnPeer("a", "a", "198.18.0.10"), ovpnPeer("b", "b", "198.18.0.11"),
		ovpnPeer("c", "c", "198.18.0.12"), ovpnPeer("d", "d", "198.18.0.13")
	since := ovpnNow.Unix() + 1
	m := newFakeManagement(t)
	o := newTestOpenVPN(t, m)
	mustApply(t, o, Peers{OpenVPN: []OpenVPNPeer{a, b, c, d}})
	m.set(func() {
		// d is still negotiating: it has no address yet.
		m.sessions = []fakeSession{{a.Name, "198.18.0.10", since}, {b.Name, "198.18.0.11", since}, {d.Name, "", since}}
	})
	got, err := o.Status(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	now := ovpnNow
	want := []PeerStatus{{a.Name, true, &now}, {b.Name, true, &now}, {c.Name, false, nil}, {d.Name, false, nil}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("status = %+v\nwant     %+v", got, want)
	}
}

func TestOpenVPNStatusRejectsBadReplies(t *testing.T) {
	for name, reply := range map[string]string{
		"error reply":       "ERROR: not now\r\n",
		"no client header":  "TITLE,x\r\nEND\r\n",
		"short client line": clientListHeader + "CLIENT_LIST,x\r\nEND\r\n",
		"bad time":          clientListHeader + "CLIENT_LIST,x,,,,,,,soon,x,1,1,x\r\nEND\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			m := newFakeManagement(t)
			m.replies["status 2"] = reply
			if _, err := newTestOpenVPN(t, m).Status(testContext(t)); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestManagementReadDeadline(t *testing.T) {
	m := newFakeManagement(t)
	m.replies["status 2"] = clientListHeader // never sends END
	o := newTestOpenVPN(t, m)
	o.readTimeout = 50 * time.Millisecond
	start := time.Now()
	if _, err := o.Status(testContext(t)); err == nil {
		t.Fatal("want a timeout")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("took %v", took)
	}
}

func TestManagementRejectsInjectedCommand(t *testing.T) {
	m := newFakeManagement(t)
	c, err := dialManagement(testContext(t), m.path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	for _, name := range []string{"x\nsignal SIGTERM", "", peerName("a") + "\n", "a b"} {
		if err := c.kill(name); err == nil || !strings.Contains(err.Error(), "invalid peer name") {
			t.Errorf("kill(%q) = %v", name, err)
		}
	}
	if got := m.kills(); got != nil {
		t.Errorf("commands sent: %q", got)
	}
}

// A login that races with the registration of a new peer used the right
// password, so it must not be closed as "password changed".
func TestOpenVPNKeepsSessionOfNewPeer(t *testing.T) {
	p := ovpnPeer("a", "a", "198.18.0.10")
	m := newFakeManagement(t, fakeSession{p.Name, "198.18.0.10", ovpnNow.Unix()})
	mustApply(t, newTestOpenVPN(t, m), Peers{OpenVPN: []OpenVPNPeer{p}})
	if got := m.kills(); got != nil {
		t.Errorf("kills = %q", got)
	}
}
