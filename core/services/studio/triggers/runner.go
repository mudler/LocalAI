package triggers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// Defaults of a Runner.
const (
	DefaultTick       = 5 * time.Second
	DefaultMaxRunning = 2
	// DefaultKeepRuns is the number of finished runs kept for each trigger.
	DefaultKeepRuns = 200
	// DefaultRunMaxAge is the age after which a finished run is removed.
	DefaultRunMaxAge = 30 * 24 * time.Hour
	// protectedWindow is how far back finished runs always stay. The daily
	// limit counts the runs of the current day of the trigger's zone, which
	// began less than 24 hours ago; the rest is margin for a late clock.
	protectedWindow = 48 * time.Hour
	// maxCatchUp bounds the due times that one pass counts for one trigger.
	maxCatchUp = 100000
	// feedPage is the number of change sets read from the feed at once.
	feedPage = 200
)

// RunRetention says how many finished runs a Runner keeps for each trigger. It
// removes the others when a run reaches its final state.
type RunRetention struct {
	// Keep is the number of newest finished runs kept for a trigger, beyond
	// the runs of the last two days. Zero means DefaultKeepRuns, a negative
	// value sets no limit.
	Keep int
	// MaxAge is the age, by due time, after which a finished run is removed
	// whatever Keep says. Zero means DefaultRunMaxAge, a negative value sets no
	// limit.
	MaxAge time.Duration
}

// retention turns the options into what Store.PruneRuns takes at time now.
func (o RunRetention) retention(now time.Time) Retention {
	p := Retention{Keep: o.Keep, Protect: now.Add(-protectedWindow)}
	switch {
	case o.Keep == 0:
		p.Keep = DefaultKeepRuns
	case o.Keep < 0:
		p.Keep = 0
	}
	switch {
	case o.MaxAge == 0:
		p.Expire = now.Add(-DefaultRunMaxAge)
	case o.MaxAge > 0:
		p.Expire = now.Add(-o.MaxAge)
	}
	return p
}

// Options configures a Runner.
type Options struct {
	Store Store
	// Workspace is read for the change feed of file triggers. Nil means there
	// are no file triggers: they never fire.
	Workspace workspace.Store
	// Admin reads the change feed and the files; it sees every path.
	Admin workspace.Actor
	// Start starts the work of a run, for example a chat of the owner, and
	// returns the ID of that chat. It must return soon: the work goes on in
	// the background, and the host calls Runner.Finish when it ends. The
	// Runner has marked the run running before the call. An error makes the
	// run failed, with the error text; a *SkipError makes it skipped. Start
	// must not call Finish.
	// The ctx is owned by the Runner, not by the request that caused the run:
	// it ends when the Runner stops (when the context of Run ends). It carries
	// none of the values of the request that caused the run: pass what Start
	// needs in the Trigger or the Run.
	Start func(ctx context.Context, t Trigger, r Run) (chatID string, err error)
	// Stop stops the work of a run by its chat ID. The host still calls Finish
	// when the work has ended.
	Stop func(chatID string)
	// Live tells whether the work of a run with this chat ID goes on in this
	// process. Nil means no work is live. At the first pass, a running run
	// that is not live becomes failed with "interrupted by a restart".
	Live func(chatID string) bool
	// Interrupted is called for each run that the first pass ended as
	// interrupted, after the store recorded it. The host tells the owner.
	Interrupted func(r Run)
	// Clock gives the time; nil means time.Now. A test sets a fake one.
	Clock func() time.Time
	// Tick is the time between two passes of Run; zero means DefaultTick.
	Tick time.Duration
	// MaxRunning is the number of runs at once; zero means DefaultMaxRunning.
	MaxRunning int
	// Retention bounds the finished runs kept for each trigger. The zero value
	// keeps DefaultKeepRuns runs and DefaultRunMaxAge.
	Retention RunRetention
	// MaxDailyCap, when set, gives the highest daily limit that applies now:
	// a trigger with a higher limit is held to it. Read at each use.
	MaxDailyCap func() int
	// Pause is called when a schedule trigger that runs more often than once
	// an hour was skipped CapSkipsToPause times in a row because it reached its
	// daily limit. The host switches the trigger off and tells its owner.
	Pause func(t Trigger, why string)
	// Missed is called once for a reminder whose thing began while no pass
	// ran (the host was down past it): the reminder did not fire, and the
	// host tells the owner in one line.
	Missed func(ctx context.Context, t Trigger, r Run)
	// Advanced is called when a pass moved the reminder of a repeating thing
	// to its next occurrence (moved), or found that none of the occurrences
	// it knows is ahead (moved false); t is the reminder as it is now. last
	// says that no occurrence after t's is known: the add-on sends more with
	// the next change of the thing, so the owner must hear that the series
	// stops here unless that happens.
	Advanced func(ctx context.Context, t Trigger, moved, last bool)
	Logf     func(format string, args ...any)
}

