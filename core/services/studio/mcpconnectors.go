package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	mcpendpoint "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/mcpapps"
)

// ConnectorTools is the user's own MCP servers as the chats see them. Both
// calls run as the user, who must have the MCP feature; the host decides.
type ConnectorTools interface {
	// List returns the user's connectors, without their secrets.
	List(ctx context.Context, user string) ([]mcpconns.Connector, error)
	// Resolve returns the tools of the connectors with these IDs, or of every
	// enabled connector of the user that is not for agents only with all. A
	// connector that cannot be used
	// (switched off, deleted, another user's, unreachable) is a phrase for a
	// note to the model, never an error.
	Resolve(ctx context.Context, user string, refs []string, all bool) (tools []mcpconns.Tool, missing []string)
}

// ModelMCPServer is an MCP server of the model's own configuration.
type ModelMCPServer struct {
	Name string
	// Auto says that a chat with no agent uses it by itself.
	Auto bool
	// Digest changes when the model's MCP configuration changes. Empty when
	// it is not known.
	Digest string
}

// ErrBadMCPSwitch means a switch names something that is not an MCP server or a
// connector, or there are too many switches.
var ErrBadMCPSwitch = errors.New("studio: an MCP switch is not valid")

// maxMCPSwitches bounds the MCP switches of one chat.
const maxMCPSwitches = 200

var (
	connectorSwitchShape = regexp.MustCompile(`^connector:[A-Za-z0-9_-]{1,64}$`)
	serverSwitchShape    = regexp.MustCompile(`^[^\x00-\x1f\x7f]{1,200}$`)
)

// SetMcpOff sets the MCP servers and connectors a chat has switched off,
// replacing the earlier list: a name for a server of the model, "connector:<id>"
// for a connector. A name appears once. A switch never adds a tool; for a chat
// with an agent it only narrows what the agent grants. The chat of another user
// is session.ErrNotFound.
func (s *Service) SetMcpOff(ctx context.Context, user, conv string, off []string) error {
	clean, err := cleanMcpSwitches(off)
	if err != nil {
		return err
	}
	return s.d.Store.SetMcpOff(ctx, principal(user), conv, clean)
}

// cleanMcpSwitches checks and dedups a list of MCP switches.
func cleanMcpSwitches(off []string) ([]string, error) {
	if len(off) > maxMCPSwitches {
		return nil, fmt.Errorf("%w: at most %d switches", ErrBadMCPSwitch, maxMCPSwitches)
	}
	seen := make(map[string]bool, len(off))
	clean := make([]string, 0, len(off))
	for _, n := range off {
		ok := serverSwitchShape.MatchString(n)
		if strings.HasPrefix(n, mcpconns.Prefix) {
			ok = connectorSwitchShape.MatchString(n)
		}
		if !ok {
			return nil, fmt.Errorf("%w: %q", ErrBadMCPSwitch, n)
		}
		if !seen[n] {
			seen[n] = true
			clean = append(clean, n)
		}
	}
	return clean, nil
}

// ModelMCPServerSwitch is a server of the model with the chat's switch.
type ModelMCPServerSwitch struct {
	Name        string
	Off, Usable bool
	Reason      string
}

// ConnectorSwitch is a connector of the user with the chat's switch.
type ConnectorSwitch struct {
	ID, Name    string
	Off, Usable bool
	Reason      string
	// PluginInstall is the plugin install that owns the connector, or "".
	PluginInstall string
}

// ToolsPanel is what a chat can use besides its built-in tools, each with the
// chat's switch: add-ons, the MCP servers of the model and the user's
// connectors. A chat with an agent lists only what the agent grants.
type ToolsPanel struct {
	// Builtins are the groups of built-in tools the chat can switch.
	Builtins   []BuiltinGroup
	Addons     []AddonInfo
	Servers    []ModelMCPServerSwitch
	Connectors []ConnectorSwitch
	// Off is the list of MCP switches in force.
	Off []string
	// Fallbacks are the built-in tools an installed add-on replaces but no
	// add-on serves in this chat now.
	Fallbacks []ToolFallback
	// Memory says whether memory works in this chat and, when it does not,
	// which level turned it off and where to turn it on.
	Memory MemoryReason
	// ToolCap is set when the add-on tool cap left tools out, and nil when
	// nothing is cut. Switching add-ons off for one chat does not bring them
	// back: the cap applies before the chat's switches.
	ToolCap *ToolCap
}

