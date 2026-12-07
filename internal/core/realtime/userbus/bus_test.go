package userbus

import (
	"context"
	"testing"
	"time"
)

func TestMemoryBus_DeliversOnlyToSubscribedUser(t *testing.T) {
	bus := NewMemoryBus()
	ctx := context.Background()

	chA, cancelA, err := bus.SubscribeUser(ctx, "user-a")
	if err != nil {
		t.Fatalf("subscribe a: %v", err)
	}
	chB, cancelB, err := bus.SubscribeUser(ctx, "user-b")
	if err != nil {
		t.Fatalf("subscribe b: %v", err)
	}
	defer cancelB()

	bus.PublishUser(ctx, "user-b", Event{Type: "dm.message", ConversationID: "c1"})

	select {
	case ev := <-chB:
		if ev.Type != "dm.message" || ev.ConversationID != "c1" {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("subscriber B did not receive event")
	}
	select {
	case ev := <-chA:
		t.Fatalf("subscriber A must not receive event for B: %+v", ev)
	case <-time.After(50 * time.Millisecond):
	}

	cancelA()
	cancelA() // idempotent
	if _, ok := <-chA; ok {
		t.Fatal("channel A should be closed after cancel")
	}
	// Publishing after cancel must not panic or block.
	bus.PublishUser(ctx, "user-a", Event{Type: "unread"})
}

func TestMemoryBus_DropsWhenBufferFull(t *testing.T) {
	bus := NewMemoryBus()
	ctx := context.Background()
	_, cancel, _ := bus.SubscribeUser(ctx, "u")
	defer cancel()
	done := make(chan struct{})
	go func() {
		for i := 0; i < subscriberBuffer*3; i++ {
			bus.PublishUser(ctx, "u", Event{Type: "unread"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("publisher blocked on full subscriber buffer")
	}
}
