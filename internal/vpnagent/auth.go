package vpnagent

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	usersFile = "users.json"
	// maxCredentialBytes is far above what OpenVPN accepts for both lines.
	maxCredentialBytes = 8 << 10
)

// user is one entry of users.json, the file shared between the agent, which
// writes it, and `vpnagent auth`, which OpenVPN runs for every login.
type user struct {
	PasswordSHA256 string `json:"password_sha256"`
	// ChangedAt (unix seconds) is when this password replaced another one, 0 if
	// it never did. Sessions older than it used the previous password and must
	// be killed. It lives on disk so that a failed kill is still retried after
	// an agent restart.
	ChangedAt int64 `json:"changed_at"`
}

type usersDocument struct {
	Users map[string]user `json:"users"`
}

func loadUsers(path string) (map[string]user, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc usersDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, errors.New("users file is not valid JSON")
	}
	return doc.Users, nil
}

func encodeUsers(users map[string]user) []byte {
	raw, _ := json.Marshal(usersDocument{Users: users}) // cannot fail: strings and integers only
	return append(raw, '\n')
}

var errDenied = errors.New("denied")

// Authenticate checks the file OpenVPN writes for `auth-user-pass-verify ...
// via-file`: username on line 1, password on line 2. Only a nil error allows
// the login, and no error names the user or the password.
func Authenticate(stateDir, credentialFile string) error {
	f, err := os.Open(credentialFile)
	if err != nil {
		return errors.New("credential file is not readable")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxCredentialBytes+1))
	if err != nil {
		return errors.New("credential file is not readable")
	}
	name, rest, _ := strings.Cut(string(raw), "\n")
	password, _, _ := strings.Cut(rest, "\n")
	if len(raw) > maxCredentialBytes || password == "" || !peerNamePattern.MatchString(name) {
		return errDenied
	}
	users, err := loadUsers(filepath.Join(stateDir, usersFile))
	if err != nil {
		return errors.New("users file is missing, unreadable, or invalid")
	}
	want, err := hex.DecodeString(users[name].PasswordSHA256)
	got := sha256.Sum256([]byte(password))
	if err != nil || subtle.ConstantTimeCompare(got[:], want) != 1 {
		return errDenied // an unknown user has an empty hash, which never matches
	}
	return nil
}
