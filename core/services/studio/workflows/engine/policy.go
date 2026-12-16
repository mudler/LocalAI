package engine

import (
	"context"
	"slices"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
)

// Subject is a step that the approval policy judges.
type Subject struct {
	Owner      string
	WorkflowID string
	StepID     string
	// Kind is the id of the step's kind. The policy may read it; the engine
	// never does.
	Kind    string
	Effects node.Effects
	// Asks is true when the owner turned the approval of the step on (the
	// step has an Ask setting). Approvals are opt-in: nothing else makes a
	// step ask.
	Asks bool
}

// Decision is what the approval policy says about one step.
type Decision struct {
	// Ask: the step asks a person before it runs (an agent step: before each
	// call that does not only read).
	Ask bool
	// Skipped: the owner turned the approval of the step on, but the server
	// switch turned approvals off. The engine runs the step and writes the
	// skip to the run's events.
	Skipped bool
	// Reason is English text for the events and the logs.
	Reason string
}

// Policy decides which steps ask a person first. The engine asks it when a
// workflow is checked and again before each step runs, so a change of the
// server switch applies to the next step.
type Policy interface {
	Decide(ctx context.Context, s Subject) Decision
}

// Rules is the default Policy. Approvals are opt-in: a step asks only when
// its owner turned its approval on, whatever it can do, in a run started by
// hand too. A step without it runs straight through, also unattended; what
// it may do is still bounded by its permissions and grants. The server
// switch turns every approval off.
type Rules struct {
	// Off reports the server switch that turns the approvals off (admin
	// only, default off). Nil: never off.
	Off func() bool
}

// Reasons in the events of a run.
const (
	ReasonApprovalsOff = "approvals are turned off on this server"
	ReasonAsked        = "the owner turned on the approval of this step"
)

// Decide implements Policy.
func (r Rules) Decide(_ context.Context, s Subject) Decision {
	if !s.Asks {
		return Decision{}
	}
	if r.Off != nil && r.Off() {
		return Decision{Skipped: true, Reason: ReasonApprovalsOff}
	}
	return Decision{Ask: true, Reason: ReasonAsked}
}

// Who may answer the approval of a step (workflows.Ask.Who).
const (
	// WhoOwner is the owner of the workflow.
	WhoOwner = "owner"
	// WhoProject is anyone with write access to the project of the workflow,
	// the owner included. The host checks the access when someone answers.
	WhoProject = "project"
)

// AskWho is who an approval asks: the Who of the step, or the owner.
func AskWho(a *workflows.Ask) []string {
	if a == nil || len(a.Who) == 0 {
		return []string{WhoOwner}
	}
	return slices.Clone(a.Who)
}

// Approval states of a step, as Approvals gives them.
const (
	// ApprovalAsks: the step asks a person before it runs (an agent step:
	// before each call that does not only read).
	ApprovalAsks = "asks"
	// ApprovalSkipped: the owner turned the approval of the step on, but the
	// server switch turned the approvals off. It runs, and its run's events
	// say so.
	ApprovalSkipped = "skipped"
	// ApprovalNone: nobody is asked.
	ApprovalNone = "none"
)

// StepApproval is the approval state of one step.
type StepApproval struct {
	State  string
	Reason string
	// Risky: the step can send or delete. It asks only if its owner turned
	// its approval on; the editor warns when such a step also reads outside
	// content and does not ask.
	Risky bool
}

// Approvals tells, for each step of a workflow whose kind loads, whether it
// asks a person first. The editor
// shows it on the step, and the list says when the switch skips one.
func (e *Engine) Approvals(ctx context.Context, w workflows.Workflow) map[string]StepApproval {
	p, _ := build(e.o.Kinds, w, e.checkEnv(w))
	out := map[string]StepApproval{}
	if p == nil {
		return out
	}
	for id, sp := range p.steps {
		if sp.cfg == nil {
			continue
		}
		d := e.policy.Decide(ctx, Subject{Owner: w.Owner, WorkflowID: w.ID, StepID: id, Kind: sp.step.Kind, Effects: sp.effects, Asks: sp.step.Ask != nil})
		a := StepApproval{State: ApprovalNone, Reason: d.Reason, Risky: sp.effects.Risky()}
		switch {
		case d.Skipped:
			a.State = ApprovalSkipped
		case d.Ask:
			a.State = ApprovalAsks
		}
		out[id] = a
	}
	return out
}
