// Package domain holds the direct-message (1:1) types and repository contract.
package domain

import (
	"context"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"time"
)

var (
	ErrNotFound         = errors.New("messaging: not found")
	ErrCursorInvalid    = errors.New("messaging: invalid cursor")
	ErrClientIDConflict = errors.New("messaging: client_id already used in another conversation")
	ErrSelfConversation = errors.New("messaging: cannot start a conversation with yourself")
	// ErrMediaInUse: the photo is already attached to another message.
	ErrMediaInUse = errors.New("messaging: media already attached to another message")
)

type Peer struct {
	ID, Name, Username string
	AvatarURL          *string
}

type Message struct {
	ID, ConversationID, SenderUserID, Body, ClientID string
	MediaID                                          *string
	CreatedAt                                        time.Time
}

type Conversation struct {
	ID          string
	Peer        Peer
	LastMessage *Message
	UnreadCount int
	UpdatedAt   time.Time
	Blocked     bool
}

// DMRepository persists conversations and messages. Invalid UUID arguments are
// reported as ErrNotFound.
type DMRepository interface {
	// GetOrCreate returns the pair's conversation; created is true only for the
	// call that inserted it. A new conversation stays hidden for userB until the
	// first message, so starting one cannot push entries into userB's list.
	GetOrCreate(ctx context.Context, userA, userB string) (convID string, created bool, err error)
	// IsParticipant returns the other participant's id, or ErrNotFound.
	IsParticipant(ctx context.Context, convID, userID string) (peerID string, err error)
	ListConversations(ctx context.Context, userID string, after *Cursor, limit int) ([]Conversation, error)
	// GetConversation is one conversation as seen by userID, hidden or not.
	GetConversation(ctx context.Context, convID, userID string) (Conversation, error)
	ListMessages(ctx context.Context, convID, userID string, before, after *Cursor, limit int) ([]Message, error)
	// Send is idempotent per (sender, client_id): created=false returns the existing message.
	// ErrMediaInUse when the media is attached to another message.
	Send(ctx context.Context, convID, senderID string, m Message) (msg Message, created bool, err error)
	MarkRead(ctx context.Context, convID, userID, messageID string) (unreadTotal int, err error)
	// Clear hides the history up to now (database clock) and the conversation for userID.
	Clear(ctx context.Context, convID, userID string) error
	UnreadTotal(ctx context.Context, userID string) (int, error)
	// MediaUsedByOtherMessage is true when mediaID is attached to a message other
	// than the sender's (senderID, clientID) message, so a retry is not a reuse.
	MediaUsedByOtherMessage(ctx context.Context, mediaID, senderID, clientID string) (bool, error)
	// CanAccessMedia is nil when userID takes part in a conversation holding a
	// live message with mediaID that is still in the user's history; ErrNotFound otherwise.
	CanAccessMedia(ctx context.Context, mediaID, userID string) error
}

// Cursor is a keyset position (created_at or last_message_at, id).
type Cursor struct {
	CreatedAt time.Time
	ID        string
}

var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func IsUUID(s string) bool { return uuidPattern.MatchString(s) }

// Encode returns base64url (no padding) of "RFC3339Nano|uuid".
func (c Cursor) Encode() string {
	return base64.RawURLEncoding.EncodeToString([]byte(c.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + c.ID))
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
	return Cursor{CreatedAt: at, ID: id}, nil
}
