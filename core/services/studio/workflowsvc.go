package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/engine"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/agent"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/start"
	"github.com/mudler/LocalAI/core/services/studio/workflows/store"
)

// The workflows of the chats: automations with more than one step. A
// workflow starts from a trigger (the trigger keeps its guards and hands its
// event to the engine instead of opening a chat), or by hand.
//
// State mode: single-runner for the engine, shared through the store for
// everything else. Every frontend builds a Workflows host on the same store:
// any of them saves, starts, stops, answers and follows runs, and takes the
// give_result of an agent. Only the frontend that leads the triggers (the
// same lock) advances the runs. A notice on the bus wakes the followers and
// the leader on every frontend.

// WorkflowRunPrefix starts the id of every run of a workflow. A trigger run
// that started a workflow keeps the id of that run where a chat run keeps
// its chat, so the trigger host can tell the two apart.
const WorkflowRunPrefix = "wfr_"

// workflowsBusKey is the control key of the notices of the runs.
const workflowsBusKey = "workflows"

var (
	// ErrWorkflowsOff means the server has no workflows.
	ErrWorkflowsOff = errors.New("studio: workflows are not available on this server")
	// ErrWorkflowNotFound is returned for a workflow or run that does not
	// exist or is not the caller's.
	ErrWorkflowNotFound = errors.New("studio: workflow not found")
	// ErrBadWorkflow is returned for a workflow the request cannot save.
	ErrBadWorkflow = errors.New("studio: invalid workflow")
)

// WorkflowOptions configure the workflows host.
type WorkflowOptions struct {
	// Store keeps the workflows and their runs. Required.
	Store store.Store
	// Lead says whether this frontend advances the runs now; nil: always.
	// A cluster passes the leadership of the trigger host.
	Lead func(ctx context.Context) bool
	// CallAddon runs one tool of an add-on as the owner, outside any chat,
	// and returns its result as JSON. Nil: add-on steps cannot run.
	CallAddon func(ctx context.Context, owner, addonID, tool string, args json.RawMessage, key string) (json.RawMessage, error)
	// Extract runs the model call of a JSON Extractor step, constrained to
	// its schema. Nil: extractor steps cannot run.
	Extract func(ctx context.Context, r node.ExtractRequest) (string, error)
	// Decide runs a native decision call on the named model for a Decision
	// step. Nil: decision steps cannot run.
	Decide func(ctx context.Context, model string, req *schema.SystemOneRequest) (*schema.SystemOneResponse, error)
	// ApprovalsOff reports the server switch that turns the approvals off,
	// also of the steps that asked for one. Nil: never off.
	ApprovalsOff func() bool
	Clock        node.Clock
	Tick         time.Duration
	Logger       *slog.Logger
}

// Workflows is the workflows host of the chats.
type Workflows struct {
	svc *Service
	o   WorkflowOptions
	eng *engine.Engine
	// kinds are the kinds of step of this host.
	kinds *node.Registry
	log   *slog.Logger

	mu sync.Mutex
	// tests holds what give_result gave in the chats of "Test a step",
	// which belong to no run. Per instance: a test waits on the frontend
	// that started it, and its chat runs there.
	tests     map[string]node.Values
	cancelBus func()
	done      chan struct{}
	once      sync.Once
	wg        sync.WaitGroup
}

