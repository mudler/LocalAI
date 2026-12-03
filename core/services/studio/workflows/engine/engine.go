// Package engine runs workflows: it checks a graph when it is saved, starts
// runs, runs the steps in order, joins paths, runs a step once for each
// item of a list, waits for people and for kinds that wait, retries,
// enforces limits, records the run's events and clears old run details.
//
// The engine sees a kind of step only through node.Config: it has no switch
// on kinds. What a step may do outside the run comes from its Effects, and
// whether it asks first comes from a Policy.
//
// State mode: single-runner. Everything a run needs is in the store (runs,
// step runs, events, approvals); one frontend at a time advances the runs,
// the one for which Options.Lead says yes, as the trigger host does. A new
// leader rebuilds its view from the store: waiting steps stay waiting, and
// a step that was running on a former leader counts as interrupted (8.5:
// retried only when that is safe). Any frontend may start, stop, signal and
// answer: those are store writes that the leader picks up. One exception
// is per-instance: the values of a run whose privacy level allows no
// content (zero retention) are never written, so they live in the memory
// of the frontend that holds them; such a run fails when it would go on
// elsewhere or after a restart.
package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/store"
)

// Defaults and bounds. A zero limit of a workflow takes the default.
const (
	DefaultTick           = 2 * time.Second
	DefaultStepTimeLimit  = 15 * time.Minute
	DefaultRunTimeout     = time.Hour
	MaxRunTimeout         = 24 * time.Hour
	DefaultMaxStepsPerRun = 200
	MaxStepsPerRunLimit   = 1000
	DefaultMaxParallel    = 4
	MaxParallelLimit      = 16
	MaxRetries            = 3
	MaxBackoff            = time.Hour
	// MaxSteps and MaxLinks bound the size of one workflow, so that the
	// check of its graph, which compares the lines that meet at one input,
	// stays short for any workflow a person can send.
	MaxSteps = 200
	MaxLinks = 1000
	// EachCap is the default and the highest number of items of a for-each
	// step. Items past it are left out, and the run's events say how many.
	EachCap = 50
	// DefaultAskWait is how long a run waits for an answer when the step
	// does not say.
	DefaultAskWait = 24 * time.Hour
	MaxAskWait     = 30 * 24 * time.Hour
	// MaxHops is the longest chain of automations that start one another.
	MaxHops = 8
	// ValueBudget bounds one value (an input of the run or an output), and
	// RunBudget all the outputs of one run.
	ValueBudget = 256 << 10
	RunBudget   = 2 << 20

	// DefaultKeepDetails is how long a new workflow keeps the details of
	// its runs. Workflow.KeepDetails is zero for "don't keep", so whoever
	// creates a workflow sets this default.
	DefaultKeepDetails = 24 * time.Hour
	// KeepRuns and KeepRunsFor bound the metadata of the finished runs of
	// one workflow, as for the runs of a trigger.
	KeepRuns    = 200
	KeepRunsFor = 30 * 24 * time.Hour
	// DefaultSweepEvery is how often the leader clears old run details.
	DefaultSweepEvery = 10 * time.Minute
	// DefaultFollowPoll is how often a Follower reads the store when no
	// notice wakes it.
	DefaultFollowPoll = 2 * time.Second
)

// KeepChoices are the values of Workflow.KeepDetails: don't keep, 24 hours,
// 7 days, 30 days.
var KeepChoices = []time.Duration{0, 24 * time.Hour, 7 * 24 * time.Hour, 30 * 24 * time.Hour}

var (
	// ErrClosed is returned once Close has begun.
	ErrClosed = errors.New("workflows: the engine has stopped")
	// ErrOff is returned when an event starts a workflow that is off.
	ErrOff = errors.New("workflows: the workflow is turned off")
	// ErrTooManyHops is returned for a run at the end of a chain of more
	// than MaxHops automations.
	ErrTooManyHops = errors.New("workflows: too many automations started one another")
	// ErrTooLarge is returned for a run input over ValueBudget.
	ErrTooLarge = errors.New("workflows: the received data is too large")
	// ErrProblems is returned for a workflow with problems; *ProblemsError
	// carries them.
	ErrProblems = errors.New("workflows: the workflow has problems")
)

// ProblemsError is ErrProblems with the problems.
type ProblemsError struct{ Problems []Problem }

