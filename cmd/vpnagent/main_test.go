package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// OpenVPN 2.6 reads exit code 2 as "authentication deferred", so every
// failure must be exactly 1.
func TestExitCodes(t *testing.T) {
	name := "r-" + strings.Repeat("a", 20)
	state := t.TempDir()
	sum := sha256.Sum256([]byte("s3cret"))
	users := `{"users":{"` + name + `":{"password_sha256":"` + hex.EncodeToString(sum[:]) + `"}}}`
	write := func(path, body string) string {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write(filepath.Join(state, "users.json"), users)
	good := write(filepath.Join(t.TempDir(), "good"), name+"\ns3cret\n")
	bad := write(filepath.Join(t.TempDir(), "bad"), name+"\nwrong\n")

	for _, c := range []struct {
		title string
		args  []string
		state string
		want  int
	}{
		{"good", []string{"auth", good}, state, 0},
		{"bad", []string{"auth", bad}, state, 1},
		{"no users file", []string{"auth", good}, t.TempDir(), 1},
		{"auth without file", []string{"auth"}, state, 1},
		{"auth with extra argument", []string{"auth", good, good}, state, 1},
		{"no command", nil, state, 1},
		{"unknown command", []string{"help"}, state, 1},
		{"run without config", []string{"run"}, state, 1},
	} {
		t.Run(c.title, func(t *testing.T) {
			var stderr bytes.Buffer
			getenv := func(k string) string {
				if k == "VPN_STATE_DIR" {
					return c.state
				}
				return ""
			}
			if got := execute(c.args, getenv, &stderr); got != c.want {
				t.Errorf("exit = %d, want %d (%s)", got, c.want, stderr.String())
			}
			if out := stderr.String(); strings.Contains(out, "s3cret") || strings.Contains(out, name) || strings.Contains(out, "wrong") {
				t.Errorf("stderr leaks credentials: %q", out)
			}
		})
	}
}
