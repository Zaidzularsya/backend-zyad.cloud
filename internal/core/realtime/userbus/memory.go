package userbus

import (
	"context"
	"sync"
)

// MemoryBus is an in-process Publisher and Subscriber, for tests and for
// deployments without Redis. It only reaches subscribers in the same process.
type MemoryBus struct {
	mu   sync.RWMutex
	next uint64
	subs map[string]map[uint64]chan Event
}

var (
	_ Publisher  = (*MemoryBus)(nil)
	_ Subscriber = (*MemoryBus)(nil)
)

func NewMemoryBus() *MemoryBus {
	return &MemoryBus{subs: make(map[string]map[uint64]chan Event)}
}

// PublishUser never blocks: an event for a subscriber whose buffer is full is dropped.
func (m *MemoryBus) PublishUser(_ context.Context, userID string, ev Event) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ch := range m.subs[userID] {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (m *MemoryBus) SubscribeUser(ctx context.Context, userID string) (<-chan Event, func(), error) {
	ch := make(chan Event, subscriberBuffer)

	m.mu.Lock()
	id := m.next
	m.next++
	if m.subs[userID] == nil {
		m.subs[userID] = make(map[uint64]chan Event)
	}
	m.subs[userID][id] = ch
	m.mu.Unlock()

	var once sync.Once
	done := make(chan struct{})
	cancel := func() {
		once.Do(func() {
			m.mu.Lock()
			delete(m.subs[userID], id)
			if len(m.subs[userID]) == 0 {
				delete(m.subs, userID)
			}
			close(ch)
			m.mu.Unlock()
			close(done)
		})
	}
	go func() {
		select {
		case <-ctx.Done():
			cancel()
		case <-done:
		}
	}()
	return ch, cancel, nil
}
