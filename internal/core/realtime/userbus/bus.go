// Package userbus carries per-user realtime events (DM messages, read
// receipts, typing, notification and unread counters) from the code that
// causes them to the user's WebSocket connections over Redis pub/sub.
// Delivery is at-most-once: clients must refetch state after every (re)connect.
package userbus

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

const (
	subscribeTimeout = 5 * time.Second
	subscriberBuffer = 32
)

// Event is one realtime message addressed to a single user.
type Event struct {
	// Type: "dm.message", "dm.read", "dm.typing", "notification.new", "unread".
	Type               string          `json:"type"`
	ConversationID     string          `json:"conversation_id,omitempty"`
	UserID             string          `json:"user_id,omitempty"`
	MessageID          string          `json:"message_id,omitempty"`
	Message            json.RawMessage `json:"message,omitempty"` // MessageDTO JSON
	DMUnread           *int            `json:"dm_unread,omitempty"`
	NotificationUnread *int            `json:"notification_unread,omitempty"`
}

// Publisher sends events to one user. It never reports errors to the caller:
// a lost event only degrades clients to refetching.
type Publisher interface {
	PublishUser(ctx context.Context, userID string, ev Event)
}

// Subscriber streams one user's events until cancel is called or ctx ends,
// after which the channel is closed.
type Subscriber interface {
	SubscribeUser(ctx context.Context, userID string) (<-chan Event, func(), error)
}

type redisPubSub interface {
	Publish(ctx context.Context, channel string, message interface{}) *goredis.IntCmd
	Subscribe(ctx context.Context, channels ...string) *goredis.PubSub
}

// Bus is the Redis-backed Publisher and Subscriber.
type Bus struct {
	redis redisPubSub
	log   *slog.Logger
}

var (
	_ Publisher  = (*Bus)(nil)
	_ Subscriber = (*Bus)(nil)
)

func NewBus(redis redisPubSub, log *slog.Logger) *Bus {
	if log == nil {
		log = slog.Default()
	}
	return &Bus{redis: redis, log: log}
}

func channel(userID string) string {
	return "user:events:" + userID
}

func (b *Bus) PublishUser(ctx context.Context, userID string, ev Event) {
	payload, err := json.Marshal(ev)
	if err != nil {
		b.log.Warn("userbus: marshal event", "error", err)
		return
	}
	if err := b.redis.Publish(ctx, channel(userID), payload).Err(); err != nil {
		b.log.Warn("userbus: publish failed", "type", ev.Type, "error", err)
	}
}

func (b *Bus) SubscribeUser(ctx context.Context, userID string) (<-chan Event, func(), error) {
	pubsub := b.redis.Subscribe(ctx, channel(userID))

	// Wait for the subscription to be active so an unreachable Redis is
	// reported now instead of leaving a connection that never delivers.
	confirmCtx, cancelConfirm := context.WithTimeout(ctx, subscribeTimeout)
	_, err := pubsub.Receive(confirmCtx)
	cancelConfirm()
	if err != nil {
		_ = pubsub.Close()
		return nil, nil, fmt.Errorf("subscribe: %w", err)
	}

	out := make(chan Event, subscriberBuffer)
	done := make(chan struct{})
	go func() {
		defer close(out)
		messages := pubsub.Channel()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case message, ok := <-messages:
				if !ok {
					return
				}
				var ev Event
				if err := json.Unmarshal([]byte(message.Payload), &ev); err != nil {
					b.log.Warn("userbus: bad event payload", "error", err)
					continue
				}
				select {
				case out <- ev:
				case <-done:
					return
				case <-ctx.Done():
					return
				}
			}
		}
	}()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			close(done)
			_ = pubsub.Close()
		})
	}
	return out, cancel, nil
}
