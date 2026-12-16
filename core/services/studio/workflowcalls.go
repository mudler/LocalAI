package studio

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/engine"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The pause of an agent step at a call that can send or delete.
//
// The chat of an agent step runs unattended. When the owner turned the
// approval of the step on, a call that acts (anything but a read) asks a
// person first, as an add-on step with its approval on does:
// the call does not run, an approval of kind agent_call is stored, and the
// tool tells the agent to end its turn. The step goes on waiting for its
// chat, which the approval keeps open (State reports it as held).
//
// When a person approves, the host starts a new turn of the chat that tells
// the agent to make the same call again. That call matches the approval by
// the hash of its arguments, takes it once (its stage moves to used), and
// runs with the arguments the person edited, if any. A rejection, or no
// answer in time, ends the step the way the step's ask settings say.
//
// Everything is stored: the approval, its stage and the chat. After a
// restart the engine looks at the step again, State finds the approval, and
// a turn that was not started yet starts then. Each move of the stage is a
// compare-and-set, so two frontends never start the turn or run the call
// twice.

// Stages of an approved call (workflows.Approval.Stage).
const (
	callAnswered = ""        // answered; the agent was not told yet
	callResumed  = "resumed" // the agent was told to make the call again
	callUsed     = "used"    // the call ran
)

// callHash is the hash of a call: the tool and its arguments in a canonical
// form, so the same call matches whatever the order of its keys.
func callHash(tool string, args json.RawMessage) string {
	var v any
	canon := args
	// Numbers stay as written: as float64, two large numbers would be one.
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.UseNumber()
	if json.Valid(args) && dec.Decode(&v) == nil {
		if b, err := json.Marshal(v); err == nil {
			canon = b
		}
	}
	h := sha256.New()
	h.Write([]byte(tool))
	h.Write([]byte{0})
	h.Write(canon)
	return hex.EncodeToString(h.Sum(nil))
}

// callApprovalID is the id of the n-th request for the same call of one item
// of a step. It is short and fixed, so a retried hold finds its request.
func callApprovalID(runID, stepID string, item int, hash string, n int) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%d\x00%s\x00%d", runID, stepID, item, hash, n))
	return "call-" + hex.EncodeToString(sum[:16])
}

// stepCalls are the call requests of one item of an agent step, oldest first.
func (w *Workflows) stepCalls(ctx context.Context, runID, stepID string, item int) ([]workflows.Approval, error) {
	all, err := w.o.Store.RunApprovals(ctx, runID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(a workflows.Approval) bool {
		return a.Kind != workflows.ApprovalAgentCall || a.StepID != stepID || a.Item != item
	}), nil
}

func payloadOf(a workflows.Approval) approvalPayload {
	var p approvalPayload
	_ = json.Unmarshal(a.Payload, &p)
	return p
}

// Sentences the held tool gives the agent. They are results, not errors, so
// the model does not retry.
const (
	callHeldText = "Not done yet: this call waits for a person to approve it, because this automation runs unattended. " +
		"Do not call the tool again and do not call give_result now: end your turn with one short sentence that says what you asked for. " +
		"When the person approves, you will be told to make the call again."
	callWaitsText    = "Not done: this call still waits for a person's approval. End your turn now with one short sentence."
	callRejectedText = "Not done: a person rejected a call of this step. Do not try again; end your turn with one short sentence."
	callNoStepText   = "Not done: the step of this chat cannot be read, so the call cannot ask for approval. End your turn."
)

// holdCall wraps the tool of an add-on in the chat of an agent step: when
// the owner turned the approval of the step on, a call that acts asks a
// person first. A call the policy refuses goes to the gated
// tool, which says why.
func (s *Service) holdCall(rec session.ChatRecord, pol builtins.ActPolicy, req builtins.ActTool, tool session.Tool) session.Tool {
	gated := tool.Run
	name := tool.Name
	tool.Run = func(ctx context.Context, args json.RawMessage) (string, error) {
		if !pol.Decide(req).Allowed {
			return gated(ctx, args)
		}
		run, text, key, err := s.callGate(ctx, rec, name, args)
		if err != nil || run == nil {
			if text != "" {
				addontools.OutcomeFrom(ctx).Deny("act_held")
			}
			return text, err
		}
		if key != "" {
			// The approval names the call: an add-on that declares the call
			// idempotent acts once for it, even if the host makes it again.
			ctx = contract.WithIdempotencyKey(ctx, key)
		}
		return gated(ctx, run)
	}
	return tool
}

