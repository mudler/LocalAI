package runner

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/sandbox"
)

// The defaults of the time a call may spend before its command starts. The
// wait for the lock of the sandbox (the previous command of the chat) comes
// first, with a budget of its own. Then the prepare budget, the longest, covers
// the check, and making, waking or refreshing the sandbox: a new sandbox
// copies the user's files once, which takes minutes for a large home. The
// worst case is the two together. A new sandbox that is not ready when the
// budget ends is made on in the background, within DefaultCreateBudget, and a
// later call of the chat takes it. A sync of the changed paths in a sandbox that
// runs has a short budget, because the call can go on with the files it has.
const (
	DefaultPrepareBudget = 10 * time.Minute
	DefaultLockBudget    = 2 * time.Minute
	DefaultCheckBudget   = 15 * time.Second
	DefaultRefreshBudget = time.Minute
	// DefaultFullRefreshBudget is for a refresh that must read the whole
	// view, so it is close to the budget of a new sandbox, which copies the
	// same files. It is below DefaultPrepareBudget, so that the call still has
	// time to run its command on the old files when it ends.
	DefaultFullRefreshBudget = 7 * time.Minute
	DefaultCheckWait         = time.Minute
	DefaultRefreshWait       = 5 * time.Minute
	// DefaultCreateBudget bounds the making of a sandbox, which goes on when
	// the call that started it has returned. It is well above the longest
	// prepare budget and the longest a host copies files (30 minutes), so it
	// only ends a creation that hangs.
	DefaultCreateBudget = 45 * time.Minute
)

// OutOfDateNote ends the output of a call that ran on files older than the
// user's: another change was made, and bringing the sandbox up to date took
// longer than the budget, so the command ran on what the sandbox had.
const OutOfDateNote = "[some of your files changed elsewhere and the sandbox could not be brought up to date in time, so this command ran on older copies of them; the sandbox tries again on a later call]"

// UncheckedNote ends the output of a call that ran without knowing whether the
// user's files had changed: the check took too long or failed. The files may be
// older than the user's; nothing the command saves is lost.
const UncheckedNote = "[the sandbox could not check in time whether your files changed elsewhere, so this command ran on the copies it has, which may be older; the check is made again on the next call]"

// The stages of the wait before a command, in the words a person reads after
// "it was still".
const (
	stageWaiting  = "waiting for the previous command of this chat"
	stageChecking = "checking whether your files changed"
	stageSyncing  = "syncing your files into the sandbox"
	stageStarting = "starting the sandbox"
	stageWaking   = "waking the sandbox"
	// stagePreparing is the wait for a sandbox that an earlier call started.
	stagePreparing = "preparing the sandbox"
)

// progressText is what a person sees for a stage while it runs.
var progressText = map[string]string{
	stageWaiting:  "Waiting for the previous command of this chat to finish",
	stageChecking: "Checking whether your files changed",
	stageSyncing:  "Syncing your files into the sandbox",
	stageStarting: "Starting the sandbox: copying your files and booting it",
	stageWaking:   "Waking the sandbox",

	stagePreparing: "Still preparing the sandbox: copying your files and booting it",
}

// runningText is the last thing a person sees before the output.
const runningText = "Running the command"

// PrepareError says why a call did not get as far as running its command: the
// stage it was in, how long it had been there, and what the user can do. The
// text is for the user and the model, and has no context error in it.
type PrepareError struct {
	// Stage is the words of the stage, such as "starting the sandbox".
	Stage string
	// Elapsed is how long the stage ran, Limit the budget that ended it, or
	// zero when the stage failed by itself.
	Elapsed, Limit time.Duration
	// Cause is what failed; nil when the budget ended the stage.
	Cause error
	// Preparing says that the budget ended the wait but not the work: the
	// sandbox is still being made, and a later call takes it. Elapsed then
	// counts from the start of the creation.
	Preparing bool
}

func (e *PrepareError) Error() string {
	const advice = "Files already saved are safe. You can run the command again, or carry on without the sandbox."
	if e.Preparing {
		return fmt.Sprintf("The sandbox was not ready in time: it was still %s after %s (the limit is %s). It is still being prepared in the background: run the command again in a few minutes to use it. Files already saved are safe. You can also carry on without the sandbox.",
			e.Stage, roundFor(e.Elapsed), roundFor(e.Limit))
	}
	if e.Limit > 0 {
		return fmt.Sprintf("The sandbox was not ready in time: it was still %s after %s (the limit is %s). %s",
			e.Stage, roundFor(e.Elapsed), roundFor(e.Limit), advice)
	}
	return fmt.Sprintf("The sandbox could not be prepared while %s (after %s): %v. %s", e.Stage, roundFor(e.Elapsed), e.Cause, advice)
}

