package studio

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
)

// Runs of a saved agent at once. A run is a turn of a chat of the agent, from
// any origin: a person's message, a trigger, a connector, a job or an add-on.
// Two limits hold for it: the agent's own (agents.Agent.RunsAtOnce) and the
// server's (Deps.AgentRunsAtOnce, the setting chats_agent_runs_at_once). The
// count is the number of claimed turns in the store, so every frontend sees the
// same number and the claim itself is checked against the limits in one step
// (store.Store.ClaimTurnFor); there is no count in the memory of a process.
//
// A run that finds no free place waits in the line of the agent: its message is
// kept as a waiting message of the chat, and the chat is entered in the line in
// the store. When a run ends, or on the timer of the reaper, the oldest waiting
// chats are started in turn, by whichever frontend sees the free place. At most
// waitingRunsMax runs wait for one agent, and a place in the line lapses after
// agentWaitTimeout.

// waitingRunsMax is how many runs may wait for one agent. A new run past it is
// refused with ErrAgentQueueFull.
var waitingRunsMax = newWaitKnob(10)

// agentWaitTimeout is how long a run waits for a free place before it is given
// up.
var agentWaitTimeout = newWaitKnob(30 * time.Minute)

// ErrAgentQueueFull means the run did not start and was not queued: as many
// runs wait for the agent as may. The error wraps this sentinel and its text
// after it is plain and names the agent.
var ErrAgentQueueFull = errors.New("studio: the line of the agent is full")

// WaitView is the place of a chat in the line of its agent.
type WaitView struct {
	// Agent is the ID and AgentName the name of the agent the chat waits for.
	Agent, AgentName string
	// Place is the place in line, 1 for the next one to start. Zero when the
	// wait has lapsed.
	Place int
	// Since is when the chat joined the line.
	Since time.Time
	// Going and Limit are the runs that hold a place now and the limit that
	// holds the chat back. Scope is "agent" when the limit is the agent's own
	// and "server" when it is the server's.
	Going, Limit int
	Scope        string
	// TimedOut says the chat waited longer than the timeout and no longer
	// holds a place; its message is still kept.
	TimedOut bool
	// Timeout is the longest wait.
	Timeout time.Duration
}

// WaitScopeAgent and WaitScopeServer say which limit holds a run back.
const (
	WaitScopeAgent  = "agent"
	WaitScopeServer = "server"
)

// runLimitsOf reads the limits that hold for a turn of the chat. A chat with no
// agent has none.
func (s *Service) runLimitsOf(ctx context.Context, p string, rec session.ChatRecord) (store.RunLimits, agents.Agent) {
	if rec.AgentID == "" || s.d.Agents == nil || rec.Kind == session.KindSubAgent {
		return store.RunLimits{}, agents.Agent{}
	}
	ag, err := s.d.Agents.Get(ctx, p, rec.AgentID)
	if errors.Is(err, agents.ErrNotFound) {
		ag, err = s.d.Agents.GetShared(ctx, rec.AgentID)
	}
	if err != nil {
		// A deleted agent: the server limit alone holds, on its id.
		ag = agents.Agent{ID: rec.AgentID}
	}
	server := s.serverRunsAtOnce()
	own := ag.RunsAtOnce
	if server > 0 && own > server {
		own = server // the lower number wins when the server's limit went down
	}
	return store.RunLimits{Agent: rec.AgentID, AgentAtOnce: own, ServerAtOnce: server}, ag
}

// claimTurn claims a turn of the chat. It is Store.ClaimTurn with the limits of
// runs at once of the chat's agent, and returns store.ErrAgentBusy when the
// agent has no free place. The caller holds the lock of the chat.
func (s *Service) claimTurn(ctx context.Context, p, conv, runID string) error {
	if s.d.Agents == nil {
		return s.d.Store.ClaimTurn(ctx, p, conv, runID)
	}
	rec, err := s.getChatRaw(ctx, p, conv)
	if err != nil {
		return err
	}
	if err := s.refusePaused(ctx, p, rec.AgentID); err != nil {
		// A turn that is running takes what arrives for it: that is not a
		// new run.
		if info, terr := s.d.Store.Turn(ctx, p, conv); errors.Is(err, ErrAgentPaused) && terr == nil && info.Running {
			return store.ErrTurnRunning
		}
		return err
	}
	l, _ := s.runLimitsOf(ctx, p, rec)
	return s.d.Store.ClaimTurnFor(ctx, p, conv, runID, l)
}

// joinLine puts the chat in the line of its agent. It returns
// ErrAgentQueueFull when the line is full.
func (s *Service) joinLine(ctx context.Context, p, conv string) error {
	rec, err := s.getChatRaw(ctx, p, conv)
	if err != nil {
		return err
	}
	_, ag := s.runLimitsOf(ctx, p, rec)
	max := int(waitingRunsMax.get())
	_, err = s.d.Store.JoinWaitLine(ctx, p, conv, rec.AgentID, max, agentWaitTimeout.get())
	if errors.Is(err, store.ErrWaitLineFull) {
		name := ag.Name
		if name == "" {
			name = "this agent"
		}
		return fmt.Errorf("%w: %d runs of %s are already waiting for a free place. Try again when one ends", ErrAgentQueueFull, max, name)
	}
	return err
}

