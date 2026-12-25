package carrier

import (
	"encoding/json"
	"sync"
	"sync/atomic"

	"github.com/mudler/LocalAI/core/services/messaging"
)

// BusLocal is the bus of a deployment with one frontend: the broadcasts stay in
// the process.
const BusLocal = "local"

// localBusQueue is how many broadcasts wait for one subscriber before the bus
// drops for it. Delivery is at-most-once on every bus, and a subscriber that
// stopped reading must not hold the memory of the process.
const localBusQueue = 1024

// LocalBus is a broadcast bus inside one process. A single frontend that
// accepts workers has no other frontend to tell, so it needs no LISTEN
// connection and no NATS server: a broadcast reaches the subscribers of this
// process and nobody else.
//
// It keeps the rules of every bus (see messagingtest): the broadcast roots and
// the single-token wildcard only, the shared bound on a payload, and
// at-most-once delivery. Publish never runs a handler. Each subscription has
// its own goroutine and its own queue, so its broadcasts arrive in the order
// they were published, a slow subscriber delays no other, and a handler that
// publishes does not deadlock.
type LocalBus struct {
	mu      sync.RWMutex
	subs    map[uint64]*localSub
	nextID  uint64
	closed  bool
	dropped atomic.Uint64
}

type localSub struct {
	subject string
	queue   chan []byte
	done    chan struct{}
	once    sync.Once
}

func (s *localSub) stop() { s.once.Do(func() { close(s.done) }) }

// NewLocalBus returns a bus with no subscriber.
func NewLocalBus() *LocalBus {
	return &LocalBus{subs: map[uint64]*localSub{}}
}

// Bus returns the bus as the floor of the broadcaster holder.
func (b *LocalBus) Bus() *Bus {
	return &Bus{Name: BusLocal, Broadcaster: b, Close: b.Close}
}

// Publish hands the broadcast to every subscription whose subject matches. A
// subscription whose queue is full loses it, and Dropped counts that.
func (b *LocalBus) Publish(subject string, data any) error {
	if err := messaging.ValidateBroadcastSubject(subject); err != nil {
		return err
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if err := messaging.CheckBroadcastSize(subject, len(payload)); err != nil {
		return err
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return nil
	}
	for _, s := range b.subs {
		if !messaging.SubjectMatches(s.subject, subject) {
			continue
		}
		select {
		case s.queue <- payload:
		default:
			b.dropped.Add(1)
		}
	}
	return nil
}

// Subscribe delivers the broadcasts on subject to handler until Unsubscribe.
func (b *LocalBus) Subscribe(subject string, handler func([]byte)) (messaging.Subscription, error) {
	if err := messaging.ValidateBroadcastSubject(subject); err != nil {
		return nil, err
	}
	s := &localSub{subject: subject, queue: make(chan []byte, localBusQueue), done: make(chan struct{})}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		// A closed bus carries nothing; the subscription is valid and silent.
		return localSubscription{bus: b, sub: s}, nil
	}
	b.nextID++
	id := b.nextID
	b.subs[id] = s
	b.mu.Unlock()
	go func() {
		for {
			select {
			case <-s.done:
				return
			case payload := <-s.queue:
				// A broadcast that was queued before Unsubscribe is not
				// delivered after it.
				select {
				case <-s.done:
					return
				default:
				}
				handler(payload)
			}
		}
	}()
	return localSubscription{bus: b, sub: s, id: id}, nil
}

// Dropped reports how many broadcasts a subscriber of this bus lost because its
// queue was full.
func (b *LocalBus) Dropped() uint64 { return b.dropped.Load() }

// Close ends every subscription. A publish after it is accepted and reaches
// nobody.
func (b *LocalBus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	for id, s := range b.subs {
		s.stop()
		delete(b.subs, id)
	}
}

type localSubscription struct {
	bus *LocalBus
	sub *localSub
	id  uint64
}

func (s localSubscription) Unsubscribe() error {
	s.bus.mu.Lock()
	delete(s.bus.subs, s.id)
	s.bus.mu.Unlock()
	s.sub.stop()
	return nil
}
