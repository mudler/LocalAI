package studio

import (
	"context"
	"errors"
	"slices"

	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// agentSight is what the permission view can tell about the tools that a turn
// of the bot reaches and that gateSender holds to tools.write: MCP tools and
// the LocalAI client tools.
type agentSight struct {
	// acts says that the agent of the bot gives its chats such tools.
	acts bool
	// handover says that a turn of the owner's own accounts can hand work to
	// a saved agent that gives such tools. Those tools then run for what the
	// sender of that turn holds.
	handover bool
	// unread says that the agent, its connectors or the saved agents could
	// not be read, so a turn may reach more than the view counts.
	unread bool
}

// sightOf reads the tools of the agent of b and of the saved agents it may
// hand work to, with the reads and the rules that a turn uses.
func (c *Connectors) sightOf(ctx context.Context, b connectors.Binding) agentSight {
	s := c.svc
	if b.AgentID == "" || s.d.Agents == nil {
		return agentSight{}
	}
	ag, err := s.d.Agents.Get(ctx, principal(b.Owner), b.AgentID)
	if err == nil {
		ag, err = s.runtimeAgentVia(ctx, principal(b.Owner), ag, true)
	}
	if err != nil {
		return agentSight{unread: readFailed(err)}
	}
	mcp, err := s.agentMCP(ctx, b.Owner, ag)
	out := agentSight{acts: mcp || s.givesClientTools(ctx, b.Owner, ag), unread: readFailed(err)}
	// Only an account that the owner marked as their own starts a saved
	// agent from a messaging chat (see ownerTurn).
	now := c.o.Clock()
	if !out.acts && slices.ContainsFunc(b.Paired, func(p connectors.PairedSender) bool { return b.IsMe(p.SenderID, now) }) {
		out.handover, err = s.handsToActing(ctx, b.Owner, ag)
		out.unread = out.unread || readFailed(err)
	}
	return out
}

// readFailed says whether err leaves the answer open. An agent that is gone
// and a project that is not available are answers: a turn is refused too.
func readFailed(err error) bool {
	return err != nil && !errors.Is(err, agents.ErrNotFound) && !errors.Is(err, ErrProjectUnavailable)
}

// handsToActing says whether a chat of the agent ag in a messaging app may
// hand work to a saved agent that gives tools which gateSender holds, by the
// rules of spawn_agent.
func (s *Service) handsToActing(ctx context.Context, owner string, ag agents.Agent) (bool, error) {
	if s.handovers == nil {
		return false, nil
	}
	chat := session.ChatRecord{Principal: principal(owner), Origin: session.OriginConnector, AgentID: ag.ID,
		BuiltinsOn: grantedOn(ag, false), BuiltinsOff: ag.BuiltinsOff}
	if s.savedAgentsAllowed(ctx, chat) != nil {
		return false, nil
	}
	list, err := s.d.Agents.List(ctx, chat.Principal)
	if err != nil {
		return false, err
	}
	var failed error
	for _, other := range list {
		mcp, err := s.agentMCP(ctx, owner, other)
		if err != nil {
			failed = err
		}
		if (mcp || s.givesClientTools(ctx, owner, other)) && s.agentFitsChat(ctx, chat, other) == nil {
			return true, nil
		}
	}
	return false, failed
}

// notKnown is the answer of the view for a refusal that it cannot stand
// behind, with the reason of code.
func notKnown(b connectors.Binding, capability, code string) Decision {
	d := refusal(b, capability, code, "not known", nil)
	d.Unknown, d.Fix, d.ThenCheck = true, nil, nil
	return d
}
