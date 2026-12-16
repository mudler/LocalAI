package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/engine"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/agent"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/send"
)

// The chat of an agent step: what it may do (workflowPolicy), where it may
// write (workflowSendTool) and how it gives its outputs (give_result).

// GiveResultName is the tool an agent step's chat calls with its outputs.
const GiveResultName = "give_result"

const giveResultDescription = "Give the result of your work to the automation that runs you. Call it once, when you are done, with every field you found; " +
	"then end your turn with one short sentence. The automation reads only what you give here, not your answer."

// agentStep is the step of a workflow run that a chat works for.
type agentStep struct {
	run        workflows.Run
	wf         workflows.Workflow
	step       string
	item       int
	cfg        agent.Config
	test, done bool
	// ask is the approval of the step, nil when its owner did not turn it
	// on. With it, a call that does not only read waits for a person.
	// Approvals are opt-in.
	ask *workflows.Ask
}

// agentStepOf reads the step of the chat rec. ok is false when it cannot be
// read or is not the owner's: the caller fails closed.
func (s *Service) agentStepOf(ctx context.Context, rec session.ChatRecord) (agentStep, bool) {
	w := s.workflows
	if w == nil || rec.Origin != session.OriginWorkflow {
		return agentStep{}, false
	}
	runID, stepID, item, ok := parseAgentOrigin(rec.OriginID)
	if !ok {
		return agentStep{}, false
	}
	if runID == testRun {
		return agentStep{step: stepID, item: item, test: true}, true
	}
	r, err := w.o.Store.GetRun(ctx, runID)
	if err != nil || principal(r.Owner) != principal(rec.Principal) {
		return agentStep{}, false
	}
	wf, err := w.o.Store.WorkflowVersion(ctx, r.WorkflowID, r.Version)
	if err != nil {
		return agentStep{}, false
	}
	i := slices.IndexFunc(wf.Steps, func(st workflows.Step) bool { return st.ID == stepID })
	if i < 0 || wf.Steps[i].Kind != agent.Kind {
		return agentStep{}, false
	}
	cfg, err := agentConfig(w.kinds, wf.Steps[i])
	if err != nil {
		return agentStep{}, false
	}
	return agentStep{run: r, wf: wf, step: stepID, item: item, cfg: cfg, done: r.Status.Finished(), ask: wf.Steps[i].Ask}, true
}

// agentConfig reads the config of an agent step as the engine does, so a
// config of an older version is migrated first.
func agentConfig(kinds *node.Registry, st workflows.Step) (agent.Config, error) {
	var cfg agent.Config
	loaded, err := kinds.Load(st.Kind, st.ConfigVersion, st.Config)
	if err != nil {
		return cfg, err
	}
	return cfg, json.Unmarshal(loaded.Raw(), &cfg)
}

// workflowPolicy is the rights of the chat of an agent step: the act grants
// of its workflow, within the grants of its agent, without act.send unless
// the step lets the agent send. A test of a step, a run that ended or a step
// that cannot be read is read only.
func (s *Service) workflowPolicy(ctx context.Context, rec session.ChatRecord, ceiling []string) builtins.ActPolicy {
	st, ok := s.agentStepOf(ctx, rec)
	if !ok || st.test || st.done {
		return builtins.ActPolicy{ReadOnly: true}
	}
	var pol builtins.ActPolicy
	for _, n := range st.wf.Acts {
		if n == builtins.ClassSend && !st.cfg.Send {
			continue
		}
		if !withinCeiling(n, ceiling) {
			continue
		}
		pol.Held = append(pol.Held, n)
	}
	return pol
}

// workflowSendTool is send_message in the chat of an agent step that may
// send: only to the approved channels of the owner, under the send limit of
// its workflow.
func (s *Service) workflowSendTool(ctx context.Context, c builtins.Chat) (session.Tool, bool, string) {
	rec := session.ChatRecord{ID: c.Actor.ChatID, Principal: c.Actor.Principal, Origin: c.Origin, OriginID: c.OriginID, AgentID: c.AgentID}
	pol := s.workflowPolicy(ctx, rec, actNames(c.Grants))
	if v := pol.Decide(builtins.ActTool{Name: SendMessageName, Class: builtins.ClassSend}); !v.Allowed {
		return session.Tool{}, false, "this step has no permission to send"
	}
	st, _ := s.agentStepOf(ctx, rec)
	conns := s.connectors
	dests := conns.destinations(ctx, c.Actor.Principal, c.AgentID)
	if len(dests) == 0 {
		return session.Tool{}, false, "the person has no connection that can receive a message"
	}
	desc := strings.Replace(triggerSendDescription, "from this run of a trigger", "from this step of an automation", 1) + destinationsNote(dests)
	wfID := st.wf.ID
	return session.Tool{Description: desc, Schema: json.RawMessage(studioSendSchema),
		Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
			in, err := session.DecodeArgs[struct {
				Text, Connection, Channel, Thread string
			}](raw)
			if err != nil {
				return "", err
			}
			if strings.TrimSpace(in.Text) == "" {
				return "", errors.New("the message has no text")
			}
			var where string
			queued, err := conns.sendToOwner(ctx, ownerSend{
				Owner: c.Actor.Principal, Agent: c.AgentID, Connection: in.Connection, Channel: in.Channel, Thread: in.Thread,
				Text: in.Text, Kind: SendWorkflowRun, Limit: workflowSendLimit(c.Actor.Principal, wfID),
				OnSent: func(b connectors.Binding, cn connectors.Channel, _ bool) {
					where = fmt.Sprintf("the channel %s of the connection %q (id %s)", channelName(cn), b.Name, b.ID)
				},
			})
			if errors.Is(err, errSendRate) {
				return "", fmt.Errorf("this automation has sent %d messages in the last %d minutes, the most it may; do not send more, and say it in your answer", studioSendMax, int(studioSendWindow.Minutes()))
			}
			if err != nil {
				return "", err
			}
			if queued {
				return "The message to " + where + " waits for the rate limit of this connection and goes soon, in order.", nil
			}
			return "Sent to " + where + ".", nil
		}}, true, ""
}