// Tools lists what a chat can use, with its switches.
func (s *Service) Tools(ctx context.Context, user, conv string) (ToolsPanel, error) {
	rec, err := s.getChatEffective(ctx, principal(user), conv)
	if err != nil {
		return ToolsPanel{}, err
	}
	return s.toolsFor(ctx, user, rec, false)
}

// toolsFor lists what the chat of rec can use, with its switches. forAgent is
// set for the form of a saved agent (see AgentFormTools).
func (s *Service) toolsFor(ctx context.Context, user string, rec session.ChatRecord, forAgent bool) (ToolsPanel, error) {
	conv := rec.ID
	ctx, closeScope := s.executionScope(ctx, principal(user), conv)
	defer closeScope()
	sc := s.scopeOf(ctx, rec)
	var err error
	var shadowing []session.Tool
	if sc == nil || !sc.deleted {
		shadowing, _, err = s.addonTools(ctx, s.chatActorFor(ctx, rec), rec, sc)
		if err != nil {
			return ToolsPanel{}, err
		}
	}
	p := ToolsPanel{Off: append([]string{}, rec.McpOff...), Builtins: s.builtinGroups(ctx, rec, shadowing), Memory: s.ChatMemory(ctx, rec)}
	if s.d.AddonTools != nil && (sc == nil || !sc.deleted) {
		p.Fallbacks, err = s.toolFallbacks(ctx, rec, shadowing, s.shadowersFor(ctx, principal(user)))
		if err != nil {
			return ToolsPanel{}, err
		}
	}
	if p.Addons, p.ToolCap, err = s.addonsFor(ctx, user, rec, sc); err != nil {
		return p, err
	}
	off := set(rec.McpOff)
	granted := func(name string) bool { return sc == nil }
	var grantedIDs []string
	if sc != nil {
		have := map[string]bool{}
		for _, n := range sc.mcp {
			have[n] = true
			if id, ok := strings.CutPrefix(n, mcpconns.Prefix); ok {
				grantedIDs = append(grantedIDs, id)
			}
		}
		granted = func(name string) bool { return have[name] }
	}

	if s.d.MCPServers != nil {
		listed := map[string]bool{}
		for _, m := range s.d.MCPServers(ctx, principal(user), rec.Model) {
			listed[m.Name] = true
			if !granted(m.Name) {
				continue
			}
			sw := ModelMCPServerSwitch{Name: m.Name, Off: off[m.Name], Usable: m.Auto || sc != nil}
			if !sw.Usable {
				sw.Reason = "the model does not use this server unless a saved agent names it"
			}
			p.Servers = append(p.Servers, sw)
		}
		if sc != nil {
			for _, n := range sc.mcp {
				if !strings.HasPrefix(n, mcpconns.Prefix) && !listed[n] {
					p.Servers = append(p.Servers, ModelMCPServerSwitch{Name: n, Off: off[n], Reason: "the model has no such server"})
				}
			}
		}
	}

	if s.d.Connectors != nil {
		mine, err := s.d.Connectors.List(ctx, principal(user))
		if err != nil {
			s.log.Warn("studio: connectors unavailable", "chat", conv, "error", err)
		}
		byID := map[string]mcpconns.Connector{}
		for _, c := range mine {
			byID[c.ID] = c
		}
		add := func(c mcpconns.Connector) {
			sw := ConnectorSwitch{ID: c.ID, Name: c.Name, Off: off[mcpconns.Prefix+c.ID], Usable: c.Enabled, PluginInstall: c.PluginInstallID}
			if !c.Enabled {
				sw.Reason = "switched off on the Connectors page"
			}
			p.Connectors = append(p.Connectors, sw)
		}
		// A plugin's connector shows while its plugin contributes to the
		// chat: on for the user, not switched off here, granted by the agent.
		plugged := s.pluginConnectorInstalls(ctx, principal(user), rec, sc, false)
		for _, c := range mine {
			if c.PluginInstallID != "" && plugged[c.PluginInstallID] {
				add(c)
			}
		}
		if sc == nil {
			for _, c := range mine {
				// A connector for agents only is never a tool of a chat
				// with no agent, so it is not offered as a switch there.
				if c.PluginInstallID == "" && (!c.AgentsOnly || forAgent) {
					add(c)
				}
			}
		} else {
			for _, id := range grantedIDs {
				if c, ok := byID[id]; ok {
					add(c)
				} else {
					p.Connectors = append(p.Connectors, ConnectorSwitch{ID: id, Name: id, Off: off[mcpconns.Prefix+id], Reason: "deleted"})
				}
			}
		}
	} else if sc != nil {
		for _, id := range grantedIDs {
			p.Connectors = append(p.Connectors, ConnectorSwitch{ID: id, Name: id, Off: off[mcpconns.Prefix+id], Reason: "connectors are not available"})
		}
	}
	return p, nil
}

