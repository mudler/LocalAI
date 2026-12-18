package studio

import (
	"context"

	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/datareach"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// Reach says where the data of a chat can go: it stays on this server, tools
// of the chat send some of it to other services, or the model is served
// outside (see datareach for the rules). It reads the chat's tools panel, its
// network and the model configurations, so it costs what GET
// /api/chats/{id}/tools and GET /api/chats/{id}/egress cost together. The chat
// of another user is session.ErrNotFound.
func (s *Service) Reach(ctx context.Context, user, conv string) (datareach.Result, error) {
	rec, err := s.getChatEffective(ctx, principal(user), conv)
	if err != nil {
		return datareach.Result{}, err
	}
	panel, err := s.toolsFor(ctx, user, rec, false)
	if err != nil {
		return datareach.Result{}, err
	}
	net, err := s.Egress(ctx, user, conv)
	if err != nil {
		return datareach.Result{}, err
	}
	return s.classifyReach(ctx, rec, panel, net), nil
}

// DraftReach is Reach for a chat that does not exist yet, with the switches
// the person made in the composer so far, as DraftAddons takes them.
func (s *Service) DraftReach(ctx context.Context, user, model, agentID string, sw Switches) (datareach.Result, error) {
	rec, err := s.draftRecord(ctx, user, model, agentID)
	if err != nil {
		return datareach.Result{}, err
	}
	clean, err := s.cleanSwitches(Switches{AddonsOff: sw.AddonsOff, McpOff: sw.McpOff, BuiltinsOff: sw.BuiltinsOff, BuiltinsOn: sw.BuiltinsOn})
	if err != nil {
		return datareach.Result{}, err
	}
	rec.AddonsOff = orNil(clean.AddonsOff)
	rec.McpOff = orNil(clean.McpOff)
	rec.BuiltinsOff = orNil(clean.BuiltinsOff)
	rec.BuiltinsOn = mergeGroups(rec.BuiltinsOn, clean.BuiltinsOn)
	if rec.Connections, err = s.knownConnections(ctx, user, sw.Connections); err != nil {
		return datareach.Result{}, err
	}
	panel, err := s.draftPanel(ctx, user, rec)
	if err != nil {
		return datareach.Result{}, err
	}
	net, err := s.DraftEgress(ctx, user, model, agentID)
	if err != nil {
		return datareach.Result{}, err
	}
	return s.classifyReach(ctx, rec, panel, net), nil
}

func (s *Service) draftPanel(ctx context.Context, user string, rec session.ChatRecord) (ToolsPanel, error) {
	ctx, closeScope := s.executionScope(ctx, principal(user), rec.ID)
	defer closeScope()
	return s.toolsFor(ctx, user, rec, false)
}

// classifyReach fills the input of datareach.Classify from what the chat
// lists, and keeps the upstream host of a proxy for administrators: it is
// part of the instance's configuration, which other people do not read.
func (s *Service) classifyReach(ctx context.Context, rec session.ChatRecord, panel ToolsPanel, net EgressView) datareach.Result {
	in := datareach.Input{Chain: s.modelReach(rec.Model)}
	for _, g := range panel.Builtins {
		in.Groups = append(in.Groups, datareach.Group{Name: g.Group, On: !g.Off && g.Usable, Provider: g.Provider})
		if g.Group == builtins.GroupShell && !g.Off && g.Usable {
			sh := &datareach.Shell{Host: net.AppliesReason == EgressAppliesHost || g.Provider == BuiltinProvider,
				Enforced: net.Applies, Preset: string(net.Effective)}
			if g.Provider != BuiltinProvider && g.Provider != MixedProvider {
				sh.Addon = g.Provider
			}
			for _, r := range net.Rules {
				if r.Allow && !r.AboveLimit {
					sh.AllowRules++
				}
			}
			in.Shell = sh
		}
	}
	for _, a := range panel.Addons {
		if a.Off || a.Tools == 0 || (a.Credentialed && len(a.Enabled.Items) == 0) {
			continue
		}
		in.Addons = append(in.Addons, datareach.Addon{ID: a.ID, Title: a.Title, Connections: len(a.Enabled.Items)})
	}
	for _, m := range panel.Servers {
		if !m.Off && m.Usable {
			in.MCPServers = append(in.MCPServers, m.Name)
		}
	}
	for _, c := range panel.Connectors {
		if !c.Off && c.Usable {
			in.Connectors = append(in.Connectors, datareach.Connector{ID: c.ID, Name: c.Name})
		}
	}
	if s.d.HelperModels != nil {
		for group, names := range s.d.HelperModels(rec.Model) {
			for _, n := range names {
				if n != "" {
					if in.Helpers == nil {
						in.Helpers = map[string][][]datareach.ModelHop{}
					}
					in.Helpers[group] = append(in.Helpers[group], s.modelReach(n))
				}
			}
		}
	}
	if s.d.RemoteModels != nil {
		in.RemoteModels = s.d.RemoteModels()
	}
	out := datareach.Classify(in)
	if !s.isAdmin(ctx, rec.Principal) {
		for i := range out.Reasons {
			out.Reasons[i].Upstream = ""
		}
	}
	return out
}

// modelReach is the serving chain of model; empty when it is not known.
func (s *Service) modelReach(model string) []datareach.ModelHop {
	if s.d.ModelReach == nil || model == "" {
		return nil
	}
	return s.d.ModelReach(model)
}