// Runner starts the runs of the triggers in a Store.
type Runner struct {
	o    Options
	logf func(string, ...any)
	wake chan struct{}

	mu        sync.Mutex // one pass, Finish, RunNow or Cancel at a time
	recovered bool
	closed    bool            // Run has returned
	runCtx    context.Context // the context of Run; nil while Run is not going
	feed      feedState
	chats     map[string]chatRun // chat ID of a run this Runner started
	chatSeq   int64
}

// NewRunner returns a Runner. It does nothing until Run or Sync is called.
func NewRunner(o Options) (*Runner, error) {
	if o.Store == nil || o.Start == nil {
		return nil, errors.New("triggers: a Runner needs a Store and a Start function")
	}
	if o.Clock == nil {
		o.Clock = time.Now
	}
	if o.Tick <= 0 {
		o.Tick = DefaultTick
	}
	if o.MaxRunning <= 0 {
		o.MaxRunning = DefaultMaxRunning
	}
	logf := o.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Runner{o: o, logf: logf, wake: make(chan struct{}, 1), feed: newFeedState()}, nil
}

// Notify asks Run for a pass at once. A host calls it after a write to the
// workspace, so that a file trigger sees the change without waiting for the
// next tick. It never blocks.
func (r *Runner) Notify() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Run makes a pass at once, then one at each tick and at each Notify, until
// ctx ends. It leaves no goroutine behind and starts no run after ctx ends.
func (r *Runner) Run(ctx context.Context) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.runCtx = ctx
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.closed = true
		r.mu.Unlock()
	}()
	tick := time.NewTicker(r.o.Tick)
	defer tick.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if err := r.Sync(ctx); err != nil && ctx.Err() == nil {
			r.logf("triggers: pass failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-r.wake:
		}
	}
}

