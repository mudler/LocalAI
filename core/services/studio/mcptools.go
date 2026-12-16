package studio

import (
	"context"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	mcpendpoint "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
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
// search, and with the grants that could not be used and the tools held back.
// The turn adds to held what it refuses later (see localaiTurn). It is nil
// when no tool was asked for.
func (s *Service) scopedHostTools(ctx context.Context, a workspace.Actor) (tools, conns []session.Tool, missing []string, held *heldTools, err error) {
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
	// The MCP servers are asked while the add-ons are listed: neither waits
	// for the other.
	join := s.startMCPTools(ctx, a, rec, sc)
	// The chat's switches of the built-in groups also take away the add-on
	// tool that replaces bash, and the collection tools.
	hidden := s.hiddenFor(ctx, rec)
	t, m, refused, err := s.addonToolsHeld(ctx, a, rec, sc)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	tools, missing = append(tools, dropHidden(t, hidden)...), append(missing, m...)
	if !hidden[collectionToolNames[0]] {
		t, m = s.collectionTools(ctx, a, sc, rec.Collections)
		tools, missing = append(tools, t...), append(missing, m...)
	}
	t, conns, m = join(tools)
	// MCP tools are external: an unattended run needs act.spend for them, and
	// the sender of a messaging chat needs tools.write.
	t, conns = s.gateExternalAct(ctx, rec, t), s.gateExternalAct(ctx, rec, conns)
	t = s.gateSender(rec, sc != nil, heldMCP, "MCP tools", t, refused)
	conns = s.gateSender(rec, sc != nil, heldMCP, "MCP tools", conns, refused)
	return append(tools, t...), conns, append(missing, m...), refused, nil
}

// gateSender holds tools of a messaging chat to tools.write, as gateAddonTool
// holds an action of an add-on: a tool that the sender of the turn may not use
// is left out and named in held, under label, and a call checks again. It is
// the one rule of the MCP tools and of the LocalAI client tools, and every
// such tool counts as an action. An MCP server describes its own tools, so
// nothing it says about one, the read-only annotation included, makes an
// exception. given says that the chat has a saved agent, which names the
// servers and connectors of the chat: that stands for the connection of an
// add-on in the implied-write rule (see impliedWrite).
func (s *Service) gateSender(rec session.ChatRecord, given bool, source, label string, tools []session.Tool, held *heldTools) []session.Tool {
	if rec.Origin != session.OriginConnector {
		return tools
	}
	var out []session.Tool
	for _, t := range tools {
		gated, ok, why := s.gateTool(t, contract.CapToolsWrite, rec.ID, func(chat string) func(string) (bool, string) {
			return s.agentToolsAllow(chat, given)
		})
		if !ok {
			held.addFrom(source, label, t.Name, strings.TrimSuffix(why, "."))
			continue
		}
		out = append(out, gated)
	}
	return out
}

// senderMayAct says whether gateSender would leave a tool of the chat in place
// now. It is for what comes with such tools, as the skill that teaches them.
func (s *Service) senderMayAct(rec session.ChatRecord, given bool) bool {
	if rec.Origin != session.OriginConnector {
		return true
	}
	ok, _ := builtins.Chat{Allow: s.agentToolsAllow(rec.ID, given)}.Holds(contract.CapToolsWrite)
	return ok
}

// agentToolsAllow is senderAllow for the MCP tools and the LocalAI client
// tools, which a message that the owner typed at the web UI holds too (see
// turnGrant.Typed). A turn that also holds a message of a sender follows the
// senders.
func (s *Service) agentToolsAllow(chat string, given bool) func(string) (bool, string) {
	allow := s.senderAllow(chat, given, false)
	return func(capability string) (bool, string) {
		g, found := s.access.get(chat)
		if !found || !g.Typed {
			return allow(capability)
		}
		if g.With == nil {
			return true, ""
		}
		if ok, _ := addonGate(*g.With, capability, given, false); ok {
			return true, ""
		}
		if why := g.With.Denied[capability]; why != "" {
			return false, why
		}
		return allow(capability)
	}
}

// agentGiven says whether the chat has a saved agent: the given of gateSender.
func (s *Service) agentGiven(ctx context.Context, rec session.ChatRecord) bool {
	sc := s.scopeOf(ctx, rec)
	return sc != nil && !sc.deleted
}

// mcpBuildBudget is how long a build of a chat's tools waits for the MCP
// servers. A server that has not answered by then is left out of the turn and
// named to the model; its connection goes on, for the next one.
var mcpBuildBudget = 15 * time.Second

// startMCPTools gives the chat its MCP tools: those of the model's own
// servers and those of the user's connectors, less what the chat switched off.
// A chat with a saved agent gets only the servers and connectors the agent
// names; a name with the prefix "connector:" is a connector, any other is a
// server of the model. A server that cannot be reached gives no tools and a
// warning; it never fails the chat. The servers are asked at once, side by
// side; the returned function waits for them. Its argument lists the tools the
// chat has already, so that a name is never taken twice. The tools of the
// model's servers and those of the connectors come back apart.
func (s *Service) startMCPTools(ctx context.Context, a workspace.Actor, rec session.ChatRecord, sc *scope) func(have []session.Tool) (tools, conns []session.Tool, missing []string) {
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
	type found struct {
		tools   []session.Tool
		missing []string
	}
	model := startBounded(ctx, s.log, func() found {
		tools, missing := s.modelMCPTools(ctx, a, rec, sc, servers, off)
		return found{tools, missing}
	})
	connectors := s.startConnectorTools(ctx, a, rec, sc, refs, off)
	return func(have []session.Tool) ([]session.Tool, []session.Tool, []string) {
		m, ok := model()
		if !ok {
			late := prefixed("MCP server", servers)
			if len(late) == 0 {
				late = []string{"the MCP servers of the model"}
			}
			for i := range late {
				late[i] += " (did not answer in time)"
			}
			m.missing = late
		}
		conns, cm := connectors(append(append([]session.Tool(nil), have...), m.tools...))
		return m.tools, conns, append(m.missing, cm...)
	}
}

// startBounded runs f at once, beside the caller, and returns a function that
// gives its result. It reports false when f did not answer within
// mcpBuildBudget of the start, or ctx ended.
func startBounded[T any](ctx context.Context, log *slog.Logger, f func() T) func() (T, bool) {
	out := make(chan T, 1)
	begin, budget := time.Now(), mcpBuildBudget
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Error("studio: listing tools failed", "panic", r, "stack", string(debug.Stack()))
				var none T
				out <- none
			}
		}()
		out <- f()
	}()
	return func() (T, bool) {
		select {
		case v := <-out:
			return v, true
		default:
		}
		t := time.NewTimer(time.Until(begin.Add(budget)))
		defer t.Stop()
		select {
		case v := <-out:
			return v, true
		case <-t.C:
		case <-ctx.Done():
		}
		var none T
		return none, false
	}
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
