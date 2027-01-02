package p2psharing

import "sync"

// EventKind is what a revocation event says ended.
type EventKind string

// The events of the revocation bus.
const (
	// EventShare: one share ended or changed its audience, access or state.
	EventShare EventKind = "share"
	// EventPeer: one peer is no longer paired, or was revoked.
	EventPeer EventKind = "peer"
	// EventAudience: a sharing group, or the devices of a person, changed.
	// Every open call is checked again.
	EventAudience EventKind = "audience"
)

// Event is one thing that may end open calls.
type Event struct {
	Kind  EventKind
	Share string // EventShare
	Peer  string // EventPeer
}

// Bus delivers revocation events to every subscriber, in order, in the
// caller's goroutine. Subscribers must not block.
type Bus struct {
	mu   sync.Mutex
	subs map[int]func(Event)
	next int
}

// Subscribe registers fn and returns the function that removes it.
func (b *Bus) Subscribe(fn func(Event)) func() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.subs == nil {
		b.subs = map[int]func(Event){}
	}
	id := b.next
	b.next++
	b.subs[id] = fn
	return func() {
		b.mu.Lock()
		delete(b.subs, id)
		b.mu.Unlock()
	}
}

// Publish tells every subscriber.
func (b *Bus) Publish(e Event) {
	b.mu.Lock()
	fns := make([]func(Event), 0, len(b.subs))
	for _, fn := range b.subs {
		fns = append(fns, fn)
	}
	b.mu.Unlock()
	for _, fn := range fns {
		fn(e)
	}
}
