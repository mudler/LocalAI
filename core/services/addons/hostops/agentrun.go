// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
)

// agent.run and agent.result: an add-on runs a saved agent that the person
// delegated to it, with the tools the person allowed for that agent. The host runs it as an
// unattended run of the person (AgentRunner); this file checks the
// delegation, the limits and the answer.

// Bounds of the agent runs. The two limits of a delegation are the runtime
// settings chats_addon_runs_per_hour and chats_addon_runs_at_once
// (DelegatedHost.RunLimits); these are the values without one, equal to the
// defaults of core/config, which this package cannot import.
const (
	// AgentRunsPerHour is how many runs one delegation may start in an hour.
	AgentRunsPerHour = 120
	// AgentRunsAtOnce is how many runs of one delegation may run at once.
	AgentRunsAtOnce = 4
	// agentWatchLimit bounds how long the host watches a run to post its
	// reply: longer than any run limit.
	agentWatchLimit = 2 * time.Hour
	agentPoll       = time.Second
)

// featureAgents is the feature the owner of a delegation needs for its runs.
const featureAgents = "agents"

// Errors of an AgentRunner.
var (
	// ErrAgentGone means the delegated agent was deleted or is no longer
	// the owner's.
	ErrAgentGone = errors.New("the delegated agent no longer exists")
	// ErrAgentPaused means the person paused the agent. The add-on reads the
	// code contract.HostAgentPaused.
	ErrAgentPaused = errors.New("the agent is paused; it runs again when the person resumes it")
	// ErrRunNotFound means there is no run of that ID for the delegation.
	ErrRunNotFound = errors.New("no such run")
)

// AgentRunStart is one run to start.
type AgentRunStart struct {
	Delegation string
	AddonID    string
	AgentID    string
	Input      string
	Data       json.RawMessage
	// Wait says the add-on declares contract.AgentRunWaitFeatureLevel: a run
	// that finds no free place of its agent waits in line. Without it the
	// start is refused at once.
	Wait bool
	// Key names the request of the add-on (its ID and the operation ID). A
	// runner that hands the start to another process uses it to start the run
	// once when the same request arrives twice.
	Key string
}

// AgentRunState is the state of a run. Status is empty while it runs, then
// one of contract.AgentRunDone, AgentRunFailed, AgentRunStopped.
type AgentRunState struct {
	// AgentID is the agent that ran.
	AgentID string
	Running bool
	Status  string
	Reply   string
	Reason  string
	// Waiting says the run waits for a free place of its agent, at Place in
	// line (1 is next). Running is true as well.
	Waiting bool
	Place   int
}

// AgentRunner runs the delegated agents.
type AgentRunner interface {
	// Start starts a run of the owner's agent and returns its ID.
	Start(ctx context.Context, owner string, in AgentRunStart) (string, error)
	// State reads a run that the delegation started.
	State(ctx context.Context, owner, delegation, runID string) (AgentRunState, error)
	// AgentName names the owner's agent; false when it no longer exists.
	// Tools lists the tools that the person ticked and that a run of the
	// agent would have now.
	Tools(ctx context.Context, owner, delegation, agentID string) ([]contract.DelegationTool, error)
	// An error is a failure to ask (no frontend answered): it is not "the agent
	// is gone", and the caller must not read it as such.
	AgentName(ctx context.Context, owner, agentID string) (name string, found bool, err error)
	// Going counts the runs of the delegation that have not ended, from the
	// record of the runs: also those another process started, or this one
	// before a restart.
	Going(ctx context.Context, owner, delegation string) (int, error)
}

// AgentLimiter is an AgentRunner that can say the limit of runs at once that the
// owner set on an agent (zero for none). delegation.get tells it to the add-on
// as DelegationAgentRef.RunsAtOnce; the host applies it itself, whoever starts a
// run.
type AgentLimiter interface {
	AgentRunsAtOnce(ctx context.Context, owner, agentID string) (int, error)
}

// AgentScoper is an AgentRunner that can say which resources of an add-on a
// saved agent may use (contract.AgentScopeFeatureLevel). The limit is nil when
// the agent has none for that add-on. delegation.get tells it to the add-on as
// DelegationAgentRef.Limit, and connector.notify uses it to pick the
// connections whose agent lists a resource.
type AgentScoper interface {
	AgentLimit(ctx context.Context, owner, agentID, addonID string) (*contract.AgentLimit, error)
}

// agentRuns counts the starts of the delegations on this process.
type agentRuns struct {
	started map[string][]time.Time // delegation -> starts in the last hour
	// admitting holds one lock per delegation that has a start in progress:
	// the count, the admission and the start of one delegation happen one
	// at a time on this process.
	admitting map[string]*admitLock
}