// NewWorkflows builds the workflows host. Run starts its loop.
func NewWorkflows(svc *Service, o WorkflowOptions) (*Workflows, error) {
	if svc == nil || o.Store == nil {
		return nil, errors.New("studio: the workflows host needs a service and a store")
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	w := &Workflows{svc: svc, o: o, log: o.Logger, tests: map[string]node.Values{}, done: make(chan struct{})}
	rules := engine.Rules{Off: o.ApprovalsOff}
	w.kinds = nodes.Registry()
	eng, err := engine.New(engine.Options{
		Store: o.Store, Kinds: w.kinds, Policy: rules, Clock: o.Clock, Tick: o.Tick, Lead: o.Lead,
		Env: w.env, Notice: w.notice, Ended: w.ended, NewID: newWorkflowRunID, Approval: w.approvalChanged,
	})
	if err != nil {
		return nil, err
	}
	w.eng = eng
	if svc.bus != nil {
		w.cancelBus = svc.bus.OnControl(workflowsBusKey, func(m ControlMsg) {
			if m.WorkflowRun != "" {
				w.eng.Wake(m.WorkflowRun)
			}
		})
	}
	return w, nil
}

func newWorkflowRunID() string { return WorkflowRunPrefix + newID() }

// IsWorkflowRun tells whether the chat id of a trigger run is the id of a
// workflow run.
func IsWorkflowRun(chatID string) bool { return strings.HasPrefix(chatID, WorkflowRunPrefix) }

// SetWorkflows gives the service its workflows host; call it once, before
// the trigger host runs.
func (s *Service) SetWorkflows(w *Workflows) { s.workflows = w }

// Workflows is the workflows host, or nil when the server has none.
func (s *Service) Workflows() *Workflows { return s.workflows }

// Engine is the engine of the host.
func (w *Workflows) Engine() *engine.Engine { return w.eng }

// Store is the store of the host.
func (w *Workflows) Store() store.Store { return w.o.Store }

// Run advances the runs while this frontend leads, until ctx ends or Close.
func (w *Workflows) Run(ctx context.Context) { w.eng.Run(ctx) }

// Close stops the host. The runs stay in the store for the next leader.
func (w *Workflows) Close() {
	w.once.Do(func() {
		// Under the lock of sendTurn: no turn is added once Wait may run.
		w.mu.Lock()
		defer w.mu.Unlock()
		close(w.done)
	})
	if w.cancelBus != nil {
		w.cancelBus()
	}
	w.eng.Close()
	w.wg.Wait()
}

// notice is the engine's Notice: it wakes the followers and the leader of
// the run on every frontend.
func (w *Workflows) notice(runID string) {
	if w.svc.bus != nil {
		w.svc.bus.Control(workflowsBusKey, ControlMsg{WorkflowRun: runID})
	}
}

// ended is the engine's Ended: the run of the start trigger ends with the
// run of the workflow.
func (w *Workflows) ended(ctx context.Context, r workflows.Run) {
	if r.TriggerRunID == "" || w.svc.triggers == nil {
		return
	}
	w.svc.triggers.finishWorkflowRun(ctx, r)
	// Events that merged into the trigger run after the start are gone too.
	w.clearTriggerPayload(ctx, r.TriggerRunID)
}

// --- the start hook of the triggers -------------------------------------------

// workflowOf finds the workflow that a trigger starts. ok is false when the
// trigger starts none.
func (w *Workflows) workflowOf(ctx context.Context, t triggers.Trigger) (workflows.Workflow, bool, error) {
	list, err := w.o.Store.ListWorkflows(ctx, t.Owner)
	if err != nil {
		return workflows.Workflow{}, false, err
	}
	for _, wf := range list {
		if wf.Start.TriggerID == t.ID {
			return wf, true, nil
		}
	}
	return workflows.Workflow{}, false, nil
}

// startsOnMove reports whether the workflow of the watch t is on and its
// start takes the moves of the time of an item.
func (w *Workflows) startsOnMove(ctx context.Context, t triggers.Trigger) (bool, error) {
	wf, ok, err := w.workflowOf(ctx, t)
	if err != nil || !ok || !wf.Enabled {
		return false, err
	}
	for _, s := range wf.Steps {
		if s.Kind != start.Kind {
			continue
		}
		var c start.Config
		if len(s.Config) > 0 {
			if err := json.Unmarshal(s.Config, &c); err != nil {
				return false, err
			}
		}
		return c.Moved, nil
	}
	return false, nil
}

// reasonWorkflowOff is the reason of a trigger run skipped because its
// workflow is off.
const reasonWorkflowOff = "its workflow is turned off"

// reasonTooManyHops is the reason of a trigger run skipped because the
// event that started it comes from too many automations and add-ons that
// reacted to one another.
const reasonTooManyHops = "too many automations started one another"

// startFromTrigger hands a run of a trigger to the engine and returns the id
// of the workflow run.
func (w *Workflows) startFromTrigger(ctx context.Context, wf workflows.Workflow, t triggers.Trigger, run triggers.Run) (string, error) {
	if err := w.svc.admitMutation(); err != nil {
		return "", err
	}
	r, err := w.eng.Start(ctx, engine.StartRequest{WorkflowID: wf.ID, Input: StartInput(t, run), TriggerRunID: run.ID, Trace: run.Trace, Hops: run.Hops})
	switch {
	case errors.Is(err, engine.ErrOff):
		return "", &triggers.SkipError{Reason: reasonWorkflowOff}
	case errors.Is(err, engine.ErrTooManyHops):
		return "", &triggers.SkipError{Reason: reasonTooManyHops}
	case err != nil:
		return "", errors.New(triggers.CutReason("could not start the workflow: " + err.Error()))
	}
	// The workflow run holds the received data now, under the workflow's
	// own retention (KeepDetails): the trigger run keeps none, so a body
	// does not outlive "don't keep" for the 30 days of the trigger runs.
	w.clearTriggerPayload(ctx, run.ID)
	return r.ID, nil
}

// clearTriggerPayload empties the payload of a trigger run that started a
// workflow.
func (w *Workflows) clearTriggerPayload(ctx context.Context, runID string) {
	h := w.svc.triggers
	if h == nil || runID == "" {
		return
	}
	if err := h.o.Store.ClearRunPayload(context.WithoutCancel(ctx), runID); err != nil && !errors.Is(err, triggers.ErrNotFound) {
		w.log.Warn("studio: could not clear the data of a trigger run", "run", runID, "error", err)
	}
}

// StartInput is the object that a run of a trigger delivers to its
// workflow: the event's JSON object as it is, any other JSON value as
// {"body": value}, a text that is not JSON as {"body": text}; a schedule
// gives {time, schedule} and a file {path, name}.
func StartInput(t triggers.Trigger, run triggers.Run) map[string]any {
	switch t.Kind {
	case triggers.KindSchedule:
		return map[string]any{"time": run.Due.UTC().Format(time.RFC3339), "schedule": t.Schedule}
	case triggers.KindFile:
		name := run.File
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		return map[string]any{"path": run.File, "name": name}
	}
	if strings.TrimSpace(run.Payload) == "" {
		return map[string]any{}
	}
	doc, err := triggers.DecodePayload([]byte(run.Payload))
	if err != nil {
		return map[string]any{"body": run.Payload}
	}
	if m, ok := doc.(map[string]any); ok {
		return m
	}
	return map[string]any{"body": doc}
}

// running tells whether a workflow run has not finished.
func (w *Workflows) running(ctx context.Context, runID string) bool {
	r, err := w.o.Store.GetRun(ctx, runID)
	return err == nil && !r.Status.Finished()
}

// --- owner checks ---------------------------------------------------------------

// own reads a workflow of user.
func (w *Workflows) own(ctx context.Context, user, id string) (workflows.Workflow, error) {
	wf, err := w.o.Store.GetWorkflow(ctx, id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && wf.Owner != principal(user)) {
		return workflows.Workflow{}, ErrWorkflowNotFound
	}
	return wf, err
}

// ownRun reads a run of user.
func (w *Workflows) ownRun(ctx context.Context, user, id string) (workflows.Run, error) {
	r, err := w.o.Store.GetRun(ctx, id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && r.Owner != principal(user)) {
		return workflows.Run{}, ErrWorkflowNotFound
	}
	return r, err
}

// --- the API --------------------------------------------------------------------

// ListWorkflows lists the workflows of user.
func (w *Workflows) ListWorkflows(ctx context.Context, user string) ([]workflows.Workflow, error) {
	return w.o.Store.ListWorkflows(ctx, principal(user))
}

// GetWorkflow reads a workflow of user with its problems.
func (w *Workflows) GetWorkflow(ctx context.Context, user, id string) (workflows.Workflow, []engine.Problem, error) {
	wf, err := w.own(ctx, user, id)
	if err != nil {
		return wf, nil, err
	}
	return wf, w.eng.Check(ctx, wf), nil
}

// CheckWorkflow checks a workflow of user as SaveWorkflow would store it,
// and stores nothing. A wf with an ID must be a workflow of user; it keeps
// whether that one is on.
func (w *Workflows) CheckWorkflow(ctx context.Context, user string, wf workflows.Workflow) (workflows.Workflow, []engine.Problem, error) {
	wf.Owner, wf.Enabled = principal(user), false
	if wf.ID != "" {
		old, err := w.own(ctx, user, wf.ID)
		if err != nil {
			return workflows.Workflow{}, nil, err
		}
		wf.Enabled, wf.Version = old.Enabled, old.Version
	}
	return wf, w.eng.Check(ctx, wf), nil
}

// SaveWorkflow creates (empty ID) or replaces a workflow of user. version is
// the version the caller read (0 to create). A new workflow is off and
// keeps run details for engine.DefaultKeepDetails unless it says otherwise.
func (w *Workflows) SaveWorkflow(ctx context.Context, user string, wf workflows.Workflow, version int) (workflows.Workflow, []engine.Problem, error) {
	p := principal(user)
	if strings.TrimSpace(wf.Name) == "" || len(wf.Name) > 200 {
		return workflows.Workflow{}, nil, fmt.Errorf("%w: the name must have 1 to 200 characters", ErrBadWorkflow)
	}
	if len(wf.Description) > 2000 {
		return workflows.Workflow{}, nil, fmt.Errorf("%w: the description is longer than 2000 characters", ErrBadWorkflow)
	}
	if !slices.Contains(engine.KeepChoices, wf.KeepDetails) {
		return workflows.Workflow{}, nil, fmt.Errorf("%w: the details are kept for none, 1, 7 or 30 days", ErrBadWorkflow)
	}
	for _, a := range wf.Acts {
		if !strings.HasPrefix(a, "act.") || len(a) > 128 {
			return workflows.Workflow{}, nil, fmt.Errorf("%w: %q is not an act grant", ErrBadWorkflow, a)
		}
	}
	triggerOn := false
	if id := wf.Start.TriggerID; id != "" {
		on, err := w.checkTrigger(ctx, p, id, wf.ID)
		if err != nil {
			return workflows.Workflow{}, nil, err
		}
		triggerOn = on
	}
	if wf.ProjectID != "" {
		if ps := w.svc.d.Projects; ps == nil {
			return workflows.Workflow{}, nil, fmt.Errorf("%w: projects are not available on this server", ErrBadWorkflow)
		} else if _, err := ps.Get(ctx, p, wf.ProjectID); err != nil {
			return workflows.Workflow{}, nil, fmt.Errorf("%w: no project %q of yours", ErrBadWorkflow, wf.ProjectID)
		}
	}
	if wf.ID == "" {
		wf.ID = "wf_" + newID()
		wf.Enabled = false
		version = 0
		// A trigger that is on would skip its events behind a new workflow
		// that is off: the workflow takes over turned on, in this one save,
		// or nothing is stored and the trigger goes on as it was.
		if triggerOn {
			wf.Owner = p
			if ps := w.eng.Check(ctx, wf); len(ps) > 0 {
				return workflows.Workflow{}, ps, &engine.ProblemsError{Problems: ps}
			}
			wf.Enabled = true
		}
	} else {
		old, err := w.own(ctx, user, wf.ID)
		if err != nil {
			return workflows.Workflow{}, nil, err
		}
		wf.Created, wf.Enabled = old.Created, old.Enabled
	}
	wf.Owner, wf.Version = p, version
	return w.eng.Save(ctx, wf)
}

// checkTrigger checks that a trigger is the owner's and starts no other
// workflow, and tells whether it is on.
func (w *Workflows) checkTrigger(ctx context.Context, owner, triggerID, self string) (bool, error) {
	if w.svc.triggers == nil {
		return false, fmt.Errorf("%w: triggers are off on this server", ErrBadWorkflow)
	}
	t, err := w.svc.triggers.o.Store.GetTrigger(ctx, triggerID)
	if err != nil || t.Owner != owner {
		return false, fmt.Errorf("%w: no trigger %q of yours", ErrBadWorkflow, triggerID)
	}
	if other, ok, err := w.workflowOf(ctx, t); err != nil {
		return false, err
	} else if ok && other.ID != self {
		return false, fmt.Errorf("%w: the trigger already starts the workflow %q", ErrBadWorkflow, other.Name)
	}
	return t.Enabled, nil
}

// DeleteWorkflow removes a workflow of user with its runs. Its runs that go
// on are stopped first.
func (w *Workflows) DeleteWorkflow(ctx context.Context, user, id string) error {
	if _, err := w.own(ctx, user, id); err != nil {
		return err
	}
	runs, err := w.o.Store.ListRuns(ctx, id, 0)
	if err != nil {
		return err
	}
	for _, r := range runs {
		if !r.Status.Finished() {
			if err := w.eng.Stop(ctx, r.ID); err != nil {
				return err
			}
		}
	}
	return w.o.Store.DeleteWorkflow(ctx, id)
}

// EnableWorkflow turns a workflow of user on or off.
func (w *Workflows) EnableWorkflow(ctx context.Context, user, id string, on bool) error {
	if _, err := w.own(ctx, user, id); err != nil {
		return err
	}
	return w.eng.Enable(ctx, id, on)
}

// RunWorkflow starts a run of a workflow of user by hand, with input as the
// received data. It may run a workflow that is off.
func (w *Workflows) RunWorkflow(ctx context.Context, user, id string, input map[string]any) (workflows.Run, error) {
	if err := w.svc.admitMutation(); err != nil {
		return workflows.Run{}, err
	}
	if _, err := w.own(ctx, user, id); err != nil {
		return workflows.Run{}, err
	}
	return w.eng.Start(ctx, engine.StartRequest{WorkflowID: id, Input: input, StartedBy: principal(user)})
}

// WorkflowRuns lists the runs of a workflow of user, newest first.
func (w *Workflows) WorkflowRuns(ctx context.Context, user, id string, limit int) ([]workflows.Run, error) {
	if _, err := w.own(ctx, user, id); err != nil {
		return nil, err
	}
	return w.o.Store.ListRuns(ctx, id, limit)
}

// WorkflowRun reads a run of user with the records of its steps. The record
// of outputs given from outside is left out: it is not an attempt.
func (w *Workflows) WorkflowRun(ctx context.Context, user, runID string) (workflows.Run, []workflows.StepRun, error) {
	r, err := w.ownRun(ctx, user, runID)
	if err != nil {
		return r, nil, err
	}
	recs, err := w.o.Store.StepRuns(ctx, runID)
	if err != nil {
		return r, nil, err
	}
	out := recs[:0]
	for _, sr := range recs {
		if sr.Attempt != engine.GivenAttempt {
			out = append(out, sr)
		}
	}
	return r, out, nil
}

// StopWorkflowRun stops a run of user.
func (w *Workflows) StopWorkflowRun(ctx context.Context, user, runID string) error {
	if _, err := w.ownRun(ctx, user, runID); err != nil {
		return err
	}
	return w.eng.Stop(ctx, runID)
}

// FollowWorkflowRun follows the events of a run of user after the seq after.
func (w *Workflows) FollowWorkflowRun(ctx context.Context, user, runID string, after int64) (*engine.Follower, error) {
	if _, err := w.ownRun(ctx, user, runID); err != nil {
		return nil, err
	}
	return w.eng.Follow(runID, after), nil
}

// TestWorkflowStep runs the test of one step of a workflow of user, with in
// as its inputs, or with the inputs of its last run or the examples of its
// fields when in is nil. It writes nothing to a run.
func (w *Workflows) TestWorkflowStep(ctx context.Context, user, id, stepID string, in node.Values) (node.Result, error) {
	wf, err := w.own(ctx, user, id)
	if err != nil {
		return node.Result{}, err
	}
	if in == nil {
		if in, err = w.eng.TestInputs(ctx, wf, stepID); err != nil {
			return node.Result{}, err
		}
	}
	return w.eng.TestStep(ctx, wf, stepID, in)
}

// --- the agent chats ------------------------------------------------------------

// testRun is the id of the run that engine.TestStep gives a step.
const testRun = "test"

// agentOrigin is the OriginID of the chat of an agent step: the run, the
// step and the item.
func agentOrigin(run, step string, item int) string { return fmt.Sprintf("%s/%s/%d", run, step, item) }

// parseAgentOrigin reads an agentOrigin.
func parseAgentOrigin(id string) (run, step string, item int, ok bool) {
	i, j := strings.Index(id, "/"), strings.LastIndex(id, "/")
	if i <= 0 || j <= i+1 {
		return "", "", 0, false
	}
	if _, err := fmt.Sscanf(id[j+1:], "%d", &item); err != nil {
		return "", "", 0, false
	}
	return id[:i], id[i+1 : j], item, true
}

// superviseAgent signals the step when the turn of its chat ends, so the
// step does not wait for its next look at the chat.
func (w *Workflows) superviseAgent(owner, chatID string, turn node.AgentTurn, events <-chan session.Event, cancel func()) {
	defer w.wg.Done()
	defer cancel()
	end := w.svc.awaitTurn(owner, chatID, events, agent.MaxLimit, w.done)
	if end.How == TurnAbandoned || turn.Run == testRun {
		return
	}
	ctx, stop := context.WithTimeout(context.Background(), finishTimeout)
	defer stop()
	if err := w.eng.Signal(ctx, turn.Run, turn.Step, turn.Item, node.Signal{Type: node.SignalDone}); err != nil {
		w.log.Warn("studio: could not signal the end of an agent step", "run", turn.Run, "step", turn.Step, "error", err)
	}
}
