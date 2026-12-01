package nodes

import (
	"context"
	"errors"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/workerctl"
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
	d := loadDeadlineFrom(ctx)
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

	It("gives staging the rest of the starting budget until the first progress", func() {
		// A worker that hashes a large staged file before it answers the first
		// HEAD reports no progress for minutes. Until the first progress,
		// staging keeps what is left of the starting budget, as it did before
		// staging had a phase of its own.
		ctx, cancel := newCtx(30*time.Minute, 5*time.Minute, 24*time.Hour)
		defer cancel()
		d := deadlineOf(ctx)

		clock.Advance(2 * time.Minute)
		d.EnterPhase(LoadJobStateStaging, 0)
		_, _, budget := d.Phase()
		Expect(budget).To(Equal(28*time.Minute), "the rest of the starting budget")
		clock.Advance(20 * time.Minute)
		Expect(ctx.Err()).ToNot(HaveOccurred(), "silence before the first progress is not a stall")

		// Once bytes move, the stall window applies again.
		d.Observe()
		clock.Advance(4 * time.Minute)
		Expect(ctx.Err()).ToNot(HaveOccurred())
		clock.Advance(2 * time.Minute)
		Expect(ctx.Err()).To(MatchError(context.DeadlineExceeded))

		var pe *LoadPhaseTimeoutError
		Expect(errors.As(context.Cause(ctx), &pe)).To(BeTrue())
		Expect(pe.Phase).To(Equal(LoadJobStateStaging))
		Expect(pe.Progressed).To(BeTrue())
		Expect(pe.Budget).To(Equal(5 * time.Minute))
	})

	It("gives staging at least the stall window when little of the starting budget is left", func() {
		ctx, cancel := newCtx(30*time.Minute, 5*time.Minute, 24*time.Hour)
		defer cancel()
		d := deadlineOf(ctx)

		clock.Advance(28 * time.Minute)
		d.EnterPhase(LoadJobStateStaging, 0)
		clock.Advance(4 * time.Minute)
		Expect(ctx.Err()).ToNot(HaveOccurred())
		clock.Advance(2 * time.Minute)
		Expect(ctx.Err()).To(MatchError(context.DeadlineExceeded))

		var pe *LoadPhaseTimeoutError
		Expect(errors.As(context.Cause(ctx), &pe)).To(BeTrue())
		Expect(pe.Progressed).To(BeFalse())
		Expect(pe.Budget).To(Equal(5 * time.Minute))
	})

	It("reports the budget of the phase when progress did not move the expiry", func() {
		// Progress early in the pending phase does not push the expiry past
		// the phase budget, so the budget that ran out is the phase budget,
		// not the stall window.
		ctx, cancel := newCtx(30*time.Minute, 5*time.Minute, 24*time.Hour)
		defer cancel()
		d := deadlineOf(ctx)

		d.Observe()
		clock.Advance(31 * time.Minute)
		Expect(ctx.Err()).To(MatchError(context.DeadlineExceeded))

		var pe *LoadPhaseTimeoutError
		Expect(errors.As(context.Cause(ctx), &pe)).To(BeTrue())
		Expect(pe.Phase).To(Equal(LoadJobStatePending))
		Expect(pe.Budget).To(Equal(30 * time.Minute))
		Expect(pe.Progressed).To(BeFalse())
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

var _ = Describe("backend load progress on the loading phase", func() {
	var (
		clock    *fakeLoadClock
		ctx      context.Context
		cancel   context.CancelFunc
		d        *loadDeadline
		reporter *loadPhaseReporter
	)

	BeforeEach(func() {
		clock = newFakeLoadClock()
		ctx, cancel = newLoadDeadlineContextWithClock(context.Background(), time.Hour, time.Minute, 24*time.Hour, clock)
		DeferCleanup(func() { cancel() })
		reporter = newLoadPhaseReporter()
		ctx = withLoadPhaseReporter(ctx, reporter)
		d = deadlineOf(ctx)
		enterLoadPhase(ctx, LoadJobStateLoading, nil, 0, 5*time.Minute)
	})

	report := func(v float64) {
		reporter.workerProgress(workerctl.OperationProgress{LoadProgress: &v})
	}

	It("takes a first report of 0% as the baseline, not as an advance", func() {
		clock.Advance(4 * time.Minute)
		report(0)
		Expect(reporter.loadPercent()).ToNot(BeNil(), "0% is still shown")
		clock.Advance(2 * time.Minute)
		Expect(ctx.Err()).To(MatchError(context.DeadlineExceeded), "0% is not progress")
	})

	It("counts a first report above 0% as an advance", func() {
		clock.Advance(4 * time.Minute)
		report(0.1)
		clock.Advance(2 * time.Minute)
		Expect(ctx.Err()).ToNot(HaveOccurred())
		Expect(d).ToNot(BeNil())
	})

	It("counts an increase over the baseline as an advance", func() {
		clock.Advance(time.Minute)
		report(0)
		clock.Advance(3 * time.Minute)
		report(0.2)
		clock.Advance(4 * time.Minute)
		Expect(ctx.Err()).ToNot(HaveOccurred())
	})
})