// connectorTools is startConnectorTools for a caller that does nothing while
// the connectors answer.
func (s *Service) connectorTools(ctx context.Context, a workspace.Actor, rec session.ChatRecord, sc *scope, refs []string, off map[string]bool, have []session.Tool) ([]session.Tool, []string) {
	return s.startConnectorTools(ctx, a, rec, sc, refs, off)(have)
}

// startConnectorTools turns the tools of the user's connectors into chat tools.
// A chat with no agent gets every enabled connector that is not switched off and
// not for agents only; a chat with an agent gets the ones in refs (already less
// the switched-off), whether or not they are for agents only. The connectors
// are asked at once; the returned function names their tools beside have, the
// tools the chat has already.
func (s *Service) startConnectorTools(ctx context.Context, a workspace.Actor, rec session.ChatRecord, sc *scope, refs []string, off map[string]bool) func(have []session.Tool) ([]session.Tool, []string) {
	nothing := func(missing []string) func([]session.Tool) ([]session.Tool, []string) {
		return func([]session.Tool) ([]session.Tool, []string) { return nil, missing }
	}
	if s.d.Connectors == nil {
		if sc == nil {
			return nothing(nil)
		}
		return nothing(prefixed("MCP connector", refs))
	}
	// The connectors of the plugins that contribute to the chat come with
	// the plugin: a chat with an agent gets them when the agent grants the
	// plugin, without an entry in its MCP list.
	plugged := s.pluginConnectorInstalls(ctx, a.Principal, rec, sc, true)
	if sc == nil || len(plugged) > 0 {
		mine, err := s.d.Connectors.List(ctx, a.Principal)
		if err != nil {
			s.log.Warn("studio: connectors unavailable", "chat", a.ChatID, "error", err)
			if sc == nil {
				return nothing(nil)
			}
		}
		for _, c := range mine {
			if !c.Enabled || off[mcpconns.Prefix+c.ID] {
				continue
			}
			if c.PluginInstallID != "" {
				if plugged[c.PluginInstallID] {
					refs = append(refs, c.ID)
				}
				continue
			}
			if sc == nil && !c.AgentsOnly {
				refs = append(refs, c.ID)
			}
		}
	}
	if len(refs) == 0 {
		return nothing(nil)
	}
	type resolved struct {
		defs    []mcpconns.Tool
		missing []string
	}
	answer := startBounded(ctx, s.log, func() resolved {
		defs, missing := s.d.Connectors.Resolve(ctx, a.Principal, refs, false)
		return resolved{defs, missing}
	})
	return func(have []session.Tool) ([]session.Tool, []string) {
		got, ok := answer()
		if !ok {
			late := prefixed("MCP connector", refs)
			for i := range late {
				late[i] += " (did not answer in time)"
			}
			return nil, late
		}
		return s.nameConnectorTools(a, got.defs, have), got.missing
	}
}

