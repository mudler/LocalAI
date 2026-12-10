package studio

import (
	"context"
	"time"
)

// FastWaitsForTest shortens the polls and bounds of wait_agents and of the
// foreground wait for a sub-agent that holds for a loop. It returns the undo.
func FastWaitsForTest(poll, minTimeout, childCheck, held time.Duration) func() {
	p, m, c, h := waitAgentsPoll.get(), waitAgentsMin.get(), childPoll.get(), foregroundLoopWait.get()
	waitAgentsPoll.set(poll)
	waitAgentsMin.set(minTimeout)
	childPoll.set(childCheck)
	foregroundLoopWait.set(held)
	return func() {
		waitAgentsPoll.set(p)
		waitAgentsMin.set(m)
		childPoll.set(c)
		foregroundLoopWait.set(h)
	}
}

// SetOriginForTest gives a chat an origin, as the system does when it starts one.
func (s *Service) SetOriginForTest(ctx context.Context, user, conv, origin string) error {
	rec, err := s.d.Store.GetChat(ctx, principal(user), conv)
	if err != nil {
		return err
	}
	rec.Origin = origin
	return s.d.Store.UpdateChat(ctx, rec)
}

// FastSandboxWatchForTest shortens the poll of the Sandbox jobs that a wait
// watches. It returns the undo.
func FastSandboxWatchForTest(every time.Duration) func() {
	p := sandboxWatchEvery.get()
	sandboxWatchEvery.set(every)
	return func() { sandboxWatchEvery.set(p) }
}

// AddonRunStartGraceForTest sets how long a run with no turn yet holds its
// place. It returns the undo.
func AddonRunStartGraceForTest(d time.Duration) func() {
	old := addonRunStartGrace.get()
	addonRunStartGrace.set(d)
	return func() { addonRunStartGrace.set(old) }
}

// AgentWaitTimeoutForTest sets how long a run waits for a free place of its
// agent. It returns the undo.
func AgentWaitTimeoutForTest(d time.Duration) func() {
	old := agentWaitTimeout.get()
	agentWaitTimeout.set(d)
	return func() { agentWaitTimeout.set(old) }
}

// WaitingRunsMaxForTest sets how many runs may wait for one agent. It returns
// the undo.
func WaitingRunsMaxForTest(n int) func() {
	old := waitingRunsMax.get()
	waitingRunsMax.set(time.Duration(n))
	return func() { waitingRunsMax.set(old) }
}

// WithNoWaitForTest marks ctx as a caller that does not take a run that waits.
func WithNoWaitForTest(ctx context.Context) context.Context { return withNoWait(ctx) }
