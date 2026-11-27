package nodes

import (
	"context"
	"errors"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fakeLoadClock drives a loadDeadline without sleeping. Timers fire
// synchronously inside Advance, in deadline order.
type fakeLoadClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeLoadTimer
}

type fakeLoadTimer struct {
	c      *fakeLoadClock
	at     time.Time
	f      func()
	active bool
}

func newFakeLoadClock() *fakeLoadClock {
	return &fakeLoadClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *fakeLoadClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeLoadClock) AfterFunc(d time.Duration, f func()) loadTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeLoadTimer{c: c, at: c.now.Add(d), f: f, active: true}
	c.timers = append(c.timers, t)
	return t
}

func (t *fakeLoadTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	was := t.active
	t.active = false
	return was
}

func (t *fakeLoadTimer) Reset(d time.Duration) bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	was := t.active
	t.at = t.c.now.Add(d)
	t.active = true
	return was
}

// Advance moves the clock forward by d, firing every timer that falls due on
// the way. A timer callback may re-arm a timer; it fires again if it is still
// due.
func (c *fakeLoadClock) Advance(d time.Duration) {
	c.mu.Lock()
	end := c.now.Add(d)
	c.mu.Unlock()
	for {
		c.mu.Lock()
		var next *fakeLoadTimer
		for _, t := range c.timers {
			if t.active && !t.at.After(end) && (next == nil || t.at.Before(next.at)) {
				next = t
			}
		}
		if next == nil {
			c.now = end
			c.mu.Unlock()
			return
		}
		c.now = next.at
		next.active = false
		f := next.f
		c.mu.Unlock()
		f()
	}
}

func deadlineOf(ctx context.Context) *loadDeadline {
	d, _ := ctx.Value(loadDeadlineKey{}).(*loadDeadline)
	Expect(d).ToNot(BeNil())
	return d
}