// admitLock is the lock of the starts of one delegation, with the number of
// calls that hold or wait for it.
type admitLock struct {
	sync.Mutex
	users int
}

// lockAdmission takes the lock of the starts of the delegation. The returned
// func gives it back.
func (h *DelegatedHost) lockAdmission(id string) func() {
	h.mu.Lock()
	l := h.runs.admitting[id]
	if l == nil {
		l = &admitLock{}
		h.runs.admitting[id] = l
	}
	l.users++
	h.mu.Unlock()
	l.Lock()
	return func() {
		l.Unlock()
		h.mu.Lock()
		if l.users--; l.users == 0 {
			delete(h.runs.admitting, id)
		}
		h.mu.Unlock()
	}
}

// startRun counts the runs of the delegation, admits one start against the
// limits and starts it, or refuses it. The runs at once are counted from the
// record of the runs, so a run holds its place until it has ended, whatever
// this process knows of it. The count, the admission and the start are one
// step per delegation: they run under the lock of the delegation's starts,
// so the next count sees the run.
//
// A run of an add-on that takes runs that wait (waits) may be kept in line by
// the host until its agent has a free place. Such a run counts against the
// hourly limit when it starts, not when it is asked for: the start is recorded
// when the run first leaves the line.
func (h *DelegatedHost) startRun(ctx context.Context, owner, id string, now time.Time, waits bool, start func() (string, error)) (string, error) {
	unlock := h.lockAdmission(id)
	defer unlock()
	going, err := h.Agents.Going(ctx, owner, id)
	if err != nil {
		// Fail closed: a run that cannot be counted does not start.
		return "", &refusal{"the runs of this add-on cannot be counted now; try again later"}
	}
	if err := h.countStart(id, going, now, !waits); err != nil {
		return "", err
	}
	run, err := start()
	if errors.Is(err, ErrAgentPaused) && !waits {
		// An add-on asks again while the agent is paused: that must not use
		// up its starts of the hour.
		h.forgetStart(id, now)
	}
	if err != nil {
		return "", agentErr(err)
	}
	if waits {
		h.recordStartWhenGoing(owner, id, run, now)
	}
	return run, nil
}

// recordStartWhenGoing records the start of a run that may wait for the hourly
// limit: at once when it is going, or when it leaves the line. A run that never
// starts (it gave up, or was stopped waiting) is never counted.
func (h *DelegatedHost) recordStartWhenGoing(owner, id, run string, asked time.Time) {
	st, err := h.Agents.State(context.Background(), owner, id, run)
	if err == nil && !st.Waiting {
		h.recordStart(id, asked)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentWatchLimit)
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case <-h.closed():
				return
			case <-time.After(agentPoll):
			}
			st, err := h.Agents.State(ctx, owner, id, run)
			switch {
			case errors.Is(err, ErrRunNotFound):
				return
			case err != nil || st.Waiting:
				continue
			case !st.Running && st.Status == contract.AgentRunFailed:
				return // gave up waiting: it never started
			}
			h.recordStart(id, h.now())
			return
		}
	}()
}

func (h *DelegatedHost) recordStart(id string, at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.runs.started[id] = append(h.runs.started[id], at)
}

// forgetStart takes back the start that countStart recorded at the time at.
func (h *DelegatedHost) forgetStart(id string, at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if i := slices.Index(h.runs.started[id], at); i >= 0 {
		h.runs.started[id] = slices.Delete(h.runs.started[id], i, i+1)
	}
}

// runLimits are the limits of one delegation that apply now. A value that is
// not positive is the default, never "no limit".
func (h *DelegatedHost) runLimits() (perHour, atOnce int) {
	if h.RunLimits != nil {
		perHour, atOnce = h.RunLimits()
	}
	if perHour <= 0 {
		perHour = AgentRunsPerHour
	}
	if atOnce <= 0 {
		atOnce = AgentRunsAtOnce
	}
	return perHour, atOnce
}

// countStart admits one start against the limits, or refuses it. A start counts
// against the hourly limit now when record is set; otherwise it is only checked
// and the caller records it later.
func (h *DelegatedHost) countStart(id string, going int, now time.Time, record bool) error {
	perHour, atOnce := h.runLimits()
	h.mu.Lock()
	defer h.mu.Unlock()
	kept := h.runs.started[id][:0]
	for _, t := range h.runs.started[id] {
		if now.Sub(t) < time.Hour {
			kept = append(kept, t)
		}
	}
	h.runs.started[id] = kept
	if len(kept) >= perHour {
		return &refusal{fmt.Sprintf("at most %d agent runs an hour", perHour)}
	}
	if going >= atOnce {
		return &refusal{fmt.Sprintf("at most %d agent runs at once; wait for one to end", atOnce)}
	}
	if record {
		kept = append(kept, now)
	}
	h.runs.started[id] = kept
	return nil
}