// nameConnectorTools makes the chat tools of the tools of the connectors.
func (s *Service) nameConnectorTools(a workspace.Actor, defs []mcpconns.Tool, have []session.Tool) []session.Tool {

	// A name that is reserved is dropped. A name two connectors share, or that
	// a tool of the chat has already, gets the connector's name in front, so
	// that no tool hides another.
	taken := map[string]bool{}
	for _, t := range have {
		taken[t.Name] = true
	}
	uses := map[string]int{}
	var ok []mcpconns.Tool
	for _, d := range defs {
		if mcpendpoint.IsAddonToolName(d.Name) || reservedToolNames[d.Name] {
			s.log.Warn("studio: a connector tool takes a reserved name and was dropped", "chat", a.ChatID, "connector", d.ConnectorID, "tool", d.Name)
			continue
		}
		if !mcpapps.ParseUI(d.Meta).ForModel() {
			continue // a tool for the app only is never offered to the model
		}
		uses[d.Name]++
		ok = append(ok, d)
	}
	var tools []session.Tool
	for _, d := range ok {
		name := d.Name
		if uses[name] > 1 || taken[name] {
			name = prefixName(d.Connector, d.Name)
			if mcpendpoint.IsAddonToolName(name) || reservedToolNames[name] || taken[name] {
				s.log.Warn("studio: a connector tool could not get a free name and was dropped", "chat", a.ChatID, "connector", d.ConnectorID, "tool", d.Name)
				continue
			}
		}
		taken[name] = true
		run := s.connectorRun(a, d)
		if ui := mcpapps.ParseUI(d.Meta); ui.ResourceURI != "" && d.RunApp != nil {
			run = plainRun(withApp(mcpconns.Prefix+d.ConnectorID, d.Name, ui, d.RunApp))
		}
		tools = append(tools, session.Tool{
			Name: name, Description: d.Description, Schema: d.Schema, Source: mcpconns.Prefix + d.ConnectorID + "/" + d.Name,
			SourceTitle: d.Connector,
			Run: func(ctx context.Context, args json.RawMessage) (string, error) {
				out, saved, err := run(ctx, args)
				if err != nil {
					return "", err
				}
				return joinToolOutput(out, saved), nil
			},
		})
	}
	return tools
}

// connectorCall runs a tool of a connector and returns its text and the lines
// about the files it saved.
type connectorCall func(ctx context.Context, args json.RawMessage) (out, saved string, err error)

// plainRun is a connectorCall that saves no files.
func plainRun(run func(context.Context, json.RawMessage) (string, error)) connectorCall {
	return func(ctx context.Context, args json.RawMessage) (string, string, error) {
		out, err := run(ctx, args)
		return out, "", err
	}
}

// connectorRun is the call of d for the chat of a. The files of a result are
// saved in the chat's work folder (see saveToolFiles).
func (s *Service) connectorRun(a workspace.Actor, d mcpconns.Tool) connectorCall {
	if d.RunFiles == nil {
		return plainRun(d.Run)
	}
	return func(ctx context.Context, args json.RawMessage) (string, string, error) {
		out, files, err := d.RunFiles(ctx, args)
		if err != nil || len(files) == 0 || noteProbeFiles(ctx, files) {
			return out, "", err
		}
		return out, s.saveToolFiles(ctx, a, files), nil
	}
}

// joinToolOutput is the text of a tool followed by the lines about its files,
// within session.MaxOutput. The text is what is cut: without the paths the
// model cannot use the files.
func joinToolOutput(out, saved string) string {
	limit := session.MaxOutput
	if saved != "" {
		limit -= len(saved) + 1
	}
	if len(out) > limit {
		const cut = "\n[output cut]"
		if saved != "" {
			limit -= len(cut)
		}
		out = session.CapText(out, limit) + cut
	}
	return withNudge(out, saved)
}

var nonToolChar = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// prefixName is "<connector>_<tool>" in the characters a tool name may have, at
// most 64 of them.
func prefixName(connector, tool string) string {
	p := strings.ToLower(strings.Trim(nonToolChar.ReplaceAllString(connector, "-"), "-_"))
	if p == "" {
		p = "connector"
	}
	name := p + "__" + tool
	if len(name) > 64 {
		name = name[:64]
	}
	return name
}
