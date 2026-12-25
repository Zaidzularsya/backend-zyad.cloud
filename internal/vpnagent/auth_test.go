package vpnagent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuth(t *testing.T) {
	state := t.TempDir()
	users := map[string]user{
		peerName("a"): {PasswordSHA256: passwordHash("s3cret")},
		peerName("b"): {PasswordSHA256: "not-a-hash"},
	}
	if _, err := writeFileIfChanged(filepath.Join(state, usersFile), encodeUsers(users)); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, body string
		ok         bool
	}{
		{"correct", peerName("a") + "\ns3cret\n", true},
		{"correct without final newline", peerName("a") + "\ns3cret", true},
		{"wrong password", peerName("a") + "\nwrong\n", false},
		{"password with trailing space", peerName("a") + "\ns3cret \n", false},
		{"hash given as password", peerName("a") + "\n" + passwordHash("s3cret") + "\n", false},
		{"unknown user", peerName("c") + "\ns3cret\n", false},
		{"path as user", "../x\ns3cret\n", false},
		{"broken stored hash", peerName("b") + "\n\n", false},
		{"empty password", peerName("a") + "\n\n", false},
		{"user only", peerName("a") + "\n", false},
		{"empty file", "", false},
		{"oversized", peerName("a") + "\ns3cret\n" + strings.Repeat("x", maxCredentialBytes), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cred")
			if err := os.WriteFile(path, []byte(c.body), 0o600); err != nil {
				t.Fatal(err)
			}
			err := Authenticate(state, path)
			if (err == nil) != c.ok {
				t.Fatalf("Authenticate = %v, want ok=%v", err, c.ok)
			}
			if err != nil && (strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), peerName("a"))) {
				t.Fatalf("error leaks credentials: %v", err)
			}
		})
	}
}

func TestAuthFailsClosedOnBadState(t *testing.T) {
	cred := filepath.Join(t.TempDir(), "cred")
	if err := os.WriteFile(cred, []byte(peerName("a")+"\ns3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if Authenticate(t.TempDir(), cred) == nil {
		t.Fatal("missing users.json must be refused")
	}
	for _, body := range []string{"", "{", "null", `{"users":null}`} {
		state := t.TempDir()
		if err := os.WriteFile(filepath.Join(state, usersFile), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if Authenticate(state, cred) == nil {
			t.Fatalf("users.json %q must be refused", body)
		}
	}
	if Authenticate(t.TempDir(), filepath.Join(t.TempDir(), "missing")) == nil {
		t.Fatal("missing credential file must be refused")
	}
}