func (e *ProblemsError) Error() string {
	parts := make([]string, 0, len(e.Problems))
	for _, p := range e.Problems {
		parts = append(parts, p.String())
	}
	return ErrProblems.Error() + ": " + strings.Join(parts, "; ")
}

func (e *ProblemsError) Is(target error) bool { return target == ErrProblems }

// Options configure an Engine.
type Options struct {
	// Store keeps the workflows and runs. Required.
	Store store.Store
	// Kinds are the kinds of step. Required.
	Kinds *node.Registry
	// Policy decides the approvals; nil is Rules{}.
	Policy Policy
	// Clock gives the time; nil is the wall clock.
	Clock node.Clock
	// Tick is the time between two passes; zero is DefaultTick.
	Tick time.Duration
	// Lead says whether this frontend advances the runs now. Nil: always.
	// A host passes the trigger host's leadership, so one frontend leads
	// both.
	Lead func(ctx context.Context) bool
	// Env gives the host's interfaces for the steps of a run (Inbox, ...).
	// The engine fills Owner, Run, Step, Item, Key, Event and a missing
	// Clock. Nil: none.
	Env func(run workflows.Run) node.Env
	// Notice is called after each event the engine writes. A cluster sends
	// it on the bus and calls Wake on every frontend, so the followers of
	// the run (SSE) and the leader wake at once. Nil: this process only.
	Notice func(runID string)
	// SweepEvery is how often the leader clears old run details; zero is
	// DefaultSweepEvery.
	SweepEvery time.Duration
	// FollowPoll is how often a Follower reads the store without a notice;
	// zero is DefaultFollowPoll.
	FollowPoll time.Duration
	// NewID makes ids of runs; nil makes random ones.
	NewID func() string
	// Ended is called once a run has ended, after its last event: on the
	// leader for a run that finished, and on the frontend that stopped a run
	// by hand. A host ends the run of the start trigger here. Nil: nothing.
	Ended func(ctx context.Context, run workflows.Run)
	// Approval is called after the engine opened an approval (Answer is
	// empty) and after it closed one (answered, timed out or cancelled). A
	// host shows the open ones in the Inbox here. Nil: nothing.
	Approval func(ctx context.Context, a workflows.Approval)
}

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

// Engine runs workflows. Its methods are safe for concurrent use.
type Engine struct {
	o      Options
	policy Policy

	mu        sync.Mutex // serialises passes; guards term and lastSweep
	term      *term
	lastSweep time.Time

	vals *values
	hub  *hub

	wake chan struct{}
	done chan struct{}
	once sync.Once
}

// New returns an Engine. It does nothing until Run or Pass is called.
func New(o Options) (*Engine, error) {
	if o.Store == nil || o.Kinds == nil {
		return nil, errors.New("workflows: the engine needs a store and the kinds")
	}
	if o.Clock == nil {
		o.Clock = wallClock{}
	}
	if o.Tick <= 0 {
		o.Tick = DefaultTick
	}
	if o.SweepEvery <= 0 {
		o.SweepEvery = DefaultSweepEvery
	}
	if o.FollowPoll <= 0 {
		o.FollowPoll = DefaultFollowPoll
	}
	if o.NewID == nil {
		o.NewID = newID
	}
	e := &Engine{o: o, policy: o.Policy, vals: newValues(), hub: newHub(), wake: make(chan struct{}, 1), done: make(chan struct{})}
	if e.policy == nil {
		e.policy = Rules{}
	}
	return e, nil
}

func newID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "wfr_" + hex.EncodeToString(b[:])
}

func (e *Engine) now() time.Time { return e.o.Clock.Now().UTC() }

// Notify asks Run for a pass at once.
func (e *Engine) Notify() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// Wake is the bus notice of an event of a run: it wakes the run's
// followers on this frontend and asks for a pass.
func (e *Engine) Wake(runID string) {
	e.hub.wake(runID)
	e.Notify()
}

// Run makes a pass at each tick and at each Notify while this frontend
// leads, until ctx ends or Close. It gives up its term when it stops
// leading.
func (e *Engine) Run(ctx context.Context) {
	tick := time.NewTicker(e.o.Tick)
	defer tick.Stop()
	defer e.dropTerm()
	for {
		if ctx.Err() != nil || e.closed() {
			return
		}
		if e.o.Lead == nil || e.o.Lead(ctx) {
			if err := e.Pass(ctx); err != nil && ctx.Err() == nil && !errors.Is(err, ErrClosed) {
				xlog.Warn("workflows: engine pass failed", "error", err)
			}
		} else {
			e.dropTerm()
		}
		select {
		case <-ctx.Done():
			return
		case <-e.done:
			return
		case <-tick.C:
		case <-e.wake:
		}
	}
}

