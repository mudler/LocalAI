package nodes

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mudler/xlog"
)

// The cold-load hold has to satisfy two requirements that a single wall-clock
// timeout cannot express at once:
//
//  1. A legitimately huge checkpoint must be allowed to finish. Staging time is
//     bytes/bandwidth, not a constant: a 70 GB model at 26 MB/s needs ~45m and a
//     600 GB checkpoint needs hours. Any fixed ceiling is therefore a model-size
//     cliff — raise it and the cliff simply moves to the next larger model.
//  2. A worker that died mid-transfer must still release the per-model advisory
//     lock promptly, or it pins every other replica's request for that model.
//
// The discriminator between the two is progress: bytes moving means healthy,
// silence means wedged. So the hold is a deadline that is *pushed forward* every
// time the transfer reports bytes, rather than a countdown from when the load
// began. Duration then scales with the work instead of with the clock.

const (
	// stagingStallWindow is how long the transfer may report zero bytes before
	// the load is declared wedged. It replaces the old fixed
	// modelLoadStagingMargin: the same 5 minutes, but rolling rather than
	// one-shot, so it bounds silence instead of bounding total transfer size.
	//
	// 5m is well beyond any legitimate gap in a healthy stream (the receiving
	// worker fsyncing a multi-GB shard, a transient LAN blip inside the
	// resumable-upload retry loop, a GC pause) while still releasing the
	// advisory lock quickly enough that a dead worker is not felt as an outage.
	stagingStallWindow = 5 * time.Minute

	// modelLoadAbsoluteMax bounds the hold even while progress keeps arriving,
	// so a degenerate peer that trickles a few bytes per stall window forever
	// cannot pin the advisory lock for all time. It is deliberately far above
	// any legitimate transfer: 600 GB at the 26 MB/s measured in production is
	// ~6.5h, and at a pessimistic 10 MB/s ~17h, so 24h leaves real headroom
	// while still guaranteeing the lock is eventually released.
	modelLoadAbsoluteMax = 24 * time.Hour

	// loadProgressQuantumDivisor coarsens progress observation. The byte-level
	// callback fires on every read of the upload body (~32 KB), which is far too
	// often to touch a timer; extending at most once per stall/20 keeps the hot
	// path cheap while costing at most 5% of the stall window in precision.
	loadProgressQuantumDivisor = 20

	// loadProgressQuantumMax caps the coarsening so a long stall window doesn't
	// make progress observation itself laggy.
	loadProgressQuantumMax = time.Second
)

// errLoadDeadlineExpired is the cancellation cause recorded when the cold-load
// hold expires, so loadDeadlineContext can report context.DeadlineExceeded and
// stay distinguishable from a caller-driven cancel. Every expiry wraps it in a
// LoadPhaseTimeoutError that names the phase.
var errLoadDeadlineExpired = errors.New("cold-load deadline expired")

// LoadPhaseTimeoutError is the cancellation cause of a cold load whose current
// phase ran out of budget. A bare "context deadline exceeded" does not say
// which of the phases of a load stopped moving, and that is the first thing an
// operator needs to know: a wedged install, a dead transfer and a backend that
// spins inside LoadModel have different fixes.
type LoadPhaseTimeoutError struct {
	// Phase is the load job state that was running (pending, installing,
	// staging, loading).
	Phase string
	// Budget is how long the phase may go without progress.
	Budget time.Duration
	// Progressed is true when the phase reported progress before it stopped.
	Progressed bool
	// AbsoluteCap is true when the absolute cap ended the load, not the phase
	// budget.
	AbsoluteCap bool
}

func (e *LoadPhaseTimeoutError) Error() string {
	if e.AbsoluteCap {
		return fmt.Sprintf("the cold load reached its absolute cap of %s in the %s phase", e.Budget, e.Phase)
	}
	if e.Progressed {
		return fmt.Sprintf("the %s phase made no progress for its budget of %s", e.Phase, e.Budget)
	}
	return fmt.Sprintf("the %s phase did not finish within its budget of %s", e.Phase, e.Budget)
}

