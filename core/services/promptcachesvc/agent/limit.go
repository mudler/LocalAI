package agent

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// relayedMbps caps the transfers over a relayed P2P path: the relay carries
// the traffic of others too.
const relayedMbps = 20

// stallAfter ends a transfer that moved no byte for this long. A peer that is
// gone without closing the connection would else hold it forever.
const stallAfter = 2 * time.Minute

var errStalled = errors.New("the transfer stalled")

// clock is replaced in tests.
type clock struct {
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
}

func realSleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// limiter spaces the bytes of one direction to a rate.
type limiter struct {
	clock clock
	mu    sync.Mutex
	next  time.Time // when the bytes let through so far are paid for
}

func (l *limiter) wait(ctx context.Context, n, mbps int) error {
	if mbps <= 0 || n <= 0 {
		return ctx.Err()
	}
	l.mu.Lock()
	now := l.clock.now()
	if l.next.Before(now) {
		l.next = now
	}
	l.next = l.next.Add(time.Duration(float64(n) * 8 * 1000 / float64(mbps))) // ns: bits / (mbps * 1e6) * 1e9
	d := l.next.Sub(now)
	l.mu.Unlock()
	return l.clock.sleep(ctx, d)
}

// transferReader passes r on at the rate of mbps, read again for each chunk so
// a changed setting applies to a transfer that runs.
type transferReader struct {
	ctx   context.Context
	r     io.Reader
	lim   *limiter
	mbps  func() int
	moved func(n int)
	done  atomic.Int64
}

const limitedChunk = 64 << 10

func (t *transferReader) Read(p []byte) (int, error) {
	if err := context.Cause(t.ctx); err != nil {
		return 0, err
	}
	rate := 0
	if t.mbps != nil {
		rate = t.mbps()
	}
	if rate > 0 && len(p) > limitedChunk {
		p = p[:limitedChunk]
	}
	n, err := t.r.Read(p)
	if n > 0 {
		t.done.Add(int64(n))
		if t.moved != nil {
			t.moved(n)
		}
		if t.lim != nil {
			if werr := t.lim.wait(t.ctx, n, rate); werr != nil {
				return n, context.Cause(t.ctx)
			}
		}
	}
	return n, err
}

// guardStall gives a context that ends with errStalled when touch is not
// called for stallAfter.
func guardStall(ctx context.Context) (guarded context.Context, touch func(), stop func()) {
	guarded, cancel := context.WithCancelCause(ctx)
	t := time.AfterFunc(stallAfter, func() { cancel(errStalled) })
	return guarded, func() { t.Reset(stallAfter) }, func() {
		t.Stop()
		cancel(context.Canceled)
	}
}
