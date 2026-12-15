// Package firsttouch encodes and decodes the zy_ref first-touch attribution
// cookie. The cookie is readable by the SPA (not HttpOnly), so the format is a
// shared contract: base64url (no padding) of a small JSON object.
package firsttouch

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
)

const (
	CookieName = "zy_ref"
	MaxAge     = 30 * 24 * time.Hour
)

// Value is the decoded cookie payload.
type Value struct {
	Code        string
	Channel     string
	PostID      string
	FirstSeenAt time.Time
}

type wire struct {
	Code        string `json:"code"`
	Channel     string `json:"channel"`
	PostID      string `json:"post_id"`
	FirstSeenAt string `json:"first_seen_at"`
}

// Encode returns the cookie value. FirstSeenAt is written as RFC3339 UTC with
// second precision.
func Encode(v Value) string {
	w := wire{Code: v.Code, Channel: v.Channel, PostID: v.PostID}
	if !v.FirstSeenAt.IsZero() {
		w.FirstSeenAt = v.FirstSeenAt.UTC().Truncate(time.Second).Format(time.RFC3339)
	}
	b, _ := json.Marshal(w) // flat struct of strings: cannot fail
	return base64.RawURLEncoding.EncodeToString(b)
}

// Decode parses a cookie value. It returns false for empty, malformed or
// code-less input; callers must treat that as "no cookie".
func Decode(s string) (Value, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Value{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return Value{}, false
	}
	var w wire
	if err := json.Unmarshal(raw, &w); err != nil || w.Code == "" {
		return Value{}, false
	}
	v := Value{Code: w.Code, Channel: w.Channel, PostID: w.PostID}
	if w.FirstSeenAt != "" {
		if t, err := time.Parse(time.RFC3339, w.FirstSeenAt); err == nil {
			v.FirstSeenAt = t.UTC()
		}
	}
	return v, true
}