// Close stops the engine: it cancels the steps that run and waits for them.
// Their records stay running; the next leader counts them as interrupted.
func (e *Engine) Close() {
	e.once.Do(func() { close(e.done) })
	e.mu.Lock()
	t := e.term
	e.term = nil
	e.mu.Unlock()
	if t != nil {
		t.stop()
		t.wg.Wait()
	}
}

func (e *Engine) closed() bool {
	select {
	case <-e.done:
		return true
	default:
		return false
	}
}

// Drain waits until no step of this term is running. Tests call it
// between passes.
func (e *Engine) Drain() {
	e.mu.Lock()
	t := e.term
	e.mu.Unlock()
	if t != nil {
		t.wg.Wait()
	}
}

// --- checks and saves -------------------------------------------------------

func (e *Engine) checkEnv(w workflows.Workflow) node.Env {
	return e.env(w, workflows.Run{Owner: w.Owner, WorkflowID: w.ID}, "", 0, nil)
}

// Check lists the problems of a workflow: of the graph and its links (a
// DAG, real ports, matching types), of each step's config and settings, of
// and the limits.
func (e *Engine) Check(ctx context.Context, w workflows.Workflow) []Problem {
	_, ps := build(e.o.Kinds, w, e.checkEnv(w))
	return ps
}

// Save checks a workflow and stores it as its next version. A fatal problem
// refuses the save (*ProblemsError). Other problems are returned with the
// saved workflow; a workflow that was on is turned off when the new version
// has any.
func (e *Engine) Save(ctx context.Context, w workflows.Workflow) (workflows.Workflow, []Problem, error) {
	ps := e.Check(ctx, w)
	if Fatal(ps) {
		return workflows.Workflow{}, ps, &ProblemsError{Problems: ps}
	}
	now := e.now()
	if w.Created.IsZero() {
		w.Created = now
	}
	w.Updated = now
	if len(ps) > 0 {
		w.Enabled = false
	}
	saved, err := e.o.Store.SaveWorkflow(ctx, w)
	if err != nil {
		return workflows.Workflow{}, ps, err
	}
	if saved.Enabled && len(ps) > 0 {
		if err := e.o.Store.SetEnabled(ctx, saved.ID, false); err != nil {
			return saved, ps, err
		}
		saved.Enabled = false
	}
	return saved, ps, nil
}

// Enable turns a workflow on or off. It refuses to turn on a workflow with
// problems (*ProblemsError).
func (e *Engine) Enable(ctx context.Context, id string, on bool) error {
	if on {
		w, err := e.o.Store.GetWorkflow(ctx, id)
		if err != nil {
			return err
		}
		if ps := e.Check(ctx, w); len(ps) > 0 {
			return &ProblemsError{Problems: ps}
		}
	}
	return e.o.Store.SetEnabled(ctx, id, on)
}

// --- runs ------------------------------------------------------------------

// StartRequest starts a run.
type StartRequest struct {
	WorkflowID string
	// Input is the object the start delivered.
	Input map[string]any
	// TriggerRunID is the run of the start trigger.
	TriggerRunID string
	// StartedBy is the user who started the run by hand; empty for an
	// event. A run by hand may start a workflow that is off.
	StartedBy string
	Trace     string
	Hops      int
}

