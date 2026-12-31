package events

import "sync"

const defaultBufferSize = 256

// Bus is a thread-safe, non-blocking in-memory pub/sub event bus.
type Bus struct {
	mu         sync.RWMutex
	bufferSize int
	closed     bool
	subs       map[string][]chan any
}

// NewBus creates a new Bus with the given per-subscriber channel buffer size.
// If bufferSize <= 0, it defaults to 256.
func NewBus(bufferSize int) *Bus {
	if bufferSize <= 0 {
		bufferSize = defaultBufferSize
	}
	return &Bus{
		bufferSize: bufferSize,
		subs:       make(map[string][]chan any),
	}
}

// Subscribe creates a buffered channel of bufferSize, registers it under topic,
// and returns it. If the bus is already closed, it returns a closed channel.
func (b *Bus) Subscribe(topic string) <-chan any {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		ch := make(chan any)
		close(ch)
		return ch
	}

	ch := make(chan any, b.bufferSize)
	b.subs[topic] = append(b.subs[topic], ch)
	return ch
}

// Publish performs a non-blocking fan-out of payload to all subscribers of topic.
// Slow or unconsumed subscribers are skipped without blocking.
// It is a safe no-op if the bus is closed.
func (b *Bus) Publish(topic string, payload any) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	if b.closed {
		return
	}

	for _, ch := range b.subs[topic] {
		select {
		case ch <- payload:
		default:
		}
	}
}

// Close marks the bus as closed, closes all subscriber channels, and clears
// the subscriber map. It is idempotent and safe to call multiple times.
func (b *Bus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return
	}

	b.closed = true
	for _, chs := range b.subs {
		for _, ch := range chs {
			close(ch)
		}
	}
	b.subs = nil
}
