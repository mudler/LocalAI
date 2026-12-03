package studio

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/agent"
)

// ErrAgentInUse refuses the delete of an agent that an automation uses,
// unless the person confirms it: the automation would fail its next run.
var ErrAgentInUse = errors.New("studio: automations use this agent; remove it from them first, or confirm the delete")

// AgentAutomation is an automation that uses an agent: a one-step trigger
// that asks it, or a workflow with a step of it. TriggerID is the trigger
// that starts the automation, empty for a workflow started by hand.
type AgentAutomation struct {
	Kind      string // trigger or workflow
	ID        string
	Name      string
	TriggerID string
}

// AgentAutomations lists the automations of user that use the agent id:
// the triggers that ask it and the workflows with a step of it. A trigger
// whose workflow uses the agent is listed once, as that workflow.
func (s *Service) AgentAutomations(ctx context.Context, user, id string) ([]AgentAutomation, error) {
	var out []AgentAutomation
	seen := map[string]bool{}
	if w := s.workflows; w != nil {
		wfs, err := w.ListWorkflows(ctx, user)
		if err != nil {
			return nil, err
		}
		for _, wf := range wfs {
			if usesAgent(w.kinds, wf, id) {
				out = append(out, AgentAutomation{Kind: "workflow", ID: wf.ID, Name: wf.Name, TriggerID: wf.Start.TriggerID})
				seen[wf.Start.TriggerID] = true
			}
		}
	}
	if h := s.triggers; h != nil {
		ts, err := h.ListTriggers(ctx, user)
		if err != nil {
			return nil, err
		}
		for _, t := range ts {
			if t.AgentID == id && !seen[t.ID] {
				out = append(out, AgentAutomation{Kind: "trigger", ID: t.ID, Name: t.Name, TriggerID: t.ID})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b AgentAutomation) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// usesAgent says whether a step of wf is the agent id. Its config is read
// as the engine reads it.
func usesAgent(kinds *node.Registry, wf workflows.Workflow, id string) bool {
	return slices.ContainsFunc(wf.Steps, func(st workflows.Step) bool {
		if st.Kind != agent.Kind {
			return false
		}
		c, err := agentConfig(kinds, st)
		return err == nil && c.Agent == id
	})
}

// DeleteAgentInUse is DeleteAgentWithNotes that refuses, with
// ErrAgentInUse, an agent that an automation uses, unless force says the
// person saw the list and confirmed.
func (s *Service) DeleteAgentInUse(ctx context.Context, user, id, memory string, force bool) ([]byte, error) {
	if !force {
		used, err := s.AgentAutomations(ctx, user, id)
		if err != nil {
			return nil, err
		}
		if len(used) > 0 {
			return nil, ErrAgentInUse
		}
	}
	return s.DeleteAgentWithNotes(ctx, user, id, memory)
}