// callGate decides one call of an agent step: the arguments to run it with
// and the idempotency key of the approved call, or the sentence for the agent.
func (s *Service) callGate(ctx context.Context, rec session.ChatRecord, tool string, args json.RawMessage) (json.RawMessage, string, string, error) {
	w := s.workflows
	st, ok := s.agentStepOf(ctx, rec)
	if w == nil || !ok || st.test || st.done {
		return nil, callNoStepText, "", nil
	}
	runID, stepID, item := st.run.ID, st.step, st.item
	if st.ask == nil {
		// The owner did not turn the approval of the step on: the call runs
		// unattended, within the grants of the step.
		return args, "", "", nil
	}
	if w.ApprovalsOff() {
		w.eng.CallSkipped(ctx, runID, stepID, item, tool)
		return args, "", "", nil
	}
	hash := callHash(tool, args)
	calls, err := w.stepCalls(ctx, runID, stepID, item)
	if err != nil {
		return nil, "", "", err
	}
	same := 0
	for _, a := range calls {
		p := payloadOf(a)
		if a.Answer == workflows.AnswerRejected || a.Answer == workflows.AnswerTimedOut {
			return nil, callRejectedText, "", nil
		}
		if p.Hash != hash {
			continue
		}
		same++
		switch {
		case a.Answer == "":
			return nil, callWaitsText, "", nil
		case a.Answer == workflows.AnswerApproved && a.Stage != callUsed:
			// Take the approval once. Another frontend that took it first
			// wins; this call then asks again below.
			took, err := w.o.Store.AdvanceApproval(ctx, a.ID, a.Stage, callUsed)
			if err != nil {
				return nil, "", "", err
			}
			if !took {
				continue
			}
			if len(a.Edited) > 0 {
				return a.Edited, "", a.ID, nil
			}
			return args, "", a.ID, nil
		}
	}
	ask := st.ask
	p := approvalPayload{Who: engine.AskWho(ask), Tool: tool, Hash: hash}
	if engine.Keeps(st.run) {
		p.Arguments = args
	}
	raw, _ := json.Marshal(p)
	wait := ask.Wait
	if wait <= 0 {
		wait = engine.DefaultAskWait
	}
	now := w.eng.Now()
	a := workflows.Approval{ID: callApprovalID(runID, stepID, item, hash, same), Owner: st.run.Owner, RunID: runID, StepID: stepID,
		Item: item, Kind: workflows.ApprovalAgentCall, Payload: raw, Expires: now.Add(wait), Created: now}
	if err := w.eng.AskCall(ctx, a); err != nil {
		return nil, "", "", err
	}
	return nil, callHeldText, "", nil
}

// askSettings is the approval of the step, or the defaults when it is off.
func (st agentStep) askSettings() *workflows.Ask {
	if st.ask != nil {
		return st.ask
	}
	return &workflows.Ask{}
}

// heldState adds the calls of the step to the state of its chat: a call that
// waits keeps the step waiting; a rejected one, or one nobody answered in
// time, ends it; an approved one that the agent was not told about starts a
// new turn that tells it.
func (w *Workflows) heldState(ctx context.Context, rec session.ChatRecord, st *node.AgentState) error {
	step, ok := w.svc.agentStepOf(ctx, rec)
	if !ok || step.test {
		return nil
	}
	calls, err := w.stepCalls(ctx, step.run.ID, step.step, step.item)
	if err != nil || len(calls) == 0 {
		return err
	}
	ask := step.askSettings()
	now := w.eng.Now()
	for _, a := range calls {
		if a.Answer == "" && !now.Before(a.Expires) {
			closed, err := w.eng.ExpireApproval(ctx, a.ID)
			if err != nil {
				return err
			}
			if closed {
				a.Answer = workflows.AnswerTimedOut
			} else if a, err = w.o.Store.GetApproval(ctx, a.ID); err != nil {
				return err
			}
		}
		switch a.Answer {
		case workflows.AnswerRejected:
			st.Refused = workflows.AnswerRejected
			return nil
		case workflows.AnswerTimedOut:
			st.Refused = workflows.AnswerTimedOut
			st.StopRun = ask.IfNoAnswer == workflows.IfNoAnswerStop
			return nil
		case "":
			st.Held = true
			if a.Expires.After(st.HeldUntil) {
				st.HeldUntil = a.Expires
			}
		}
	}
	if st.Held || st.Running {
		return nil
	}
	for _, a := range calls {
		if a.Answer != workflows.AnswerApproved || a.Stage == callUsed {
			continue
		}
		if a.Stage == callResumed {
			// The host may have stopped between the move of the stage and the
			// message: with no turn that told the agent, tell it now.
			told, err := w.toldAgent(ctx, rec.ID, a.ID)
			if err != nil {
				return err
			}
			if told {
				continue
			}
		} else {
			moved, err := w.o.Store.AdvanceApproval(ctx, a.ID, callAnswered, callResumed)
			if err != nil {
				return err
			}
			if !moved {
				continue
			}
		}
		if err := w.resumeAgent(ctx, rec, step, payloadOf(a).Tool, a.ID); err != nil {
			if _, back := w.o.Store.AdvanceApproval(context.WithoutCancel(ctx), a.ID, callResumed, callAnswered); back != nil {
				return errors.Join(err, back)
			}
			return err
		}
		st.Running = true
		return nil
	}
	return nil
}

// toldAgent says whether the chat holds the message of an approval.
func (w *Workflows) toldAgent(ctx context.Context, chatID, approval string) (bool, error) {
	const page = 1000
	var after int64
	for {
		entries, err := w.svc.d.Store.Entries(ctx, chatID, after, page)
		if err != nil {
			return false, err
		}
		for _, e := range entries {
			if e.Role == session.RoleUser && strings.Contains(e.Text, approval) {
				return true, nil
			}
		}
		if len(entries) < page {
			return false, nil
		}
		after = entries[len(entries)-1].Seq
	}
}

// resumeAgent starts the turn that tells the agent its call was approved.
// The message names the approval, so toldAgent finds it.
func (w *Workflows) resumeAgent(ctx context.Context, rec session.ChatRecord, step agentStep, tool, approval string) error {
	msg := fmt.Sprintf("A person approved your call of %s (request %s). Make the same call again now, with the same arguments; "+
		"the person may have changed them, and the call runs with their version. Then go on with the task.", tool, approval)
	t := node.AgentTurn{Owner: rec.Principal, Agent: rec.AgentID, Run: step.run.ID, Step: step.step, Item: step.item}
	return w.sendTurn(ctx, rec.Principal, rec.ID, t, msg)
}