func (h *DelegatedHost) agentsOn() error {
	if h.Agents == nil || h.AgentsOff != "" {
		msg := h.AgentsOff
		if msg == "" {
			msg = "this server runs no agents"
		}
		return &refusal{msg}
	}
	return nil
}

func agentErr(err error) error {
	switch {
	case errors.Is(err, ErrAgentGone):
		return &refusal{"the agent the person chose no longer exists"}
	case errors.Is(err, ErrRunNotFound):
		return fmt.Errorf("%w: no run of this add-on has that ID", errNotAllowed)
	}
	return err
}

func (h *DelegatedHost) agentRun(ctx context.Context, c Call) (json.RawMessage, error) {
	if err := h.agentsOn(); err != nil {
		return nil, err
	}
	var req contract.AgentRunRequest
	if err := decodeStrict(c.Arguments, &req); err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrBadRequest, err.Error())
	}
	d, err := h.resolve(ctx, c, req.Delegation)
	if err != nil {
		return nil, err
	}
	if err := h.owner(ctx, d, featureAgents); err != nil {
		return nil, err
	}
	var agentID string
	if req.AgentRole != "" {
		agentID, err = h.agentOfRole(ctx, c.AddonID, d, req.AgentRole)
	} else {
		agentID, err = h.pickAgent(ctx, d, req.AgentID)
	}
	if err != nil {
		return nil, err
	}
	name, ok, err := h.Agents.AgentName(ctx, d.UserID, agentID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, agentErr(ErrAgentGone)
	}
	var recipient NotifyBinding
	if req.Post {
		// Checked before the run starts, so a run is not wasted; checked
		// again when the reply is ready.
		if recipient, err = h.postable(ctx, d); err != nil {
			return nil, err
		}
	}
	waits := h.declared(ctx, c.AddonID).FeatureLevel >= contract.AgentRunWaitFeatureLevel
	run, err := h.startRun(ctx, d.UserID, d.ID, h.now(), waits, func() (string, error) {
		return h.Agents.Start(ctx, d.UserID, AgentRunStart{Delegation: d.ID, AddonID: c.AddonID, AgentID: agentID, Input: req.Input, Data: req.Data, Wait: waits, Key: c.AddonID + "/" + c.OperationID})
	})
	if err != nil {
		return nil, err
	}
	if req.Post {
		go h.watchRun(d.ID, d.UserID, c.AddonID, run, recipient)
	}
	xlog.Info("add-on agent run started", "addon", c.AddonID, "run", run)
	return h.runResult(ctx, d, name, run, req.WaitSeconds)
}

func (h *DelegatedHost) agentResult(ctx context.Context, c Call) (json.RawMessage, error) {
	if err := h.agentsOn(); err != nil {
		return nil, err
	}
	var req contract.AgentResultRequest
	if err := decodeStrict(c.Arguments, &req); err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrBadRequest, err.Error())
	}
	d, err := h.resolve(ctx, c, req.Delegation)
	if err != nil {
		return nil, err
	}
	return h.runResult(ctx, d, "", req.Run, req.WaitSeconds)
}

// agentOfRole is the delegated agent that the person gave a role the add-on
// declares now.
func (h *DelegatedHost) agentOfRole(ctx context.Context, addonID string, d delegations.Delegation, role string) (string, error) {
	if !slices.Contains(h.declared(ctx, addonID).Roles, role) {
		return "", fmt.Errorf("%w: agentRole is not one of the add-on's agentRoles", ErrBadRequest)
	}
	a, ok := d.AgentWithRole(role)
	if !ok {
		return "", &refusal{"the person gave no agent the role " + strconv.Quote(role)}
	}
	return a.Agent, nil
}

// pickAgent is the delegated agent a start is for. wanted must be one of
// them; it may be empty when there is only one, counting the agents that
// still exist, as delegation.get lists them. Every ID that is not one of them,
// whoever it belongs to and whether it exists, is refused alike.
func (h *DelegatedHost) pickAgent(ctx context.Context, d delegations.Delegation, wanted string) (string, error) {
	list := d.Agents()
	switch {
	case len(list) == 0:
		return "", &refusal{"the person chose no agent for this add-on"}
	case wanted == "" && len(list) == 1:
		return list[0].Agent, nil
	case wanted == "":
		var there []string
		for _, a := range list {
			_, ok, err := h.Agents.AgentName(ctx, d.UserID, a.Agent)
			if err != nil {
				return "", err
			}
			if ok {
				there = append(there, a.Agent)
			}
		}
		if len(there) == 1 {
			return there[0], nil
		}
		return "", fmt.Errorf("%w: the person chose several agents for this add-on; name one with agentId", ErrBadRequest)
	}
	if _, ok := d.AgentByID(wanted); !ok {
		return "", fmt.Errorf("%w: the agent is not one the person chose for this add-on", errNotAllowed)
	}
	return wanted, nil
}