// Unwrap keeps errors.Is(err, errLoadDeadlineExpired) true, which is how
// loadDeadlineContext.Err tells an expiry from a cancel.
func (e *LoadPhaseTimeoutError) Unwrap() error { return errLoadDeadlineExpired }

// loadTimer and loadClock let the tests drive the deadline without sleeping.
type loadTimer interface {
	Stop() bool
	Reset(d time.Duration) bool
}

type loadClock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func()) loadTimer
}

type realLoadClock struct{}

func (realLoadClock) Now() time.Time { return time.Now() }

func (realLoadClock) AfterFunc(d time.Duration, f func()) loadTimer { return time.AfterFunc(d, f) }

// loadDeadline is the mutable expiry behind a loadDeadlineContext.
//
// A cold load runs in phases (see the LoadJobState constants), and each phase
// has its own budget: the clock restarts on every transition (EnterPhase).
// Inside a phase, Observe() pushes the expiry forward by the phase's progress
// window, so a phase that reports progress (staging bytes, the load progress of
// a backend that reports it) runs as long as it moves. The absolute cap and the
// parent context still bound it.
type loadDeadline struct {
	mu          sync.Mutex
	clock       loadClock
	timer       loadTimer
	stall       time.Duration
	quantum     time.Duration
	expiry      time.Time
	hardExpiry  time.Time
	absoluteMax time.Duration
	lastObserve time.Time
	extensions  int
	stopped     bool
	cancel      context.CancelCauseFunc

	// stagingStall is the configured stall window. A phase that gives no
	// budget of its own (staging) uses it.
	stagingStall time.Duration
	phase        string
	phaseBudget  time.Duration
	phaseStarted time.Time
	// startExpiry is when the starting budget of the hold runs out. Staging
	// keeps it until its first progress (see EnterPhase).
	startExpiry time.Time
	// untilFirstProgress is set while a staging phase waits for its first
	// progress under the rest of the starting budget. The first Observe
	// replaces that budget with the stall window.
	untilFirstProgress bool
}

// loadDeadlineKey retrieves the active loadDeadline from a context chain.
type loadDeadlineKey struct{}

// loadDeadlineContext is a context whose expiry moves forward while the work it
// covers reports progress.
//
// It reports context.DeadlineExceeded (not context.Canceled) on expiry, because
// downstream code — notably the resumable upload loop in file_stager_http.go —
// branches on that distinction to tell "we ran out of budget" apart from "the
// caller gave up", and the two lead to different retry decisions.
type loadDeadlineContext struct {
	context.Context
	d *loadDeadline
}

// Deadline reports the ABSOLUTE cap rather than the current rolling expiry.
// Children derive their own budgets from the parent deadline (a gRPC
// context.WithTimeout takes the earlier of the two), and the rolling expiry is
// a floor that moves, not a promise that the work stops then. Reporting the
// rolling value would let a child silently inherit a few seconds of budget.
func (c *loadDeadlineContext) Deadline() (time.Time, bool) {
	c.d.mu.Lock()
	defer c.d.mu.Unlock()
	return c.d.hardExpiry, true
}

func (c *loadDeadlineContext) Err() error {
	err := c.Context.Err()
	if err == nil {
		return nil
	}
	if errors.Is(context.Cause(c.Context), errLoadDeadlineExpired) {
		return context.DeadlineExceeded
	}
	return err
}

func (c *loadDeadlineContext) Value(key any) any {
	if _, ok := key.(loadDeadlineKey); ok {
		return c.d
	}
	return c.Context.Value(key)
}