// Start creates a run of the current version of a workflow. The run is
// queued: the leader starts it at its next pass. The privacy level of ctx
// goes with the run, and no content of the run is written when the level
// does not allow it.
func (e *Engine) Start(ctx context.Context, req StartRequest) (workflows.Run, error) {
	if e.closed() {
		return workflows.Run{}, ErrClosed
	}
	if req.Hops > MaxHops {
		return workflows.Run{}, ErrTooManyHops
	}
	w, err := e.o.Store.GetWorkflow(ctx, req.WorkflowID)
	if err != nil {
		return workflows.Run{}, err
	}
	if !w.Enabled && req.StartedBy == "" {
		return workflows.Run{}, ErrOff
	}
	if ps := e.Check(ctx, w); len(ps) > 0 {
		return workflows.Run{}, &ProblemsError{Problems: ps}
	}
	in := req.Input
	if in == nil {
		in = map[string]any{}
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return workflows.Run{}, fmt.Errorf("workflows: encode the received data: %w", err)
	}
	if len(raw) > ValueBudget {
		return workflows.Run{}, ErrTooLarge
	}
	level := privacy.FromContext(ctx)
	r := workflows.Run{
		ID: e.o.NewID(), WorkflowID: w.ID, Version: w.Version, Owner: w.Owner, TriggerRunID: req.TriggerRunID,
		Status: workflows.StatusQueued, StartedBy: req.StartedBy, Trace: req.Trace, Hops: req.Hops, Created: e.now(),
	}
	if level != privacy.Normal {
		r.Privacy = level.String()
	}
	if keeps(r) {
		r.Input = raw
	} else {
		e.vals.setEvent(r.ID, in)
	}
	if err := e.o.Store.CreateRun(ctx, r); err != nil {
		e.vals.drop(r.ID)
		return workflows.Run{}, err
	}
	e.emit(ctx, r.ID, EventRunQueued, "", EventData{})
	e.Notify()
	return r, nil
}

// keeps tells whether the content of a run may be written.
func keeps(r workflows.Run) bool {
	level, err := privacy.ParseLevel(r.Privacy)
	if err != nil {
		return false
	}
	return privacy.AllowsLevel(level, privacy.StoreContent)
}

func levelOf(r workflows.Run) privacy.Level {
	level, err := privacy.ParseLevel(r.Privacy)
	if err != nil {
		return privacy.ZeroRetention
	}
	return level
}

// ReasonStopped is the error of a run stopped by a person.
const ReasonStopped = "stopped by the user"

// Stop stops a run that has not finished. The steps that wait stop now;
// the leader cancels the steps that run.
func (e *Engine) Stop(ctx context.Context, runID string) error {
	r, err := e.o.Store.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	if r.Status.Finished() {
		return nil
	}
	r.Status, r.Error, r.Ended = workflows.StatusStopped, ReasonStopped, e.now()
	if r.Started.IsZero() {
		r.Started = r.Ended
	}
	if err := e.o.Store.UpdateRun(ctx, r); errors.Is(err, store.ErrFinished) {
		return nil // it ended meanwhile
	} else if err != nil {
		return err
	}
	if err := e.closeWaits(ctx, r.ID); err != nil {
		return err
	}
	e.emit(ctx, r.ID, EventRunEnded, "", EventData{Status: r.Status, Error: r.Error})
	e.ended(ctx, r)
	e.Notify()
	return nil
}

// ended calls Options.Ended.
func (e *Engine) ended(ctx context.Context, r workflows.Run) {
	if e.o.Ended != nil {
		e.o.Ended(context.WithoutCancel(ctx), r)
	}
}

// approval calls Options.Approval.
func (e *Engine) approval(ctx context.Context, a workflows.Approval) {
	if e.o.Approval != nil {
		e.o.Approval(context.WithoutCancel(ctx), a)
	}
}

// closeApproval closes an open approval with answer and tells the host. It
// reports false when someone answered first.
func (e *Engine) closeApproval(ctx context.Context, a workflows.Approval, answer, by string, edited json.RawMessage, at time.Time) (bool, error) {
	ok, err := e.o.Store.AnswerApproval(ctx, a.ID, answer, by, edited, at)
	if err != nil || !ok {
		return ok, err
	}
	a.Answer, a.AnsweredBy, a.AnsweredAt = answer, by, at
	if len(edited) > 0 {
		a.Edited = edited
	}
	e.approval(ctx, a)
	return true, nil
}

// closeWaits stops the open records of a finished run and closes its open
// approvals, those of its steps and those of the calls of its agents.
func (e *Engine) closeWaits(ctx context.Context, runID string) error {
	recs, err := e.o.Store.StepRuns(ctx, runID)
	if err != nil {
		return err
	}
	now := e.now()
	aps, err := e.o.Store.RunApprovals(ctx, runID)
	if err != nil {
		return err
	}
	for _, a := range aps {
		if a.Answer != "" {
			continue
		}
		if _, err := e.closeApproval(ctx, a, workflows.AnswerCancelled, "", nil, now); err != nil {
			return err
		}
	}
	for _, sr := range recs {
		// Waits, step records and retries that wait for their time end with
		// the run; an attempt that runs is ended by its goroutine.
		open := sr.Status == workflows.StatusWaiting ||
			(sr.Item == workflows.StepRecord && sr.Status == workflows.StatusRunning) ||
			(sr.Status == workflows.StatusFailed && !sr.Deadline.IsZero())
		if !open {
			continue
		}
		sr.Status, sr.Deadline, sr.Ended = workflows.StatusStopped, time.Time{}, now
		if err := e.o.Store.UpdateStep(ctx, sr); err != nil {
			return err
		}
	}
	return nil
}

