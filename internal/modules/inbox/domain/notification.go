// Package domain holds the per-user notification inbox types.
package domain

import (
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"time"
)

// Type is the notification type; values must match user_notifications_type_check.
type Type string

const (
	TypeLike          Type = "social.like"
	TypeComment       Type = "social.comment"
	TypeReply         Type = "social.reply"
	TypeFollow        Type = "social.follow"
	TypePostHidden    Type = "social.post_hidden"
	TypeLeadAssigned  Type = "crm.lead_assigned"
	TypeInvoiceIssued Type = "billing.invoice_issued"
	TypeInvoiceDue    Type = "billing.invoice_due"
)

var ErrCursorInvalid = errors.New("inbox: invalid cursor")

// Entry is a notification to store. Empty strings mean NULL.
// GroupKey merges unread notifications of the same user into one row (actors are
// counted once). DedupeKey makes the insert idempotent; when both are set the
// dedupe semantics win and the row is not grouped.
type Entry struct {
	UserID, ActorUserID, OrganizationID, TargetType, TargetID, GroupKey, DedupeKey string
	Type                                                                           Type
	Data                                                                           map[string]any
}

type Actor struct {
	ID, Name, Username string
	AvatarURL          *string
}

type Notification struct {
	ID             string
	Type           Type
	OrganizationID *string
	Actor          *Actor
	ActorCount     int
	TargetType     string
	TargetID       *string
	Data           map[string]any
	Read           bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Cursor is a keyset position (updated_at, id).
type Cursor struct {
	At time.Time
	ID string
}

var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// IsUUID reports whether s is a lowercase canonical UUID.
func IsUUID(s string) bool { return uuidPattern.MatchString(s) }

// Encode returns base64url (no padding) of "RFC3339Nano|uuid".
func (c Cursor) Encode() string {
	return base64.RawURLEncoding.EncodeToString([]byte(c.At.UTC().Format(time.RFC3339Nano) + "|" + c.ID))
}

func DecodeCursor(s string) (Cursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return Cursor{}, ErrCursorInvalid
	}
	ts, id, ok := strings.Cut(string(raw), "|")
	if !ok || !IsUUID(id) {
		return Cursor{}, ErrCursorInvalid
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return Cursor{}, ErrCursorInvalid
	}
	return Cursor{At: at, ID: id}, nil
}
