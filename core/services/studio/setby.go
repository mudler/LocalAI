package studio

// A loop, a wait and a background sub-agent of a chat of a messaging app go on
// after the turn of the sender who set them up. What the sender may do belongs
// to that turn, so the work keeps a record of who asked (session.SetBy), stored
// with it, and every later run asks the connection again. The record gives the
// MCP tools and the LocalAI client tools, and no other permission.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// mayActKey marks the context of a check of a wait, or of the start of one,
// whose record still holds.
type mayActKey struct{}

// offerForKey names the sub-agent that the tools of its parent chat are built
// for: a tool that its record holds is offered even when the parent chat holds
// nothing now.
type offerForKey struct{}

func mayActFrom(ctx context.Context) bool {
	ok, _ := ctx.Value(mayActKey{}).(bool)
	return ok
}

// gateChat is the chat whose connection decides what the tools of rec may do:
// the parent of a sub-agent that runs on the tools of its parent, else rec.
func (s *Service) gateChat(ctx context.Context, rec session.ChatRecord) (session.ChatRecord, error) {
	if rec.Kind == session.KindSubAgent && rec.AgentID == "" && rec.ParentID != "" {
		return s.getChatEffective(ctx, rec.Principal, rec.ParentID)
	}
	return rec, nil
}

// setByOf is the record for work that the running turn of rec sets up: who
// asked, when the turn may use the MCP tools of the chat now. It is nil for a
// turn that may not, and outside a chat of a messaging app.
func (s *Service) setByOf(ctx context.Context, rec session.ChatRecord) *session.SetBy {
	if !s.viaConnector(ctx, rec) {
		return nil
	}
	g, live := s.access.get(rec.ID)
	if !live {
		// A run of work that was set up earlier sets up no more than it holds.
		return s.access.standingOf(rec.ID)
	}
	if g.Typed {
		return &session.SetBy{Typed: true}
	}
	gate, err := s.gateChat(ctx, rec)
	if err != nil {
		return nil
	}
	held, _ := builtins.Chat{Allow: s.senderAllow(rec.ID, s.agentGiven(ctx, gate), false)}.Holds(contract.CapToolsWrite)
	if !held || len(g.Who) == 0 {
		return nil
	}
	// A sender whose facts are not known could not be asked about later.
	for _, id := range g.Senders {
		if !slices.ContainsFunc(g.Who, func(w session.SetBySender) bool { return w.ID == id }) {
			return nil
		}
	}
	by := &session.SetBy{Binding: g.Binding, Senders: g.Who}
	return by.Clone()
}

// stillLetsAct says whether the connection of the chat of rec, as it is set up
// now, lets the people of by use the MCP tools and the LocalAI client tools. It
// returns the connection. Anything that cannot be read refuses.
func (s *Service) stillLetsAct(ctx context.Context, rec session.ChatRecord, by *session.SetBy) (connectors.Binding, bool) {
	var none connectors.Binding
	c := s.connectors
	if c == nil || c.o.Store == nil || by == nil {
		return none, false
	}
	gate, err := s.gateChat(ctx, rec)
	if err != nil || gate.Origin != session.OriginConnector {
		return none, false
	}
	// The worker of a handover job holds no more than the job does now.
	if gate.Kind == session.KindSubAgent && gate.AgentID != "" && !s.jobMayAct(ctx, gate) {
		return none, false
	}
	b, err := c.o.Store.GetBinding(ctx, gate.OriginID)
	if err != nil || principal(b.Owner) != gate.Principal || !b.Enabled || b.CredentialsOnly() {
		return none, false
	}
	if by.Typed {
		return b, true
	}
	if by.Binding != b.ID || len(by.Senders) == 0 {
		return b, false
	}
	given := s.agentGiven(ctx, gate)
	for _, w := range by.Senders {
		if !letsIn(b, w.ID, w.Username, w.Chat, w.Direct) {
			return b, false
		}
		g := c.grantFor(ctx, b, contract.ConnectorMessage{Chat: w.Chat, Thread: w.Thread, Direct: w.Direct,
			SenderID: w.ID, SenderUsername: w.Username, Roles: slices.Clone(w.Roles)})
		if ok, _ := addonGate(g, contract.CapToolsWrite, given, false); !ok {
			return b, false
		}
	}
	return b, true
}

// jobMayAct says whether the handover job of the worker chat rec still runs and
// holds tools.write.
func (s *Service) jobMayAct(ctx context.Context, rec session.ChatRecord) bool {
	h := s.handovers
	if h == nil {
		return false
	}
	j, err := h.o.Store.ByWorker(ctx, rec.Principal, rec.ID)
	if err != nil || j.State.Final() {
		return false
	}
	g, ok := h.workerGrant(ctx, j)
	if !ok {
		return false
	}
	ok, _ = addonGate(g, contract.CapToolsWrite, s.agentGiven(ctx, rec), false)
	return ok
}