// AgentWait says where the chat stands in the line of its agent, or nil when it
// is not in a line.
func (s *Service) AgentWait(ctx context.Context, user, conv string) (*WaitView, error) {
	p := principal(user)
	rec, err := s.getChatRaw(ctx, p, conv)
	if err != nil {
		return nil, err
	}
	if rec.AgentID == "" || s.d.Agents == nil {
		return nil, nil
	}
	line, err := s.d.Store.WaitLine(ctx, rec.AgentID)
	if err != nil {
		return nil, err
	}
	timeout := agentWaitTimeout.get()
	now := s.now()
	v := &WaitView{Agent: rec.AgentID, Timeout: timeout}
	found := false
	place := 0
	for _, w := range line {
		lapsed := timeout > 0 && now.Sub(w.Since) >= timeout
		if w.ChatID == conv && w.Principal == p {
			found, v.Since, v.TimedOut = true, w.Since, lapsed
		}
		if !lapsed && !found {
			place++
		}
	}
	if !found {
		return nil, nil
	}
	if !v.TimedOut {
		v.Place = place + 1
	}
	v.Going, v.Limit, v.Scope, v.AgentName = s.limitState(ctx, p, rec)
	return v, nil
}

// limitState says which limit holds the runs of the chat's agent back and how
// many runs hold a place against it: the agent's own limit when it is reached,
// the server's otherwise.
func (s *Service) limitState(ctx context.Context, p string, rec session.ChatRecord) (going, limit int, scope, name string) {
	l, ag := s.runLimitsOf(ctx, p, rec)
	name = ag.Name
	if c, err := s.d.Store.RunsOf(ctx, rec.AgentID); err == nil {
		going, limit, scope = c.Agent, l.AgentAtOnce, WaitScopeAgent
		// A server limit lower than the agent's own is the one that holds.
		if l.AgentAtOnce <= 0 || c.Agent < l.AgentAtOnce || (l.ServerAtOnce > 0 && ag.RunsAtOnce > l.ServerAtOnce) {
			going, limit, scope = c.Server, l.ServerAtOnce, WaitScopeServer
		}
	}
	return going, limit, scope, name
}

// AgentBusyError says a run of an agent did not start because no place was
// free, and that the caller asked not to wait (see withNoWait). Its text is
// plain and names the agent.
type AgentBusyError struct{ Text string }

func (e *AgentBusyError) Error() string { return e.Text }

// busyText is the plain sentence of a run that could not start.
func busyText(going, limit int, scope, name string) string {
	if name == "" {
		name = "this agent"
	}
	if scope == WaitScopeServer {
		return fmt.Sprintf("%d of %d agent runs on this server are active. Try again when one ends.", going, limit)
	}
	return fmt.Sprintf("%d of %d runs of %s are active. Try again when one ends.", going, limit, name)
}

type noWaitKey struct{}

// withNoWait marks a start that must not wait for a free place of the agent:
// it fails with *AgentBusyError instead. An add-on that does not declare
// contract.AgentRunWaitFeatureLevel starts its runs this way.
func withNoWait(ctx context.Context) context.Context {
	return context.WithValue(ctx, noWaitKey{}, true)
}

func noWait(ctx context.Context) bool { v, _ := ctx.Value(noWaitKey{}).(bool); return v }

// busyError is the refusal of a start that may not wait.
func (s *Service) busyError(ctx context.Context, p, conv string) error {
	rec, err := s.getChatRaw(ctx, p, conv)
	if err != nil {
		return err
	}
	going, limit, scope, name := s.limitState(ctx, p, rec)
	return &AgentBusyError{Text: busyText(going, limit, scope, name)}
}

// StopWaiting takes the chat out of the line. The messages that waited stay as
// waiting messages of the chat, as after a Stop.
func (s *Service) StopWaiting(ctx context.Context, user, conv string) error {
	p := principal(user)
	if _, err := s.getChatRaw(ctx, p, conv); err != nil {
		return err
	}
	// An edit that kept the start back must not make up for it now.
	if err := s.d.Store.ForgetStart(ctx, p, conv); err != nil {
		return err
	}
	return s.d.Store.LeaveWaitLine(ctx, p, conv)
}

// kickWaiters starts what can start from the line after a turn ended. One pass
// runs at a time on this process. A turn that ends during a pass asks for one
// more: the pass may have looked at the line before the place was free.
func (s *Service) kickWaiters() {
	if s.d.Agents == nil || s.isClosed() {
		return
	}
	s.waitersAsked.Store(true)
	if !s.waitersBusy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		for {
			for s.waitersAsked.Swap(false) {
				s.walkLine()
			}
			s.waitersBusy.Store(false)
			// A kick between the last look and the store above saw a busy pass.
			if !s.waitersAsked.Load() || !s.waitersBusy.CompareAndSwap(false, true) {
				return
			}
		}
	}()
}

