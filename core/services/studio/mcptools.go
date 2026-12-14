package studio

import (
	"context"
	"slices"
	"strings"

	mcpendpoint "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// reservedToolNames are the names the service owns. A tool from another source
// cannot take one, so the model always gets the real thing.
var reservedToolNames = map[string]bool{"spawn_agent": true, proposeTriggerName: true, listTriggersName: true, updateTriggerName: true, deleteTriggerName: true, listConnectionsName: true, startLoopName: true, waitForName: true, waitAgentsName: true,
	webSearchName: true, webFetchName: true, listAgentsName: true, handoverJobsName: true,
	toolSearchName: true, toolDescribeName: true, toolCallName: true}

// hostTools returns the tools a conversation has besides the ones the service
// adds itself: those from Deps.HostTools, the add-on tools of its user, the
// collection tools and the MCP tools of its model. A chat with a saved agent
// gets only what the agent grants. The second result lists the grants that
// could not be used, as phrases for a note to the model.
func (s *Service) hostTools(ctx context.Context, a workspace.Actor) ([]session.Tool, error) {
	tools, conns, _, _, err := s.scopedHostTools(ctx, a)
	return append(tools, conns...), err
}

// scopedHostTools is hostTools with the tools of the user's MCP connectors
// apart (conns, already gated), so that a turn can put them behind the tool
// search, and with the grants that could not be used and the add-ons held back.
func (s *Service) scopedHostTools(ctx context.Context, a workspace.Actor) (tools, conns []session.Tool, missing []string, held []builtins.Built, err error) {
	rec, err := s.getChatEffective(ctx, a.Principal, a.ChatID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	sc := s.scopeOf(ctx, rec)
	if s.d.HostTools != nil {
		ts, err := s.d.HostTools(ctx, a)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		tools = append(tools, ts...)
	}
	if sc != nil && sc.deleted {
		return tools, nil, []string{"the agent of this chat was deleted"}, nil, nil
	}
	// The chat's switches of the built-in groups also take away the add-on
	// tool that replaces bash, and the collection tools.
	hidden := s.hiddenFor(ctx, rec)
	t, m, held, err := s.addonToolsHeld(ctx, a, rec, sc)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	tools, missing = append(tools, dropHidden(t, hidden)...), append(missing, m...)
	if !hidden[collectionToolNames[0]] {
		t, m = s.collectionTools(ctx, a, sc, rec.Collections)
		tools, missing = append(tools, t...), append(missing, m...)
	}
	t, conns, m = s.mcpTools(ctx, a, rec, sc, tools)
	// MCP tools are external: an unattended run needs act.spend for them.
	t, conns = s.gateExternalAct(ctx, rec, t), s.gateExternalAct(ctx, rec, conns)
	return append(tools, t...), conns, append(missing, m...), held, nil
}

// mcpTools gives the chat its MCP tools: those of the model's own servers and
// those of the user's connectors, less what the chat switched off. A chat with
// a saved agent gets only the servers and connectors the agent names; a name
// with the prefix "connector:" is a connector, any other is a server of the
// model. A server that cannot be reached gives no tools and a warning; it never
// fails the chat. have lists the tools the chat has already, so that a name
// is never taken twice. The tools of the model's servers and those of the
// connectors come back apart.
func (s *Service) mcpTools(ctx context.Context, a workspace.Actor, rec session.ChatRecord, sc *scope, have []session.Tool) (tools, conns []session.Tool, missing []string) {
	off := set(rec.McpOff)
	var servers, refs []string
	if sc != nil {
		for _, n := range sc.mcp {
			if off[n] {
				continue
			}
			if id, ok := strings.CutPrefix(n, mcpconns.Prefix); ok {
				refs = append(refs, id)
			} else {
				servers = append(servers, n)
			}
		}
	}
	tools, missing = s.modelMCPTools(ctx, a, rec, sc, servers, off)
	conns, cm := s.connectorTools(ctx, a, rec, sc, refs, off, append(append([]session.Tool(nil), have...), tools...))
	return tools, conns, append(missing, cm...)
}

// modelMCPTools turns the MCP tools of the conversation's model into chat
// tools. The executor is built each time: it reuses cached MCP sessions.
func (s *Service) modelMCPTools(ctx context.Context, a workspace.Actor, rec session.ChatRecord, sc *scope, servers []string, off map[string]bool) ([]session.Tool, []string) {
	if s.d.MCP == nil {
		return nil, nil
	}
	var only []string
	limited := sc != nil
	if sc != nil {
		if len(servers) == 0 {
			return nil, nil
		}
		only = servers
	} else if s.d.MCPServers != nil && len(off) > 0 {
		// A chat with no agent uses the servers the model picks by itself. To
		// leave some out, ask for the others by name.
		var auto, kept []string
		for _, m := range s.d.MCPServers(ctx, a.Principal, rec.Model) {
			if m.Auto {
				auto = append(auto, m.Name)
				if !off[m.Name] {
					kept = append(kept, m.Name)
				}
			}
		}
		if len(kept) < len(auto) {
			if len(kept) == 0 {
				return nil, nil
			}
			only, limited = kept, true
		}
	}
	exec, absent := s.d.MCP(ctx, a.Principal, rec.Model, only, limited)
	missing := prefixed("MCP server", absent)
	if exec == nil || !exec.HasTools() {
		return nil, missing
	}
	tools, err := s.toolsOfApps(ctx, a.ChatID, exec, true)
	if err != nil {
		s.log.Warn("studio: MCP tools unavailable", "chat", a.ChatID, "model", rec.Model, "error", err)
		return nil, missing
	}
	src := s.modelMCPSource(ctx, a.Principal, rec.Model, only)
	namer, _ := exec.(mcpendpoint.ServerNamer)
	for i := range tools {
		tools[i].Source = src
		if namer != nil {
			tools[i].Server = namer.ServerOf(tools[i].Name)
		}
	}
	return tools, missing
}

// modelMCPSource names the servers that serve the MCP tools of a model: the
// model, the servers asked for (all of them when only is empty) and a digest
// of the model's MCP configuration, so a change of any of them is a new
// source.
func (s *Service) modelMCPSource(ctx context.Context, user, model string, only []string) string {
	names := slices.Clone(only)
	digest := ""
	if s.d.MCPServers != nil {
		for _, m := range s.d.MCPServers(ctx, user, model) {
			if len(only) == 0 {
				names = append(names, m.Name)
			}
			digest = m.Digest
		}
	}
	slices.Sort(names)
	return "mcp:" + model + ":" + strings.Join(slices.Compact(names), ",") + ":" + digest
}