// standingFor is the record that the turn msg starts holds: the one msg brings,
// while the connection still lets its people act. Only the server puts a record
// on a message.
func (s *Service) standingFor(ctx context.Context, p, conv string, msg session.Message) *session.SetBy {
	if msg.SetBy == nil {
		return nil
	}
	rec, err := s.getChatEffective(ctx, p, conv)
	if err != nil {
		return nil
	}
	if _, ok := s.stillLetsAct(ctx, rec, msg.SetBy); !ok {
		return nil
	}
	return msg.SetBy
}

// onItsOwn is the record that the turn of chat runs with when no grant of a
// turn of a person covers it, else nil.
func (s *Service) onItsOwn(chat string) *session.SetBy {
	if _, live := s.access.get(chat); live {
		return nil
	}
	return s.access.standingOf(chat)
}

// asSetUp marks ctx when the running turn of rec may set up work that uses the
// MCP tools of the chat.
func (s *Service) asSetUp(ctx context.Context, rec session.ChatRecord) context.Context {
	return s.asStillHeld(ctx, rec, s.setByOf(ctx, rec))
}

// asStillHeld marks ctx when the record by of work in the chat of rec still
// holds.
func (s *Service) asStillHeld(ctx context.Context, rec session.ChatRecord, by *session.SetBy) context.Context {
	if by == nil {
		return ctx
	}
	if _, ok := s.stillLetsAct(ctx, rec, by); !ok {
		return ctx
	}
	return context.WithValue(ctx, mayActKey{}, true)
}

// gateAgentTool is gateTool for an MCP tool or a LocalAI client tool of the
// chat of rec. Such a tool also runs for work that was set up earlier, while
// the people who set it up may still use it.
func (s *Service) gateAgentTool(ctx context.Context, tool session.Tool, rec session.ChatRecord, given bool) (session.Tool, bool, string) {
	allowOf := func(chat string) builtins.Chat {
		_, audit := s.turnAllow(chat)
		return builtins.Chat{Allow: s.agentToolsAllow(chat, given), Audit: audit}
	}
	offered, why := allowOf(rec.ID).Holds(contract.CapToolsWrite)
	if child, ok := ctx.Value(offerForKey{}).(string); ok && !offered {
		offered, _ = allowOf(child).Holds(contract.CapToolsWrite)
	}
	if !offered && !mayActFrom(ctx) {
		return tool, false, why
	}
	run := tool.Run
	tool.Run = func(ctx context.Context, args json.RawMessage) (string, error) {
		refuse := func(code, why string) (string, error) {
			addontools.OutcomeFrom(ctx).Deny(code)
			return "", fmt.Errorf("%s: %s", contract.CapToolsWrite, why)
		}
		// A check of a wait runs on its own: a grant that the chat holds at
		// that moment is the grant of a turn, not of the check.
		if isProbe(ctx) {
			if !mayActFrom(ctx) {
				return refuse("no_grant", "no sender of this conversation is authorized for it: the people who set up this wait may not use it")
			}
			return run(ctx, args)
		}
		child, sub := ctx.Value(subCallKey{}).(string)
		// A sub-agent is judged by what it holds itself: the grant of the turn
		// that started it while that turn runs, else its own record. What runs
		// in the parent chat by now belongs to whoever asked for that, so a
		// sub-agent with neither must never reach the parent's record.
		who := rec.ID
		if sub {
			who = child
		}
		if by := s.onItsOwn(who); by != nil {
			b, ok := s.stillLetsAct(ctx, rec, by)
			s.recordStanding(b, by, ok)
			if !ok {
				return refuse(CodeConnectionPermissionOff, "the people who set up this work may no longer use this tool")
			}
			return run(ctx, args)
		}
		if err := allowOf(rec.ID).Require(contract.CapToolsWrite); err != nil {
			addontools.OutcomeFrom(ctx).Deny(s.deniedCode(rec.ID, contract.CapToolsWrite))
			return "", err
		}
		// A sub-agent runs on the tools of its parent chat, whose running turn
		// may be another sender's by now.
		if sub {
			if held, why := allowOf(child).Allow(contract.CapToolsWrite); !held {
				return refuse(s.deniedCode(child, contract.CapToolsWrite), why)
			}
		}
		return run(ctx, args)
	}
	return tool, true, ""
}

// recordStanding keeps the decision about a call of work that runs on a record
// with the other decisions about the senders of the connection. Typed work of
// the owner is not a decision about a sender.
func (s *Service) recordStanding(b connectors.Binding, by *session.SetBy, ok bool) {
	if by.Typed || b.ID == "" {
		return
	}
	ids := make([]string, len(by.Senders))
	for i, w := range by.Senders {
		ids[i] = w.ID
	}
	d := Decision{Capability: contract.CapToolsWrite, Allowed: ok}
	if ok {
		d.Via = "turn"
	} else {
		d.Code = CodeConnectionPermissionOff
		d.Reason = BlockSay(d.Code, d.Capability)
	}
	s.access.record(s.now(), b, ids, nil, d)
}
