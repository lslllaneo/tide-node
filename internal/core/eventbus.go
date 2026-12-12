package core

import (
	"sync"
	"sync/atomic"

	"tide-node/internal/providers"
)

type EventType string

const (
	EventStateChanged    EventType = "state_changed"
	EventGPUUpdated      EventType = "gpu_updated"
	EventProviderUpdated EventType = "provider_updated"
	EventProgress        EventType = "progress"
	EventLog             EventType = "log"
	EventConfigChanged   EventType = "config_changed"
	EventNotify          EventType = "notify"
	EventDownloadQueue   EventType = "download_queue"
)

type Event struct {
	Type     EventType
	State    NodeState
	Reason   string
	Title    string
	GPU      *GPUSnapshot
	Provider string
	Progress *providers.Progress
	Log      *LogEntry
}

// EventBus distributes Core state updates to UI windows or observers without blocking producers.
type EventBus struct {
	mu     sync.RWMutex
	nextID atomic.Uint64
	subs   map[uint64]func(Event)
}

func NewEventBus() *EventBus {
	return &EventBus{
		subs: make(map[uint64]func(Event)),
	}
}

// Subscribe registers a callback and returns an unsubscribe function.
func (b *EventBus) Subscribe(fn func(Event)) func() {
	id := b.nextID.Add(1)
	b.mu.Lock()
	b.subs[id] = fn
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.subs, id)
		b.mu.Unlock()
	}
}

// Publish dispatches an event to all active subscribers.
func (b *EventBus) Publish(ev Event) {
	b.mu.RLock()
	if len(b.subs) == 0 {
		b.mu.RUnlock()
		return
	}
	fns := make([]func(Event), 0, len(b.subs))
	for _, fn := range b.subs {
		fns = append(fns, fn)
	}
	b.mu.RUnlock()

	for _, fn := range fns {
		fn(ev)
	}
}

func (b *EventBus) SubscriberCount() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs)
}