// newLoadDeadlineContext builds a cold-load hold context. base is the initial
// budget granted before any progress is seen (it covers the steps that report
// none: node selection, backend install, the remote LoadModel). stall is how
// long zero progress is tolerated once the transfer has started, and absoluteMax
// bounds the whole hold regardless of progress.
//
// Non-positive base/stall/absoluteMax fall back to their package defaults, and
// stall is clamped to base so a caller with a deliberately tight ceiling (tests,
// or an operator who wants fast failure) doesn't get a stall window wider than
// the ceiling it was derived from.
func newLoadDeadlineContext(parent context.Context, base, stall, absoluteMax time.Duration) (context.Context, context.CancelFunc) {
	return newLoadDeadlineContextWithClock(parent, base, stall, absoluteMax, realLoadClock{})
}

func newLoadDeadlineContextWithClock(parent context.Context, base, stall, absoluteMax time.Duration, clock loadClock) (context.Context, context.CancelFunc) {
	if base <= 0 {
		base = minModelLoadCeiling
	}
	if stall <= 0 {
		stall = stagingStallWindow
	}
	if stall > base {
		stall = base
	}
	if absoluteMax <= 0 {
		absoluteMax = modelLoadAbsoluteMax
	}
	if absoluteMax < base {
		absoluteMax = base
	}

	ctx, cancel := context.WithCancelCause(parent)
	now := clock.Now()

	d := &loadDeadline{
		clock:        clock,
		stall:        stall,
		stagingStall: stall,
		quantum:      progressQuantum(stall),
		expiry:       now.Add(base),
		startExpiry:  now.Add(base),
		hardExpiry:   now.Add(absoluteMax),
		absoluteMax:  absoluteMax,
		cancel:       cancel,
		phase:        LoadJobStatePending,
		phaseBudget:  base,
		phaseStarted: now,
	}
	d.timer = clock.AfterFunc(base, d.fire)

	// The absolute cap is a plain one-shot: progress can never move it.
	hardTimer := clock.AfterFunc(absoluteMax, func() {
		xlog.Warn("Cold-load hold hit its absolute cap while still reporting progress; releasing the model lock",
			"cap", absoluteMax)
		d.mu.Lock()
		phase := d.phase
		d.mu.Unlock()
		d.stop()
		cancel(&LoadPhaseTimeoutError{Phase: phase, Budget: absoluteMax, AbsoluteCap: true})
	})

	stopAll := func() {
		hardTimer.Stop()
		d.stop()
		cancel(context.Canceled)
	}
	return &loadDeadlineContext{Context: ctx, d: d}, stopAll
}

// progressQuantum is how often Observe may touch the timer for a window.
func progressQuantum(window time.Duration) time.Duration {
	return min(window/loadProgressQuantumDivisor, loadProgressQuantumMax)
}

func (d *loadDeadline) fire() {
	d.mu.Lock()
	if d.stopped {
		d.mu.Unlock()
		return
	}
	// A late-arriving Observe may have pushed the expiry out after this timer
	// was already scheduled to fire; re-arm instead of cancelling.
	if remaining := d.expiry.Sub(d.clock.Now()); remaining > 0 {
		d.timer.Reset(remaining)
		d.mu.Unlock()
		return
	}
	d.stopped = true
	// Progress that moved the expiry makes the stall window the budget that
	// ran out. Progress that did not (early in a phase with a long budget)
	// leaves the phase budget as the one that ran out.
	cause := &LoadPhaseTimeoutError{Phase: d.phase, Budget: d.phaseBudget}
	if d.extensions > 0 {
		cause.Budget, cause.Progressed = d.stall, true
	}
	if !d.clock.Now().Before(d.hardExpiry) {
		// The phase expiry was clamped to the cap: say so, or the message
		// names a budget that never ran out.
		cause = &LoadPhaseTimeoutError{Phase: d.phase, Budget: d.absoluteMax, AbsoluteCap: true}
	}
	d.mu.Unlock()

	xlog.Warn("Cold load phase timed out; releasing the model", "phase", cause.Phase, "budget", cause.Budget, "progressed", cause.Progressed)
	d.cancel(cause)
}