// walkLine is one pass of kickWaiters.
func (s *Service) walkLine() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := s.SweepWaitLine(ctx); err != nil {
		s.log.Warn("studio: could not start the runs that wait for an agent", "error", err)
	}
}

// SweepWaitLine starts the chats in the lines of the agents, the oldest first,
// as far as the limits let them. Any frontend may run it: the claim in the store
// decides which one starts a chat. It returns the number of runs it started.
func (s *Service) SweepWaitLine(ctx context.Context) (int, error) {
	if s.d.Agents == nil || s.isClosed() {
		return 0, nil
	}
	line, err := s.d.Store.WaitLine(ctx, "")
	if err != nil || len(line) == 0 {
		return 0, err
	}
	timeout := agentWaitTimeout.get()
	now := s.now()
	started := 0
	full := map[string]bool{} // agents whose limit held the last start
	for _, w := range line {
		if ctx.Err() != nil || s.isClosed() {
			break
		}
		if timeout > 0 && now.Sub(w.Since) >= timeout {
			continue // lapsed: its owner is told, it does not start
		}
		if full[w.Agent] {
			continue
		}
		ok, busy, err := s.startWaiting(ctx, w)
		switch {
		case err != nil:
			s.log.Warn("studio: could not start a run that waited", "chat", w.ChatID, "error", err)
		case ok:
			started++
		case busy:
			full[w.Agent] = true
		}
	}
	return started, nil
}

// startWaiting starts the turn of a chat in the line from its waiting messages.
// busy is true when no place was free.
func (s *Service) startWaiting(ctx context.Context, w store.Waiter) (started, busy bool, err error) {
	unlock := s.lock(key(w.Principal, w.ChatID))
	defer unlock()
	if _, err := s.getChatRaw(ctx, w.Principal, w.ChatID); err != nil {
		if errors.Is(err, session.ErrNotFound) {
			return false, false, nil // deleted meanwhile: it holds nothing
		}
		return false, false, err
	}
	return s.startFromPendingBusy(ctx, w.Principal, w.ChatID)
}

// lineWatchEvery is how often a run that waits looks at its place in line.
var lineWatchEvery = newWaitKnob(time.Second)

// lineEnd is how the wait of a run in the line of its agent ended.
type lineEnd int

const (
	// lineStarted: the run holds a place and its turn began.
	lineStarted lineEnd = iota
	// lineLapsed: the run waited longer than the timeout.
	lineLapsed
	// lineStopped: the person took it out of the line.
	lineStopped
	// lineAbandoned: the watch ended (the server is closing, the chat is gone).
	lineAbandoned
)

// awaitLine follows a run that waits in the line of its agent, on any frontend,
// until it starts, lapses or leaves the line. The time spent here does not count
// against the run limit of the run.
func (s *Service) awaitLine(owner, chatID string, stop <-chan struct{}) lineEnd {
	tick := time.NewTicker(lineWatchEvery.get())
	defer tick.Stop()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		w, err := s.AgentWait(ctx, owner, chatID)
		var info store.TurnInfo
		if err == nil && w == nil {
			info, err = s.Turn(ctx, owner, chatID)
		}
		cancel()
		switch {
		case err != nil:
			return lineAbandoned
		case w == nil && (info.Running || info.WillResume || info.Last != ""):
			return lineStarted
		case w == nil:
			return lineStopped
		case w.TimedOut:
			return lineLapsed
		}
		select {
		case <-tick.C:
		case <-stop:
			return lineAbandoned
		case <-s.closed:
			return lineAbandoned
		}
	}
}

// dropWaiting cancels the messages of a run that gave up waiting, so that it
// never starts later. The chat keeps its lapsed place, which reads as timed out.
func (s *Service) dropWaiting(owner, chatID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p := principal(owner)
	pend, err := s.d.Store.Pending(ctx, p, chatID)
	if err != nil {
		return
	}
	for _, m := range pend {
		if err := s.d.Store.CancelPending(ctx, p, chatID, m.ID); err != nil {
			s.log.Warn("studio: could not cancel the message of a run that gave up waiting", "chat", chatID, "error", err)
		}
	}
}

// waitedOutText is the plain reason of a run that gave up waiting.
func waitedOutText() string {
	d := agentWaitTimeout.get()
	if d%time.Minute == 0 {
		return fmt.Sprintf("Not started: it waited %d minutes for a free run of this agent and gave up.", int(d/time.Minute))
	}
	return "Not started: it waited " + limitText(d) + " for a free run of this agent and gave up."
}

// RunWait is where the chat of a run stands in the line of its agent, nil when
// it is not in line.
func (h *Triggers) RunWait(ctx context.Context, user, chatID string) *WaitView {
	w, err := h.svc.AgentWait(ctx, user, chatID)
	if err != nil {
		return nil
	}
	return w
}