// Sync makes one pass: it recovers the runs that a restart interrupted (at
// the first pass), claims the schedule runs that are due, reads the change
// feed for file triggers, and starts the queued runs that fit. Run calls it;
// a test or a host may call it too.
func (r *Runner) Sync(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped() {
		return ErrStopped
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	now := r.o.Clock()
	if err := r.ensureRecovered(ctx, now); err != nil {
		return err
	}
	trs, err := r.o.Store.EnabledTriggers(ctx)
	if err != nil {
		return err
	}
	var errs []error
	if err := r.schedulePass(ctx, trs, now); err != nil {
		errs = append(errs, err)
	}
	if err := r.filePass(ctx, trs, now); err != nil {
		errs = append(errs, err)
	}
	if err := r.reminderPass(ctx, trs, now); err != nil {
		errs = append(errs, err)
	}
	if err := r.startQueued(ctx, now); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func newID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// stopped tells whether the Runner has stopped: Run has returned, or the
// context of Run has ended. A stopped Runner starts nothing. The caller holds
// the lock.
func (r *Runner) stopped() bool {
	return r.closed || (r.runCtx != nil && r.runCtx.Err() != nil)
}

// ensureRecovered recovers the runs of a dead process once, before anything
// else acts. The caller holds the lock.
func (r *Runner) ensureRecovered(ctx context.Context, now time.Time) error {
	if r.recovered {
		return nil
	}
	if err := r.recover(ctx, now); err != nil {
		return err
	}
	r.recovered = true
	return nil
}

func (r *Runner) recover(ctx context.Context, now time.Time) error {
	running, err := r.o.Store.RunningRuns(ctx)
	if err != nil {
		return err
	}
	for _, run := range running {
		if r.o.Live != nil && run.ChatID != "" && r.o.Live(run.ChatID) {
			continue
		}
		run.Status, run.Reason, run.Ended = StatusFailed, ReasonInterrupted, now
		r.endChat(ctx, run.ID)
		if err := r.o.Store.SetRunStatus(ctx, run); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		r.prune(ctx, run.TriggerID, now)
		if r.o.Interrupted != nil {
			r.o.Interrupted(run)
		}
	}
	return nil
}

// schedulePass claims one run for each schedule trigger that is due.
func (r *Runner) schedulePass(ctx context.Context, trs []Trigger, now time.Time) error {
	var errs []error
	for _, t := range trs {
		if t.Kind != KindSchedule {
			continue
		}
		if err := r.scheduleOne(ctx, t, now); err != nil {
			errs = append(errs, fmt.Errorf("trigger %s: %w", t.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (r *Runner) scheduleOne(ctx context.Context, t Trigger, now time.Time) error {
	sched, err := ParseSchedule(t.Schedule)
	if err != nil {
		r.logf("triggers: trigger %s has a bad schedule: %v", t.ID, err)
		return nil
	}
	loc, err := t.Location()
	if err != nil {
		r.logf("triggers: trigger %s has a bad time zone: %v", t.ID, err)
		return nil
	}
	last, err := r.o.Store.LastDue(ctx, t.ID)
	if err != nil {
		return err
	}
	if last.Before(t.Since) {
		last = t.Since
	}
	if last.IsZero() { // a trigger that was never armed starts to watch now
		return r.o.Store.SetLastDue(ctx, t.ID, now)
	}
	due, n := sched.lastDue(last, now, loc, maxCatchUp)
	if n == 0 {
		return nil
	}
	// One pass counts at most maxCatchUp times. Past that, go on to the latest
	// due time not after now, so that the next passes find nothing to catch up.
	for k := n; k >= maxCatchUp; {
		var next time.Time
		if next, k = sched.lastDue(due, now, loc, maxCatchUp); k > 0 {
			due = next
		}
	}
	run := Run{ID: newID(), TriggerID: t.ID, DueKey: due.UTC().Format(time.RFC3339), Due: due.UTC()}
	if n > 1 {
		run.Reason = ReasonCaughtUp
	}
	if err := r.admit(ctx, t, &run, now, true, false); err != nil {
		return err
	}
	if r.repeatsSkip(ctx, t.ID, run) {
		// The same skip as the row before: keep one row for the stretch, so a
		// fast schedule does not fill the history with copies of it.
		return r.o.Store.SetLastDue(ctx, t.ID, due.UTC())
	}
	if err := r.claim(ctx, run); err != nil {
		return err
	}
	// Claim first: a crash between the two calls finds the same due time
	// again, and the claim is refused.
	if err := r.o.Store.SetLastDue(ctx, t.ID, due.UTC()); err != nil {
		return err
	}
	if run.Status == StatusSkipped && strings.HasPrefix(run.Reason, capReasonPrefix) {
		r.pauseOnCapSkips(ctx, t, sched, loc, now)
	}
	return nil
}

// capReasonFormat is the reason of a run that the daily limit skipped.
const (
	capReasonPrefix = "daily limit of "
	capReasonFormat = capReasonPrefix + "%d runs reached"
)

// CapSkipsToPause is how many runs in a row the daily limit may skip before a
// schedule trigger that runs more often than hourly is switched off.
const CapSkipsToPause = 3

// pauseBelow is the gap under which a schedule trigger is paused for hitting
// its daily limit again and again. A slower schedule skips only a few times a
// day and gets its limit back at midnight, so a limit it chose stays a limit.
const pauseBelow = time.Hour

// repeatsSkip tells whether run is a skip for an earlier run that is still
// going or waiting, and the newest row of the trigger is a skip with the same
// reason. A skip for the daily limit is always kept: the pause counts them.
func (r *Runner) repeatsSkip(ctx context.Context, triggerID string, run Run) bool {
	if run.Status != StatusSkipped || (run.Reason != ReasonStillGoing && run.Reason != ReasonWaiting) {
		return false
	}
	prev, err := r.o.Store.ListRuns(ctx, triggerID, 1)
	return err == nil && len(prev) == 1 && prev[0].Status == StatusSkipped && prev[0].Reason == run.Reason
}

// pauseOnCapSkips asks the host to switch t off when its last
// CapSkipsToPause runs were all skipped for the daily limit.
func (r *Runner) pauseOnCapSkips(ctx context.Context, t Trigger, sched Schedule, loc *time.Location, now time.Time) {
	if r.o.Pause == nil {
		return
	}
	if gap := sched.MinGap(now, loc); gap <= 0 || gap >= pauseBelow {
		return
	}
	runs, err := r.o.Store.ListRuns(ctx, t.ID, CapSkipsToPause)
	if err != nil || len(runs) < CapSkipsToPause {
		return
	}
	for _, x := range runs {
		if x.Status != StatusSkipped || !strings.HasPrefix(x.Reason, capReasonPrefix) {
			return
		}
	}
	r.o.Pause(t, fmt.Sprintf("it reached its daily limit and %d runs in a row were skipped", CapSkipsToPause))
}

// admit decides what happens to a run that was just made: it stays queued, or
// it becomes skipped with a reason. strict makes a run skipped while another
// run of the trigger is queued or running; a file run waits instead (see
// startQueued). manual runs skip the daily cap. The cap counts the day of
// run.Due, the same instant that CountRunsSince compares, so a run due before
// midnight and claimed after it counts for the day it is due in.
func (r *Runner) admit(ctx context.Context, t Trigger, run *Run, now time.Time, strict, manual bool) error {
	run.Status = StatusQueued
	if strict {
		why, err := r.active(ctx, t.ID)
		if err != nil {
			return err
		}
		if why != "" {
			run.Status, run.Reason, run.Ended = StatusSkipped, why, now.UTC()
			return nil
		}
	}
	if manual {
		return nil
	}
	due := run.Due.In(capLocation(t, now))
	y, m, d := due.Date()
	dayStart := time.Date(y, m, d, 0, 0, 0, 0, due.Location())
	n, err := r.o.Store.CountRunsSince(ctx, t.ID, dayStart)
	if err != nil {
		return err
	}
	cap := t.EffectiveCap(now)
	if r.o.MaxDailyCap != nil {
		if m := r.o.MaxDailyCap(); m > 0 && cap > m {
			cap = m
		}
	}
	if n >= cap {
		run.Status, run.Reason, run.Ended = StatusSkipped, fmt.Sprintf(capReasonFormat, cap), now.UTC()
	}
	return nil
}

// capLocation is the zone whose days the daily cap counts: the TZ of the
// trigger when it has one, else UTC for a schedule trigger and the zone of the
// clock for a file trigger.
func capLocation(t Trigger, now time.Time) *time.Location {
	if t.TZ == "" && t.Kind == KindFile {
		return now.Location()
	}
	loc, err := t.Location()
	if err != nil {
		return now.Location()
	}
	return loc
}

// active tells why the trigger cannot take a new strict run: ReasonStillGoing
// when it has a running run, ReasonWaiting when it has only a queued one (for
// example one that a restart put back), and "" when it has neither.
func (r *Runner) active(ctx context.Context, triggerID string) (string, error) {
	for _, c := range []struct {
		list   func(context.Context) ([]Run, error)
		reason string
	}{{r.o.Store.RunningRuns, ReasonStillGoing}, {r.o.Store.QueuedRuns, ReasonWaiting}} {
		runs, err := c.list(ctx)
		if err != nil {
			return "", err
		}
		for _, x := range runs {
			if x.TriggerID == triggerID {
				return c.reason, nil
			}
		}
	}
	return "", nil
}

// startQueued starts the queued runs, oldest claim first, while fewer than
// MaxRunning run. A trigger has one running run at a time, so a queued run of
// a trigger that is running waits for it.
func (r *Runner) startQueued(ctx context.Context, now time.Time) error {
	running, err := r.o.Store.RunningRuns(ctx)
	if err != nil {
		return err
	}
	busy := map[string]bool{}
	for _, x := range running {
		busy[x.TriggerID] = true
	}
	queued, err := r.o.Store.QueuedRuns(ctx)
	if err != nil {
		return err
	}
	n := len(running)
	for _, run := range queued {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if r.stopped() {
			return ErrStopped
		}
		t, err := r.o.Store.GetTrigger(ctx, run.TriggerID)
		manual := strings.HasPrefix(run.DueKey, ManualPrefix)
		parentOn, parentGone := true, false
		if err == nil && t.IsReminder() {
			parentOn, parentGone, err = r.parentState(ctx, t)
		}
		switch {
		case errors.Is(err, ErrNotFound) || parentGone:
			// A reminder whose watch was deleted has nothing to wait for.
			err = r.end(ctx, run, StatusSkipped, ReasonDropped, now)
		case err == nil && !t.Enabled && !manual:
			err = r.end(ctx, run, StatusSkipped, ReasonSwitchedOff, now)
		case err == nil && !parentOn:
			// The watch is paused: its reminders wait with it.
			continue
		case err == nil && (n >= r.o.MaxRunning || busy[run.TriggerID]):
			continue
		case err == nil:
			if strings.HasPrefix(run.DueKey, EventPrefix) {
				var held bool
				if held, err = r.gapHolds(ctx, t, run, now); err != nil {
					return err
				}
				if held {
					continue
				}
			}
			var started bool
			started, err = r.begin(ctx, t, run, now)
			if started { // a failed start leaves its slot free for the next run
				busy[run.TriggerID] = true
				n++
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// gapHolds tells whether an event run must wait for the gap of its trigger:
// the previous run of the trigger started less than the gap ago.
func (r *Runner) gapHolds(ctx context.Context, t Trigger, run Run, now time.Time) (bool, error) {
	last, err := r.o.Store.LastStarted(ctx, t.ID)
	if err != nil {
		return false, err
	}
	return !last.IsZero() && now.Before(last.Add(t.GapOrDefault())), nil
}

// ManualPrefix starts the DueKey of a run that RunNow made. A host that cannot
// call RunNow (it does not lead) may claim a queued run with this prefix; the
// leader starts it.
const ManualPrefix = "manual@"

// ReasonSwitchedOff is the reason of a queued run whose trigger was switched
// off before the run started.
const ReasonSwitchedOff = "trigger switched off"

func (r *Runner) end(ctx context.Context, run Run, st Status, reason string, now time.Time) error {
	run.Status, run.Reason, run.Ended = st, CutReason(reason), now.UTC()
	r.endChat(ctx, run.ID)
	if err := r.o.Store.SetRunStatus(ctx, run); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	r.prune(ctx, run.TriggerID, now)
	return nil
}

// prune removes the runs of the trigger that the retention no longer keeps. A
// failure is logged and ignored: the next run that ends tries again, and a
// store with a few more rows than the limit is not an error for the caller.
func (r *Runner) prune(ctx context.Context, triggerID string, now time.Time) {
	n, err := r.o.Store.PruneRuns(ctx, triggerID, r.o.Retention.retention(now))
	if err != nil {
		r.logf("triggers: pruning the runs of trigger %s: %v", triggerID, err)
		return
	}
	if n > 0 {
		r.logf("triggers: pruned %d old runs of trigger %s", n, triggerID)
	}
}

// claim stores a new run. A run that is final at once, for example one that
// is skipped, is a new finished run, so it prunes like end does.
func (r *Runner) claim(ctx context.Context, run Run) error {
	claimed, err := r.o.Store.Claim(ctx, run)
	if err == nil && claimed && run.Status.Final() {
		r.prune(ctx, run.TriggerID, r.o.Clock())
	}
	return err
}

// startContext is the context that Start gets: the one of Run while it goes,
// else Background. It never ends with the request of a RunNow.
func (r *Runner) startContext() context.Context {
	if r.runCtx != nil {
		return r.runCtx
	}
	return context.Background()
}

// callStart calls Start and turns a panic into an error.
func (r *Runner) callStart(t Trigger, run Run) (chatID string, panicked bool, err error) {
	defer func() {
		if p := recover(); p != nil {
			panicked = true
			r.logf("triggers: Start panicked for trigger %s: %v", t.ID, p)
			err = fmt.Errorf("could not start: %v", p)
		}
	}()
	chatID, err = r.o.Start(r.startContext(), t, run)
	return chatID, false, err
}

// begin marks the run running, calls Start, and records the chat. It tells
// whether the run is now running. A panic in Start fails the run; it does not
// leave it running. An error from Start while the Runner stops puts the run
// back to queued.
func (r *Runner) begin(ctx context.Context, t Trigger, run Run, now time.Time) (bool, error) {
	run.Status, run.Started = StatusRunning, now.UTC()
	if err := r.o.Store.SetRunStatus(ctx, run); err != nil {
		return false, err
	}
	chatID, panicked, err := r.callStart(t, run)
	var skip *SkipError
	switch {
	case errors.As(err, &skip):
		return false, r.end(ctx, run, StatusSkipped, skip.Reason, r.o.Clock())
	case err != nil && !panicked && (r.stopped() || r.startContext().Err() != nil):
		// Shutdown ended the start, not the work: put the run back, so that
		// the next Runner starts it. It keeps its claim, so the due time or
		// file version does not run twice, and it is still the one run of
		// its trigger, as a queued run counts as active.
		r.logf("triggers: run %s of trigger %s put back to queued, start ended with the Runner: %v", run.ID, t.ID, err)
		run.Status, run.Started = StatusQueued, time.Time{}
		if reErr := r.o.Store.SetRunStatus(context.WithoutCancel(ctx), run); reErr != nil {
			r.logf("triggers: run %s could not be put back to queued: %v", run.ID, reErr)
			return false, reErr
		}
		return false, nil
	case err != nil:
		if endErr := r.end(ctx, run, StatusFailed, err.Error(), r.o.Clock()); endErr != nil {
			r.logf("triggers: run %s could not be marked failed: %v", run.ID, endErr)
			return false, endErr
		}
		return false, nil
	}
	run.ChatID = chatID
	r.rememberChat(run)
	if err := r.o.Store.SetRunStatus(ctx, run); err != nil {
		// Start succeeded: one more try, so that the run is not left running
		// without its chat.
		rc, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err2 := r.o.Store.SetRunStatus(rc, run); err2 != nil {
			r.logf("triggers: run %s started chat %s but the chat could not be recorded: %v", run.ID, chatID, err2)
			return true, err2
		}
	}
	return true, nil
}

// Finish ends a running run. status is StatusDone or StatusFailed. An empty
// reason keeps the reason the run has. Finish of a run that already ended, or
// that no longer exists, does nothing. A host calls it when the work of a run
// has ended, and never from Options.Start.
func (r *Runner) Finish(ctx context.Context, runID string, status Status, reason string) error {
	return r.FinishRun(ctx, runID, status, reason, 0)
}

// FinishRun is Finish that also records the tokens the run used; 0 keeps
// what the run has.
func (r *Runner) FinishRun(ctx context.Context, runID string, status Status, reason string, tokens int) error {
	if !status.Final() {
		return fmt.Errorf("triggers: %q is not an end state", status)
	}
	r.mu.Lock()
	run, err := r.o.Store.GetRun(ctx, runID)
	if err == nil && !run.Status.Final() {
		run.Status, run.Ended = status, r.o.Clock().UTC()
		r.endChat(ctx, run.ID)
		if reason != "" {
			run.Reason = CutReason(reason)
		}
		if tokens > 0 {
			run.Tokens = tokens
		}
		if err = r.o.Store.SetRunStatus(ctx, run); err == nil {
			r.prune(ctx, run.TriggerID, run.Ended)
		}
	}
	r.mu.Unlock()
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	r.Notify() // a slot is free
	return err
}

// RunNow claims a run of the trigger at once, whether the trigger is enabled
// or not, and starts it when a slot is free. It skips the daily limit. It
// returns the run; its status is skipped when the trigger has a run going.
func (r *Runner) RunNow(ctx context.Context, triggerID string) (Run, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped() {
		return Run{}, ErrStopped
	}
	now := r.o.Clock()
	if err := r.ensureRecovered(ctx, now); err != nil {
		return Run{}, err
	}
	t, err := r.o.Store.GetTrigger(ctx, triggerID)
	if err != nil {
		return Run{}, err
	}
	id := newID()
	run := Run{ID: id, TriggerID: t.ID, DueKey: ManualPrefix + id, Due: now.UTC()}
	if err := r.admit(ctx, t, &run, now, true, true); err != nil {
		return Run{}, err
	}
	if err := r.claim(ctx, run); err != nil {
		return Run{}, err
	}
	if err := r.startQueued(ctx, now); err != nil {
		return Run{}, err
	}
	return r.o.Store.GetRun(ctx, run.ID)
}

// Cancel drops the queued runs of a trigger, stops its running run through
// Options.Stop, and forgets the files that wait for their quiet period. A
// host calls it before it deletes a trigger. The host must switch the trigger
// off or delete it before it calls Cancel, or a pass can start a new run
// after Cancel has looked.
func (r *Runner) Cancel(ctx context.Context, triggerID string) error {
	r.mu.Lock()
	now := r.o.Clock()
	if err := r.ensureRecovered(ctx, now); err != nil {
		r.mu.Unlock()
		return err
	}
	r.feed.forget(triggerID)
	var stop []string
	var firstErr error
	queued, err := r.o.Store.QueuedRuns(ctx)
	if err != nil {
		r.mu.Unlock()
		return err
	}
	for _, run := range queued {
		if run.TriggerID == triggerID {
			if err := r.end(ctx, run, StatusSkipped, ReasonDropped, now); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	running, err := r.o.Store.RunningRuns(ctx)
	if err != nil && firstErr == nil {
		firstErr = err
	}
	for _, run := range running {
		if run.TriggerID == triggerID && run.ChatID != "" {
			stop = append(stop, run.ChatID)
		}
	}
	r.mu.Unlock()
	if r.o.Stop != nil {
		for _, id := range stop {
			r.o.Stop(id) // outside the lock: a stop can take seconds
		}
	}
	return firstErr
}

// ErrStopped is returned by Sync and RunNow once Run has returned: a stopped
// Runner starts nothing.
var ErrStopped = errors.New("triggers: the Runner has stopped")

// EventPrefix starts the DueKey of a run that an event made: "event@" and the
// dedupe key of the event.
const EventPrefix = "event@"

// ErrNotEnabled is returned by Fire for a trigger that is switched off or is
// not an event trigger. A host answers it like an unknown trigger.
var ErrNotEnabled = errors.New("triggers: not an enabled event trigger")

// ErrNoMatch is returned by Fire for an event that the trigger does not take.
var ErrNoMatch = errors.New("triggers: the event does not match")

// ReasonMerged is the reason of the row that records an event that was merged
// into a queued run. The row keeps the dedupe key, so that a repeat of the
// event does nothing.
const ReasonMerged = "merged into a waiting run"

// Fire turns an event into a run of an event trigger. The run is queued, or
// skipped by the daily limit, and starts when a slot is free and the gap of the
// trigger since the previous start has passed. The same DedupeKey gives the
// run that the first call made, and makes no new one. An event that arrives
// while a run of the trigger is queued and not started merges into that run
// (see MergePayload); one that arrives while the run is going makes a new
// queued run. It returns ErrNotFound for an unknown trigger, ErrNotEnabled for
// a trigger that is off or of another kind, and ErrNoMatch, with nothing
// claimed, for an event that the trigger does not take.
func (r *Runner) Fire(ctx context.Context, triggerID string, ev Event) (Run, error) {
	return r.fire(ctx, triggerID, ev, true, false)
}

// Wake starts an early run of a reminder because its thing changed. It is
// Fire for a reminder: the same dedupe, merge, gap and limits, and no match,
// since the watch already matched the event. The reminder keeps its due
// time: the early run does not use it up.
func (r *Runner) Wake(ctx context.Context, reminderID string, ev Event) (Run, error) {
	return r.fire(ctx, reminderID, ev, true, true)
}

// WakeQueued is Wake for a frontend that does not lead (see FireQueued).
func (r *Runner) WakeQueued(ctx context.Context, reminderID string, ev Event) (Run, error) {
	return r.fire(ctx, reminderID, ev, false, true)
}

// FireQueued does what Fire does (the same checks, merge and admission) but
// starts no run on this host: a run it claims stays queued, and the leader's
// pass starts it. A frontend that does not lead calls it. It does not run the
// recovery of the runs that were going (see Sync), which belongs to the leader.
func (r *Runner) FireQueued(ctx context.Context, triggerID string, ev Event) (Run, error) {
	return r.fire(ctx, triggerID, ev, false, false)
}

func (r *Runner) fire(ctx context.Context, triggerID string, ev Event, start, wake bool) (Run, error) {
	if ev.DedupeKey == "" {
		return Run{}, errors.New("triggers: an event needs a dedupe key")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped() {
		return Run{}, ErrStopped
	}
	now := r.o.Clock()
	// Recovery marks the runs that are not live on this host as interrupted;
	// only the host that starts runs may do that. A queue-only call must not,
	// or a replica that does not lead would fail the leader's runs.
	if start {
		if err := r.ensureRecovered(ctx, now); err != nil {
			return Run{}, err
		}
	}
	t, err := r.o.Store.GetTrigger(ctx, triggerID)
	if err != nil {
		return Run{}, err
	}
	if wake {
		if !t.IsReminder() || !t.Enabled {
			return Run{}, ErrNotEnabled
		}
	} else {
		if t.Kind != KindEvent || !t.Enabled {
			return Run{}, ErrNotEnabled
		}
		if !t.MatchesEvent(ev) {
			return Run{}, ErrNoMatch
		}
	}
	key := EventPrefix + ev.DedupeKey
	payload := TrimPayload(ev.Payload, MaxPayloadBytes)
	if ev.Input != "" {
		payload = ev.Input
	}
	queued, err := r.o.Store.QueuedRuns(ctx)
	if err != nil {
		return Run{}, err
	}
	for _, q := range queued {
		if q.TriggerID != t.ID || !strings.HasPrefix(q.DueKey, EventPrefix) {
			continue
		}
		if dup, err := r.eventRun(ctx, t.ID, key); err == nil {
			return dup, nil
		} else if !errors.Is(err, ErrNotFound) {
			return Run{}, err
		}
		// Append first: when the run has started meanwhile, the event goes to
		// a new run below and its key is still free.
		// The run takes the longest chain of reactions among its events.
		err := r.o.Store.AppendRunPayload(ctx, q.ID, payload, KeepMergedPayloads, ev.Trace, ev.Hops)
		if errors.Is(err, ErrNotFound) {
			break
		}
		if err != nil {
			return Run{}, err
		}
		marker := Run{ID: newID(), TriggerID: t.ID, DueKey: key, Due: now.UTC(), Status: StatusSkipped, Reason: ReasonMerged, Ended: now.UTC()}
		if _, err := r.o.Store.Claim(ctx, marker); err != nil {
			return Run{}, err
		}
		return r.o.Store.GetRun(ctx, q.ID)
	}
	run := Run{ID: newID(), TriggerID: t.ID, DueKey: key, Due: now.UTC(), Payload: payload, Trace: ev.Trace, Hops: ev.Hops}
	if err := r.admit(ctx, t, &run, now, false, false); err != nil {
		return Run{}, err
	}
	if run.Status != StatusQueued {
		// A skipped run needs no payload, and finished runs stay for a day
		// or more, so keeping it would store every flood call in full.
		run.Payload = ""
	}
	claimed, err := r.o.Store.Claim(ctx, run)
	if err != nil {
		return Run{}, err
	}
	if !claimed {
		return r.eventRun(ctx, t.ID, key)
	}
	if run.Status.Final() {
		r.prune(ctx, t.ID, now)
	}
	if start {
		if err := r.startQueued(ctx, now); err != nil {
			return Run{}, err
		}
	}
	return r.o.Store.GetRun(ctx, run.ID)
}

// eventRun returns the run that holds a DueKey of a trigger.
func (r *Runner) eventRun(ctx context.Context, triggerID, key string) (Run, error) {
	return r.o.Store.RunByKey(ctx, triggerID, key)
}