// workflowSendLimit is the key of the send limit of a workflow: its Send
// message steps and its agents share it.
func workflowSendLimit(owner, workflowID string) string {
	return principal(owner) + "\x00" + send.LimitKey(workflowID)
}

// registerGiveResult registers give_result. Only the chat of an agent step
// gets it, and only when its agent declares outputs.
func (s *Service) registerGiveResult() error {
	return s.builtins.Register(builtins.Tool{
		ID: GiveResultName, Label: "Give the result", Description: giveResultDescription, Unlisted: true,
		Build: func(ctx context.Context, c builtins.Chat) (session.Tool, bool, string) {
			if c.Origin != session.OriginWorkflow || c.SubAgent || s.workflows == nil {
				return session.Tool{}, false, "only the agent of a step of an automation gives a result"
			}
			if s.d.Agents == nil || c.AgentID == "" {
				return session.Tool{}, false, "the chat has no agent"
			}
			ag, err := s.d.Agents.Get(ctx, principal(c.Actor.Principal), c.AgentID)
			if err != nil || len(ag.Outputs) == 0 {
				return session.Tool{}, false, "the agent declares no outputs"
			}
			info := node.AgentInfo{ID: ag.ID, Name: ag.Name, Takes: ag.Inputs, Gives: ag.Outputs}
			schema, _ := json.Marshal(map[string]any{"type": "object", "properties": portSchemas(ag.Outputs)})
			a := c.Actor
			return session.Tool{Description: giveResultDescription, Schema: schema,
				Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
					return s.giveResult(ctx, a.Principal, a.ChatID, info, raw)
				}}, true, ""
		},
	})
}

// giveResult checks the outputs and gives them to the step of the chat.
func (s *Service) giveResult(ctx context.Context, owner, chatID string, info node.AgentInfo, raw json.RawMessage) (string, error) {
	doc, err := fields.Decode(raw)
	m, ok := doc.(map[string]any)
	if err != nil || !ok {
		return "", errors.New("the arguments are not a JSON object")
	}
	out, err := agent.Given(info, m)
	if err != nil {
		return "", err
	}
	rec, err := s.getChatRaw(ctx, owner, chatID)
	if err != nil {
		return "", err
	}
	st, ok := s.agentStepOf(ctx, rec)
	if !ok {
		return "", errors.New("the step of this chat cannot be read")
	}
	w := s.workflows
	if !st.test {
		// A call that waits for a person is part of the work: the result
		// comes after it.
		calls, err := w.stepCalls(ctx, st.run.ID, st.step, st.item)
		if err != nil {
			return "", err
		}
		for _, a := range calls {
			if a.Answer == "" {
				return "", errors.New("a call of yours waits for a person's approval: do not give the result yet; end your turn")
			}
		}
	}
	if st.test {
		w.mu.Lock()
		w.tests[chatID] = out
		w.mu.Unlock()
		return "Given. End your turn now with one short sentence.", nil
	}
	switch err := w.eng.Give(ctx, st.run.ID, st.step, st.item, out); {
	case errors.Is(err, engine.ErrGiven):
		return "", errors.New("the result was given already; end your turn")
	case errors.Is(err, engine.ErrNotWaiting):
		return "", errors.New("the step does not wait for a result any more; end your turn")
	case err != nil:
		return "", err
	}
	return "Given. End your turn now with one short sentence.", nil
}

// portSchemas writes declared fields as the JSON schema properties of a tool.
func portSchemas(fs []fields.Field) map[string]any {
	props := map[string]any{}
	for _, f := range fs {
		props[f.Path] = fieldSchema(f.Type, f.Items, f.Fields, f.Description["en"])
	}
	return props
}

func fieldSchema(t, items fields.Type, sub []fields.Field, desc string) map[string]any {
	var p map[string]any
	switch t {
	case fields.Number:
		p = map[string]any{"type": "number"}
	case fields.YesNo:
		p = map[string]any{"type": "boolean"}
	case fields.Time:
		p = map[string]any{"type": "string", "description": "A time in RFC 3339, or a date."}
	case fields.List:
		p = map[string]any{"type": "array"}
		if items != "" {
			p["items"] = fieldSchema(items, "", sub, "")
		}
	case fields.Record:
		p = map[string]any{"type": "object"}
		if len(sub) > 0 {
			p["properties"] = portSchemas(sub)
		}
	default:
		p = map[string]any{"type": "string"}
	}
	if desc != "" {
		p["description"] = desc
	}
	return p
}