// Signal wakes a step that waits (node.Wait) with s: a chat finished, a
// person answered in a kind's own way. It is stored as an event of the
// run, so it reaches the leader wherever it is sent. The signal's Data is
// the kind's state, like Wait.Data: it must hold no content.
func (e *Engine) Signal(ctx context.Context, runID, stepID string, item int, s node.Signal) error {
	r, err := e.o.Store.GetRun(ctx, runID)
	if err != nil {
		return err
	}
	if r.Status.Finished() {
		return nil
	}
	sig := s
	e.emit(ctx, runID, EventSignal, stepID, EventData{Item: &item, Signal: &sig})
	e.Notify()
	return nil
}

// ErrEditNotKept is returned for edits of a run that keeps no content: the
// edited inputs could not be stored, so the step would run the old ones.
var ErrEditNotKept = errors.New("workflows: this run keeps no content, so its inputs cannot be edited")

// Answer answers the approval of a step. It reports false when someone
// answered first. Who may answer is the caller's check. edited replaces
// the step's inputs when the step lets the approver edit; it is content,
// so a run that keeps none refuses it (ErrEditNotKept).
func (e *Engine) Answer(ctx context.Context, approvalID, answer, by string, edited json.RawMessage) (bool, error) {
	if answer != workflows.AnswerApproved && answer != workflows.AnswerRejected {
		return false, fmt.Errorf("workflows: an answer is %q or %q", workflows.AnswerApproved, workflows.AnswerRejected)
	}
	a, err := e.o.Store.GetApproval(ctx, approvalID)
	if err != nil {
		return false, err
	}
	r, err := e.o.Store.GetRun(ctx, a.RunID)
	if err != nil {
		return false, err
	}
	if len(edited) > 0 {
		if _, ok := decodeValues(edited); !ok {
			return false, errors.New("workflows: the edited inputs are not a JSON object")
		}
		if !keeps(r) {
			return false, ErrEditNotKept
		}
	}
	if a.Answer != "" || r.Status.Finished() {
		return false, nil
	}
	ok, err := e.closeApproval(ctx, a, answer, by, edited, e.now())
	if err != nil || !ok {
		return ok, err
	}
	e.emit(ctx, a.RunID, EventApprovalAnswered, a.StepID, EventData{Item: itemPtr(a.Item), Approval: approvalID, Answer: answer, By: by})
	if a.Kind == workflows.ApprovalAgentCall {
		// The kind of the step waits for its call: wake it at once.
		e.emit(ctx, a.RunID, EventSignal, a.StepID, EventData{Item: itemPtr(a.Item), Signal: &node.Signal{Type: node.SignalAnswer}})
	}
	e.Notify()
	return true, nil
}

// env builds the Env of one step of a run.
//
// w is the version of the workflow that the step belongs to: its act grants
// and its start trigger go into the env.
func (e *Engine) env(w workflows.Workflow, r workflows.Run, stepID string, item int, event node.Values) node.Env {
	var env node.Env
	if e.o.Env != nil {
		env = e.o.Env(r)
	}
	env.Owner, env.Workflow, env.Run, env.Step, env.Item = r.Owner, r.WorkflowID, r.ID, stepID, item
	env.Grants, env.StartTrigger = slices.Clone(w.Acts), w.Start.TriggerID
	env.Key = IdemKey(r.ID, stepID, item)
	env.Event = event
	if env.Clock == nil {
		env.Clock = e.o.Clock
	}
	return env
}

// IdemKey is the idempotency key of a step of a run, the same on every
// attempt: wf:<run>:<step>:<item>.
func IdemKey(runID, stepID string, item int) string {
	return fmt.Sprintf("wf:%s:%s:%d", runID, stepID, item)
}