// runResult reads the state of a run, waiting up to wait seconds for its end.
// agent is the name to report; when empty it is read from the run.
func (h *DelegatedHost) runResult(ctx context.Context, d delegations.Delegation, agent, run string, wait int) (json.RawMessage, error) {
	deadline := h.now().Add(time.Duration(wait) * time.Second)
	for {
		st, err := h.Agents.State(ctx, d.UserID, d.ID, run)
		if err != nil {
			return nil, agentErr(err)
		}
		if agent == "" {
			agent, _, _ = h.Agents.AgentName(ctx, d.UserID, st.AgentID)
		}
		if !st.Running || !h.now().Before(deadline) {
			out := contract.AgentRunResult{Delegation: d.ID, Run: run, Agent: agent, Status: contract.AgentRunRunning}
			if st.Waiting && st.Running {
				out.Status, out.Place = contract.AgentRunWaiting, st.Place
			}
			if !st.Running {
				out.Status, out.Reply, out.Reason = st.Status, st.Reply, st.Reason
			}
			return json.Marshal(out)
		}
		select {
		case <-ctx.Done():
			out := contract.AgentRunResult{Delegation: d.ID, Run: run, Agent: agent, Status: contract.AgentRunRunning}
			if st.Waiting {
				out.Status, out.Place = contract.AgentRunWaiting, st.Place
			}
			return json.Marshal(out)
		case <-time.After(agentPoll):
		}
	}
}

// postable checks that the delegation can carry the reply of a run.
func (h *DelegatedHost) postable(ctx context.Context, d delegations.Delegation) (NotifyBinding, error) {
	if err := h.owner(ctx, d, featureConnectors); err != nil {
		return NotifyBinding{}, err
	}
	b, err := h.binding(ctx, d)
	if err != nil {
		return NotifyBinding{}, err
	}
	if !b.Enabled {
		return NotifyBinding{}, &refusal{"the chosen connection is turned off"}
	}
	if b.NotifyChat == "" {
		return NotifyBinding{}, &refusal{NoNotifyChatText}
	}
	return b, nil
}

// watchRun follows a run to its end on this process and sends the reply to
// the delegated connection. A read that fails is tried again: only a
// definite end counts. The delegation is read again at the end, so a
// delegation that was taken back or changed gets no message.
func (h *DelegatedHost) watchRun(delegation, owner, addonID, run string, recipient NotifyBinding) {
	ctx, cancel := context.WithTimeout(context.Background(), agentWatchLimit)
	defer cancel()
	var st AgentRunState
	for {
		var err error
		st, err = h.Agents.State(ctx, owner, delegation, run)
		if errors.Is(err, ErrRunNotFound) {
			return // deleted
		}
		if err == nil && !st.Running {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-h.closed():
			return
		case <-time.After(agentPoll):
		}
	}
	if st.Status != contract.AgentRunDone || st.Reply == "" {
		return
	}
	d, ok, err := h.Store.ByID(ctx, delegation)
	if err != nil || !ok || d.AddonID != addonID || d.UserID != owner {
		return
	}
	b, err := h.postable(ctx, d)
	if err != nil {
		xlog.Info("add-on agent run: the reply was not sent", "addon", addonID, "run", run, "reason", err.Error())
		return
	}
	if b.ID != recipient.ID || b.NotifyChat != recipient.NotifyChat || b.AgentID != recipient.AgentID || b.Kind != recipient.Kind {
		return
	}
	if !h.allow(d.ID, h.now()) {
		xlog.Info("add-on agent run: the reply was not sent", "addon", addonID, "run", run, "reason", "message limit")
		return
	}
	text := []rune(st.Reply)
	if len(text) > contract.MaxNotifyText {
		text = append(text[:contract.MaxNotifyText-1], '…')
	}
	if _, _, err := h.Post(ctx, NotifyPost{Binding: b, Text: string(text), Check: func(ctx context.Context) bool {
		return h.NotificationAllowed(ctx, delegations.Action{Delegation: d.ID, AddonID: addonID, UserID: owner, Binding: b.ID, Chat: b.NotifyChat, Route: &delegations.NotificationRoute{Kind: b.Kind, AgentID: b.AgentID}})
	}}); err != nil {
		xlog.Warn("add-on agent run: could not send the reply", "addon", addonID, "run", run, "error", err)
	}
}

func (h *DelegatedHost) closed() <-chan struct{} {
	if h.Done == nil {
		return nil
	}
	return h.Done
}
