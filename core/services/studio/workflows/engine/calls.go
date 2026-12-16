package engine

import (
	"time"

	"context"
	"errors"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/store"
	"github.com/mudler/xlog"
)

// The calls of a kind that holds its own risky calls (node.Effects
// HoldsCalls), such as the agent step: when the approval of the step is
// on, the host asks a person before each call and stores the request as an approval of kind agent_call. These
// methods keep the approval, its events and the Inbox hook in one place.

// Now is the time of the engine's clock.
func (e *Engine) Now() time.Time { return e.now() }

// Keeps says whether a run keeps the content of its steps, so an approval
// may show the arguments of a call.
func Keeps(r workflows.Run) bool { return keeps(r) }

// AskCall stores the request for one call of a step and tells the owner.
// A request that exists already is left as it is.
func (e *Engine) AskCall(ctx context.Context, a workflows.Approval) error {
	a.Kind = workflows.ApprovalAgentCall
	switch err := e.o.Store.CreateApproval(ctx, a); {
	case errors.Is(err, store.ErrDuplicate):
		return nil
	case err != nil:
		return err
	}
	e.emit(ctx, a.RunID, EventApprovalAsked, a.StepID, EventData{Item: itemPtr(a.Item), Approval: a.ID, Until: a.Expires, Reason: ReasonAsked})
	e.approval(ctx, a)
	return nil
}

// ExpireApproval closes a request that nobody answered in time. It reports
// false when someone answered it first.
func (e *Engine) ExpireApproval(ctx context.Context, id string) (bool, error) {
	a, err := e.o.Store.GetApproval(ctx, id)
	if err != nil {
		return false, err
	}
	if a.Answer != "" {
		return false, nil
	}
	ok, err := e.closeApproval(ctx, a, workflows.AnswerTimedOut, "", nil, e.now())
	if err != nil || !ok {
		return ok, err
	}
	e.emit(ctx, a.RunID, EventApprovalTimedOut, a.StepID, EventData{Item: itemPtr(a.Item), Approval: id})
	return true, nil
}

// CallSkipped records a call that ran without asking because the server
// switch turned the approvals off: in the run's events and in the log.
func (e *Engine) CallSkipped(ctx context.Context, runID, stepID string, item int, tool string) {
	xlog.Warn("workflows: a call runs without approval", "run", runID, "step", stepID, "item", item, "tool", tool, "reason", ReasonApprovalsOff)
	e.emit(ctx, runID, EventApprovalSkipped, stepID, EventData{Item: itemPtr(item), Reason: ReasonApprovalsOff})
}