func (d *loadDeadline) stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopped = true
	if d.timer != nil {
		d.timer.Stop()
	}
}

// Observe records that real work happened, pushing the expiry out by a full
// stall window. It never pulls the expiry in, so it cannot shorten the base
// budget, and it never pushes past the absolute cap. The one exception is the
// first progress of a staging phase that waited under the rest of the starting
// budget: from then on the stall window applies.
func (d *loadDeadline) Observe() {
	if d == nil {
		return
	}
	now := d.clock.Now()

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return
	}
	// Coarsen: the byte callback fires per read, we only need per-quantum.
	if !d.lastObserve.IsZero() && now.Sub(d.lastObserve) < d.quantum {
		return
	}
	d.lastObserve = now

	next := now.Add(d.stall)
	if next.After(d.hardExpiry) {
		next = d.hardExpiry
	}
	if d.untilFirstProgress {
		d.untilFirstProgress = false
	} else if !next.After(d.expiry) {
		return
	}
	d.expiry = next
	d.extensions++
	d.timer.Reset(next.Sub(now))
}

// EnterPhase starts a new phase of the load: the clock restarts and the phase
// gets budget, which is also how long it may go without progress once it
// reported some. A non-positive budget selects the staging stall window.
//
// Until its first progress, a phase with no budget of its own (staging) gets
// the larger of the stall window and what is left of the starting budget of
// the hold. Before the first byte moves, the worker may answer a HEAD only
// after it hashed a large staged file, which reports nothing for minutes; that
// time always counted against the starting budget, not the stall window.
//
// Unlike Observe, EnterPhase may pull the expiry in: the budget of the new
// phase replaces whatever was left of the previous one. A phase that runs for
// its whole budget in silence is wedged no matter how much budget an earlier
// phase had left. The absolute cap still bounds it.
func (d *loadDeadline) EnterPhase(phase string, budget time.Duration) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return
	}
	now := d.clock.Now()
	stall, initial := budget, budget
	d.untilFirstProgress = false
	if budget <= 0 {
		stall = d.stagingStall
		initial = max(stall, d.startExpiry.Sub(now))
		d.untilFirstProgress = initial > stall
	}
	d.phase = phase
	d.phaseBudget = initial
	d.phaseStarted = now
	d.extensions = 0
	d.stall = stall
	d.quantum = progressQuantum(stall)
	d.lastObserve = time.Time{}
	next := now.Add(initial)
	if next.After(d.hardExpiry) {
		next = d.hardExpiry
	}
	d.expiry = next
	d.timer.Reset(next.Sub(now))
}

// Phase returns the running phase, when it started and its budget.
func (d *loadDeadline) Phase() (phase string, started time.Time, budget time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.phase, d.phaseStarted, d.phaseBudget
}

// loadDeadlineFrom returns the cold-load hold attached to ctx, or nil. Observe
// and EnterPhase are no-ops on nil, so callers that only report need no check.
func loadDeadlineFrom(ctx context.Context) *loadDeadline {
	d, _ := ctx.Value(loadDeadlineKey{}).(*loadDeadline)
	return d
}

// hasLoadDeadline reports whether ctx carries a cold-load hold.
func hasLoadDeadline(ctx context.Context) bool {
	return loadDeadlineFrom(ctx) != nil
}

// loadPhaseTimeout returns the phase timeout that ended ctx, or nil.
func loadPhaseTimeout(ctx context.Context) *LoadPhaseTimeoutError {
	var pe *LoadPhaseTimeoutError
	if errors.As(context.Cause(ctx), &pe) {
		return pe
	}
	return nil
}

// observeLoadProgress pushes out the cold-load deadline attached to ctx, if any.
// Callers report byte-level movement here; a context without a load deadline
// (single-host paths, tests constructing stagers directly) is a no-op.
func observeLoadProgress(ctx context.Context) {
	loadDeadlineFrom(ctx).Observe()
}
