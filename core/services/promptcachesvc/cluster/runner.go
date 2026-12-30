package cluster

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/xlog"
)

const (
	// confirmWait is how long the switch waits for the other frontends to say
	// which store they use.
	confirmWait = 5 * time.Second
	confirmPoll = 100 * time.Millisecond
	// checkTimeout bounds one look at the object store.
	checkTimeout = 30 * time.Second
	// checkRetry is the wait after a check of the store that failed.
	checkRetry = 30 * time.Second
)

// Runner runs the background work of the store on one frontend: it records
// which store this frontend uses, and sweeps.
//
// While the cluster copy is off it writes nothing, with two exceptions: what
// an earlier use left in the store still expires, and a frontend that is asked
// to turn the switch on makes every frontend record its store once, because
// that record is the only proof that they share one.
//
// Multi-frontend: each frontend checks its own store, and the sweep takes an
// advisory lock.
type Runner struct {
	Service  *Service
	Bus      messaging.Broadcaster
	Interval time.Duration

	kick   chan struct{}
	stored atomic.Int64 // bytes in the store at the last look, or -1
}

// NewRunner returns the runner of s. Call Start once.
func NewRunner(s *Service, bus messaging.Broadcaster, interval time.Duration) *Runner {
	r := &Runner{Service: s, Bus: bus, Interval: interval, kick: make(chan struct{}, 1)}
	r.stored.Store(-1)
	return r
}

// Start serves the checks other frontends ask for and runs the loop until ctx
// ends.
func (r *Runner) Start(ctx context.Context) error {
	sub, err := messaging.SubscribeJSON(r.Bus, messaging.SubjectPromptCacheStoreCheck, func(messaging.CacheInvalidateEvent) {
		// The bus delivers in order; the store may be slow.
		go func() { _ = r.check(ctx) }()
	})
	if err != nil {
		return fmt.Errorf("listening for checks of the central prompt cache store: %w", err)
	}
	go func() {
		defer func() { _ = sub.Unsubscribe() }()
		for {
			t := time.NewTimer(r.pass(ctx))
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			case <-r.kick:
				t.Stop()
			}
		}
	}()
	return nil
}

// Kick asks for a pass now, after a change of the settings.
func (r *Runner) Kick() {
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

// StoredBytes is the size of the store at the last pass, and false while the
// cluster copy is off or before the first pass.
func (r *Runner) StoredBytes() (int64, bool) {
	n := r.stored.Load()
	return n, n >= 0
}

// pass does the periodic work and returns the wait before the next one.
func (r *Runner) pass(ctx context.Context) time.Duration {
	next := r.Interval
	on := r.Service.enabled()
	if on {
		if err := r.check(ctx); err != nil {
			next = min(next, checkRetry)
		}
	} else if empty, err := r.Service.Empty(ctx); err != nil || empty {
		r.stored.Store(-1)
		return next
	}
	if err := r.Service.Sweep(ctx); err != nil && ctx.Err() == nil {
		xlog.Warn("The sweep of the central prompt cache store failed", "error", err)
	}
	n := int64(-1)
	if on {
		if used, err := r.Service.readyBytes(ctx); err == nil {
			n = used
		}
	}
	r.stored.Store(n)
	return next
}

func (r *Runner) check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	err := r.Service.CheckStore(ctx)
	if err != nil {
		xlog.Warn("Could not check the central prompt cache store", "error", err)
	}
	return err
}

// ConfirmCommonStore asks every live frontend which store it uses, and reports
// whether all of them answered with the same one in time.
func (r *Runner) ConfirmCommonStore(ctx context.Context) bool {
	if err := r.Bus.Publish(messaging.SubjectPromptCacheStoreCheck, messaging.CacheInvalidateEvent{}); err != nil {
		xlog.Warn("Could not ask the other frontends for their prompt cache store", "error", err)
	}
	// Not through the bus alone: this frontend must answer also when its own
	// broadcast does not come back.
	if err := r.check(ctx); err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, confirmWait)
	defer cancel()
	t := time.NewTicker(confirmPoll)
	defer t.Stop()
	for {
		if r.Service.CommonStore(ctx) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
		}
	}
}
