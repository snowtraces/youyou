// Package bus provides a small in-process fan-out bus. Events are always
// persisted by the task/scheduler services before they are published here.
package bus

import (
	"sync"

	"github.com/snowtraces/youyou/pkg/events"
)

type Bus struct {
	mu      sync.RWMutex
	nextID  int
	clients map[int]chan events.Event
}

func NewBus() *Bus {
	return &Bus{clients: make(map[int]chan events.Event)}
}

// Subscribe returns a best-effort live stream. Slow consumers drop messages
// instead of blocking execution; durable state can always be re-read.
func (b *Bus) Subscribe(buffer int) (<-chan events.Event, func()) {
	if buffer <= 0 {
		buffer = 128
	}
	ch := make(chan events.Event, buffer)
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.clients[id] = ch
	b.mu.Unlock()
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			b.mu.Lock()
			if current, ok := b.clients[id]; ok {
				delete(b.clients, id)
				close(current)
			}
			b.mu.Unlock()
		})
	}
	return ch, cancel
}

func (b *Bus) Publish(ev events.Event) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, ch := range b.clients {
		select {
		case ch <- ev:
		default:
			// A slow UI must not block the runtime; it resyncs from SQLite.
		}
	}
}