func (e *PrepareError) Unwrap() error { return e.Cause }

// roundFor writes a duration for a person: whole seconds from one second on.
func roundFor(d time.Duration) string {
	if d >= time.Second {
		return d.Round(time.Second).String()
	}
	return d.Round(time.Millisecond).String()
}

type progressKey struct{}

// WithProgress returns ctx with a function that receives what the call is
// doing before its command starts, in a line for a person ("Syncing your
// files into the sandbox (12s)"). The host shows it on the step of the call.
// The function is called from several goroutines, one at a time per stage.
func WithProgress(ctx context.Context, report func(message string)) context.Context {
	return context.WithValue(ctx, progressKey{}, report)
}

// ReportProgress sends a line to the progress function of ctx, if it has one.
func ReportProgress(ctx context.Context, msg string) { reportProgress(ctx, msg) }

func reportProgress(ctx context.Context, msg string) {
	if f, ok := ctx.Value(progressKey{}).(func(string)); ok && f != nil {
		f(msg)
	}
}

// stage runs one step of the wait before a command: it is timed and logged,
// and its text and the time it has run go to the progress function of ctx. A
// step that is not quick shows on the step of the call while it runs.
func (m *Manager) stage(ctx context.Context, name, words string, attrs []any, fn func() error) error {
	text := progressText[words]
	if text == "" {
		text = words
	}
	st := sandbox.StartStage(name, func(el time.Duration) { reportProgress(ctx, fmt.Sprintf("%s (%s)", text, roundFor(el))) }, attrs...)
	err := fn()
	st.End(err)
	return err
}

// prep is the budget of the wait before a command. It ends the context of the
// wait when the budget is spent, and records the stage that was running, so
// the error can name it. It never cancels the context it was made from.
type prep struct {
	mu     sync.Mutex
	cancel context.CancelCauseFunc
	timer  *time.Timer
	budget time.Duration
	start  time.Time
	words  string
	since  time.Time
	spent  bool
}

var errPrepareBudget = errors.New("runner: the wait before the command ran out of time")

// startPrep returns a context that is cancelled with errPrepareBudget after
// budget, and the prep that tracks it. stop must be called when the wait is
// over, so the timer does not fire during the command; cancel when the call
// ends.
func startPrep(parent context.Context, budget time.Duration) (context.Context, *prep, func() bool, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	p := &prep{cancel: cancel, budget: budget, start: time.Now()}
	p.timer = time.AfterFunc(budget, func() {
		p.mu.Lock()
		p.spent = true
		p.mu.Unlock()
		cancel(errPrepareBudget)
	})
	return ctx, p, func() bool { return p.timer.Stop() }, func() { cancel(context.Canceled) }
}

// enter records the stage that starts now.
func (p *prep) enter(words string) {
	p.mu.Lock()
	p.words, p.since = words, time.Now()
	p.mu.Unlock()
}

// fail turns the error of a stage into the error of the call. An error that
// the budget caused becomes a timeout; an error of the user's own cancel is
// returned as it is.
func (p *prep) fail(ctx context.Context, err error) error {
	p.mu.Lock()
	words, since, spent := p.words, p.since, p.spent
	p.mu.Unlock()
	if words == "" {
		return err
	}
	if pe := (*PrepareError)(nil); errors.As(err, &pe) && pe.Preparing {
		return err // the budget ended the wait, and this says more
	}
	if spent && errors.Is(context.Cause(ctx), errPrepareBudget) {
		return &PrepareError{Stage: words, Elapsed: time.Since(p.start), Limit: p.budget}
	}
	if ctx.Err() != nil {
		return err // the caller stopped the call
	}
	return &PrepareError{Stage: words, Elapsed: time.Since(since), Cause: err}
}

// lockCtx locks mu, or returns the error of ctx when it ends first. The lock
// that arrives after that is given back, so a late holder does not keep it.
func lockCtx(ctx context.Context, mu *sync.Mutex) error {
	if mu.TryLock() {
		return nil
	}
	got := make(chan struct{})
	go func() { mu.Lock(); close(got) }()
	select {
	case <-got:
		return nil
	case <-ctx.Done():
		go func() { <-got; mu.Unlock() }()
		return ctx.Err()
	}
}