var _ = Describe("phase-based cold-load deadline", func() {
	var clock *fakeLoadClock

	BeforeEach(func() {
		clock = newFakeLoadClock()
	})

	newCtx := func(base, stall, abs time.Duration) (context.Context, context.CancelFunc) {
		return newLoadDeadlineContextWithClock(context.Background(), base, stall, abs, clock)
	}

	It("restarts the clock on every phase transition", func() {
		ctx, cancel := newCtx(10*time.Minute, time.Minute, 24*time.Hour)
		defer cancel()
		d := deadlineOf(ctx)

		clock.Advance(9 * time.Minute)
		d.EnterPhase(LoadJobStateInstalling, 10*time.Minute)
		clock.Advance(9 * time.Minute)
		Expect(ctx.Err()).ToNot(HaveOccurred(), "the install phase has its own budget")

		d.EnterPhase(LoadJobStateLoading, 10*time.Minute)
		clock.Advance(9 * time.Minute)
		Expect(ctx.Err()).ToNot(HaveOccurred(), "the load phase has its own budget")
		clock.Advance(2 * time.Minute)
		Expect(ctx.Err()).To(MatchError(context.DeadlineExceeded))
	})

	It("can shorten the remaining time: a phase budget is not a floor of the previous one", func() {
		ctx, cancel := newCtx(time.Hour, time.Minute, 24*time.Hour)
		defer cancel()
		d := deadlineOf(ctx)

		d.EnterPhase(LoadJobStateLoading, 2*time.Minute)
		clock.Advance(3 * time.Minute)
		Expect(ctx.Err()).To(MatchError(context.DeadlineExceeded))
	})

	It("names the phase and its budget in the cancellation cause", func() {
		ctx, cancel := newCtx(time.Hour, time.Minute, 24*time.Hour)
		defer cancel()
		d := deadlineOf(ctx)

		d.EnterPhase(LoadJobStateLoading, 5*time.Minute)
		clock.Advance(6 * time.Minute)

		var pe *LoadPhaseTimeoutError
		Expect(errors.As(context.Cause(ctx), &pe)).To(BeTrue())
		Expect(pe.Phase).To(Equal(LoadJobStateLoading))
		Expect(pe.Budget).To(Equal(5 * time.Minute))
		Expect(pe.Error()).To(ContainSubstring("loading"))
		Expect(pe.Error()).To(ContainSubstring("5m0s"))
	})

	It("extends the load phase while progress advances, by the phase budget", func() {
		ctx, cancel := newCtx(time.Hour, time.Minute, 24*time.Hour)
		defer cancel()
		d := deadlineOf(ctx)

		d.EnterPhase(LoadJobStateLoading, 5*time.Minute)
		for range 6 {
			clock.Advance(4 * time.Minute)
			d.Observe()
		}
		Expect(ctx.Err()).ToNot(HaveOccurred(), "24 minutes of steady progress outlive a 5 minute budget")

		// Progress stops (the incident: weights read, then a thread spins).
		clock.Advance(4 * time.Minute)
		Expect(ctx.Err()).ToNot(HaveOccurred())
		clock.Advance(2 * time.Minute)
		Expect(ctx.Err()).To(MatchError(context.DeadlineExceeded))

		var pe *LoadPhaseTimeoutError
		Expect(errors.As(context.Cause(ctx), &pe)).To(BeTrue())
		Expect(pe.Phase).To(Equal(LoadJobStateLoading))
		Expect(pe.Progressed).To(BeTrue())
	})

	It("keeps the staging stall window when the phase gives no budget of its own", func() {
		ctx, cancel := newCtx(time.Hour, time.Minute, 24*time.Hour)
		defer cancel()
		d := deadlineOf(ctx)

		d.EnterPhase(LoadJobStateStaging, 0)
		clock.Advance(50 * time.Second)
		d.Observe()
		clock.Advance(50 * time.Second)
		Expect(ctx.Err()).ToNot(HaveOccurred())
		clock.Advance(20 * time.Second)
		Expect(ctx.Err()).To(MatchError(context.DeadlineExceeded))
	})

	It("never lets progress or a phase budget pass the absolute cap", func() {
		ctx, cancel := newCtx(time.Hour, time.Minute, 3*time.Hour)
		defer cancel()
		d := deadlineOf(ctx)

		d.EnterPhase(LoadJobStateLoading, 10*time.Hour)
		for range 20 {
			clock.Advance(10 * time.Minute)
			d.Observe()
		}
		Expect(ctx.Err()).To(MatchError(context.DeadlineExceeded))

		var pe *LoadPhaseTimeoutError
		Expect(errors.As(context.Cause(ctx), &pe)).To(BeTrue())
		Expect(pe.AbsoluteCap).To(BeTrue())
		Expect(pe.Error()).To(ContainSubstring("3h0m0s"))
	})

	It("reports the phase, when it started and its budget", func() {
		ctx, cancel := newCtx(time.Hour, time.Minute, 24*time.Hour)
		defer cancel()
		d := deadlineOf(ctx)

		phase, started, budget := d.Phase()
		Expect(phase).To(Equal(LoadJobStatePending))
		Expect(budget).To(Equal(time.Hour))
		Expect(started).To(Equal(clock.Now()))

		clock.Advance(time.Minute)
		d.EnterPhase(LoadJobStateLoading, 7*time.Minute)
		phase, started, budget = d.Phase()
		Expect(phase).To(Equal(LoadJobStateLoading))
		Expect(budget).To(Equal(7 * time.Minute))
		Expect(started).To(Equal(clock.Now()))
	})

	It("ignores phase changes after the deadline stopped", func() {
		ctx, cancel := newCtx(time.Minute, time.Minute, 24*time.Hour)
		d := deadlineOf(ctx)
		cancel()
		d.EnterPhase(LoadJobStateLoading, time.Hour)
		clock.Advance(2 * time.Hour)
		Expect(ctx.Err()).To(MatchError(context.Canceled))
	})
})
