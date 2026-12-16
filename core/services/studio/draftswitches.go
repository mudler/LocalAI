package studio

import (
	"context"
	"errors"

	"github.com/mudler/LocalAI/core/services/studio/connsets"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// The composer of a new chat shows the Tools and Skills menus before the chat
// exists. It lists what a chat on the chosen model (and saved agent) could
// switch, keeps the person's choices as a draft and sends them with the
// create request (CreateInput.Switches), so the chat is stored with them.

// DraftTools lists what a new chat on model, with the saved agent agentID when
// it is set, could use, every switch in its default state. The agent's model,
// when it has one, replaces model, as Create does.
func (s *Service) DraftTools(ctx context.Context, user, model, agentID string, sw Switches) (ToolsPanel, error) {
	return s.draftTools(ctx, user, model, agentID, sw, false)
}

// AgentFormTools is DraftTools with no agent, for the form that builds the
// lists of a saved agent. An agent may hold a connector for agents only, so
// the form offers it, which a new chat with no agent must not.
func (s *Service) AgentFormTools(ctx context.Context, user, model string, sw Switches) (ToolsPanel, error) {
	return s.draftTools(ctx, user, model, "", sw, true)
}

func (s *Service) draftTools(ctx context.Context, user, model, agentID string, sw Switches, forAgent bool) (ToolsPanel, error) {
	rec, err := s.draftRecord(ctx, user, model, agentID)
	if err != nil {
		return ToolsPanel{}, err
	}
	// The add-ons the person switched off in the composer free room under the
	// cap on add-on tools, so the panel answers for the chat that would start.
	clean, err := s.cleanSwitches(Switches{AddonsOff: sw.AddonsOff})
	if err != nil {
		return ToolsPanel{}, err
	}
	rec.AddonsOff = orNil(clean.AddonsOff)
	// The add-on gate reads the execution status. A draft has no chat, so the
	// scope has no conversation and the status says "draft".
	ctx, closeScope := s.executionScope(ctx, principal(user), rec.ID)
	defer closeScope()
	return s.toolsFor(ctx, user, rec, forAgent)
}

// DraftAddons lists the add-ons of a new chat as DraftTools does, and whether
// it could run commands at its first turn. sw are the switches the person made
// in the composer so far (only the add-ons, the built-in groups and the opt-in
// groups count): the chat would start with them, so the commands state and the
// add-on switches answer for them, for example "switched off" when the
// sandbox group is off. They are checked as Create checks them.
func (s *Service) DraftAddons(ctx context.Context, user, model, agentID string, sw Switches) ([]AddonInfo, Commands, error) {
	rec, err := s.draftRecord(ctx, user, model, agentID)
	if err != nil {
		return nil, Commands{}, err
	}
	clean, err := s.cleanSwitches(Switches{AddonsOff: sw.AddonsOff, BuiltinsOff: sw.BuiltinsOff, BuiltinsOn: sw.BuiltinsOn})
	if err != nil {
		return nil, Commands{}, err
	}
	rec.AddonsOff = orNil(clean.AddonsOff)
	rec.BuiltinsOff = orNil(clean.BuiltinsOff)
	rec.BuiltinsOn = mergeGroups(rec.BuiltinsOn, clean.BuiltinsOn)
	if rec.Connections, err = s.knownConnections(ctx, user, sw.Connections); err != nil {
		return nil, Commands{}, err
	}
	ctx, closeScope := s.executionScope(ctx, principal(user), rec.ID)
	defer closeScope()
	list, _, err := s.addonsFor(ctx, user, rec, s.scopeOf(ctx, rec))
	if err != nil {
		return nil, Commands{}, err
	}
	commands, err := s.commandsFor(ctx, principal(user), rec)
	if err != nil {
		return nil, Commands{}, err
	}
	return list, commands, nil
}

// draftRecord is the record a new chat would have, with no ID and no switch.
func (s *Service) draftRecord(ctx context.Context, user, model, agentID string) (session.ChatRecord, error) {
	rec := session.ChatRecord{Principal: principal(user), Kind: session.KindChat, Model: model, AgentID: agentID}
	if agentID == "" {
		return rec, nil
	}
	if s.d.Agents == nil {
		return rec, ErrAgentsOff
	}
	ag, err := s.chatAgent(ctx, principal(user), agentID)
	if err != nil {
		return rec, err
	}
	if ag.Model != "" {
		rec.Model = ag.Model
	}
	// The opt-in groups the agent starts with are on in the draft, as in the
	// chat CreateAs makes: none for an agent another person shared.
	rec.BuiltinsOn = mergeGroups(rec.BuiltinsOn, grantedOn(ag, ag.Principal != principal(user)))
	return rec, nil
}

// knownConnections is the connection sets of a draft as resolution reads
// them. A choice stays even when it names a connection the person cannot use
// now: resolution then gives what is left of the set or nothing, never the
// person's own account in its place, and a draft that outlived a deleted
// connection shows none selected instead of failing. A check that could not
// answer is the error, so a choice is never lost to a passing outage. An
// add-on ID of the wrong shape is dropped, and the sets are bounded like a
// saved choice.
func (s *Service) knownConnections(ctx context.Context, user string, m connsets.Sets) (connsets.Sets, error) {
	var out connsets.Sets
	for addon, ids := range m {
		if len(out) >= maxConnectionSwitches {
			break
		}
		if !addonIDShape.MatchString(addon) {
			continue
		}
		ids = connsets.Dedup(ids)
		if len(ids) > maxConnectionsPerAddon {
			ids = ids[:maxConnectionsPerAddon]
		}
		if len(ids) == 0 {
			continue
		}
		switch err := s.checkConnections(ctx, user, connsets.Sets{addon: ids}); {
		case err == nil, errors.Is(err, ErrBadConnection):
		default:
			return nil, err
		}
		if out == nil {
			out = connsets.Sets{}
		}
		out[addon] = ids
	}
	return out, nil
}
