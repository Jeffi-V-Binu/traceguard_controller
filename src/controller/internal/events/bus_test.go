package events_test

import (
	"sync"
	"testing"
	"time"

	"github.com/traceguard/controller/internal/events"
)

func TestBus_FanOutAndTopicIsolation(t *testing.T) {
	b := events.NewBus(8)
	defer b.Close()

	subA1 := b.Subscribe("topic.a")
	subA2 := b.Subscribe("topic.a")
	subB := b.Subscribe("topic.b")

	b.Publish("topic.a", "hello-a")
	b.Publish("topic.b", "hello-b")

	for i, ch := range []<-chan any{subA1, subA2} {
		select {
		case msg := <-ch:
			if msg != "hello-a" {
				t.Fatalf("subA%d expected hello-a, got %v", i+1, msg)
			}
		case <-time.After(100 * time.Millisecond):
			t.Fatalf("subA%d timed out waiting for message", i+1)
		}
	}

	select {
	case msg := <-subB:
		if msg != "hello-b" {
			t.Fatalf("subB expected hello-b, got %v", msg)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatalf("subB timed out waiting for message")
	}

	// Ensure topic.a subscribers did not receive topic.b's message.
	select {
	case extra := <-subA1:
		t.Fatalf("subA1 received unexpected message: %v", extra)
	default:
	}
}

func TestBus_NonBlockingSlowSubscriber(t *testing.T) {
	b := events.NewBus(2)
	defer b.Close()

	slow := b.Subscribe("hot")
	fast := b.Subscribe("hot")

	// Publish 10 messages without draining `slow` (buffer=2).
	// Publish must never block.
	done := make(chan struct{})
	go func() {
		for i := 0; i < 10; i++ {
			b.Publish("hot", i)
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Fatalf("Publish blocked on slow subscriber")
	}

	// Slow subscriber should have at most bufferSize (2) items.
	if len(slow) != 2 {
		t.Fatalf("expected slow channel to have 2 buffered items, got %d", len(slow))
	}
	// Fast subscriber can still drain its buffered items.
	if len(fast) != 2 {
		t.Fatalf("expected fast channel to have 2 buffered items, got %d", len(fast))
	}
}

func TestBus_CloseIdempotentAndPostCloseSafe(t *testing.T) {
	b := events.NewBus(4)
	ch := b.Subscribe("t")

	b.Close()
	// Idempotent second Close() must not panic.
	b.Close()

	// Channel must be closed.
	if _, ok := <-ch; ok {
		t.Fatalf("expected subscriber channel to be closed")
	}

	// Publish after Close() must not panic.
	b.Publish("t", "after-close")

	// Subscribe after Close() returns an already-closed channel.
	ch2 := b.Subscribe("t")
	if _, ok := <-ch2; ok {
		t.Fatalf("expected post-close Subscribe channel to be closed")
	}
}

func TestBus_ConcurrentPublishSubscribeClose(t *testing.T) {
	b := events.NewBus(16)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ch := b.Subscribe("concurrent")
			for range ch {
			}
		}()
	}

	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				b.Publish("concurrent", id*100+j)
			}
		}(i)
	}

	time.Sleep(10 * time.Millisecond)
	b.Close()
	wg.Wait()
}
