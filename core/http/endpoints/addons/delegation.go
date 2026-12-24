// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
	"gorm.io/gorm"
)

// DelegationNotifyUsing is the chat that messages go to when the person chose
// none.
type DelegationNotifyUsing struct {
	Chat string `json:"chat" example:"123456"`
	// Source is "paired" (the only paired chat) or "allowed" (the only allowed
	// person who wrote to the bot directly).
	Source string `json:"source" example:"paired"`
}

type DelegationChannel struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// DelegationBindingOption is a connection of the caller that an add-on may
// write to.
type DelegationBindingOption struct {
	Channels    []DelegationChannel `json:"channels"`
	NotifyLabel string              `json:"notifyLabel,omitempty"`
	Unavailable bool                `json:"unavailable,omitempty"`
	ID          string              `json:"id" example:"b-7f3a"`
	Kind        string              `json:"kind" example:"telegram"`
	Name        string              `json:"name" example:"My bot"`
	// Enabled and NotifyChat say whether a message can go now: the connection
	// is on and has a chat for notifications.
	Enabled    bool `json:"enabled"`
	NotifyChat bool `json:"notifyChat"`
	// NotifyUsing is set when the person set no chat and the host took one
	// without a doubt: messages go there, and the page says so. Not stored.
	NotifyUsing *DelegationNotifyUsing `json:"notifyUsing,omitempty"`
	// Buttons says whether the platform shows actions as buttons.
	Buttons bool `json:"buttons"`
}

// DelegationResponse is what the caller delegated to one add-on.
type DelegationResponse struct {
	NotificationDestinations bool `json:"notificationDestinations"`
	// Asks are the delegated host operations the add-on asks for.
	Asks []string `json:"asks" example:"connector.notify,model.chat"`
	// Delegation is the ID the add-on uses, or "" when the caller chose
	// nothing.
	Delegation string `json:"delegation"`
	Binding    string `json:"binding"`
	Model      string `json:"model"`
	// Places are the destinationIds of the places the caller granted, so that
	// a page can tell that taking the delegation back would remove them.
	Places []string `json:"places"`
	// Bindings are the caller's connections that the add-on may be given.
	Bindings []DelegationBindingOption `json:"bindings"`
	// Agent is the caller's saved agent that agent.run runs (the first, when
	// there are several; see DelegatedAgents), and AgentTools the tools its
	// runs may call. A tool not listed is off. A tool the
	// caller allowed whose source or definition changed since is not in
	// AgentTools but in ToolsChanged: it is off until the caller allows it
	// again.
	Agent        string   `json:"agent"`
	AgentTools   []string `json:"agentTools"`
	ToolsChanged []string `json:"toolsChanged"`
	// Reconfirm says that the caller must look at the choice again: an
	// allowed tool changed or is gone, or the agent gained an act grant that
	// its runs do not hold until the caller saves again.
	Reconfirm bool `json:"reconfirm"`
	// Agents are the caller's own saved agents, when the add-on asks for
	// agent.run.
	Agents []DelegationAgentOption `json:"agents"`
	// ServerRunsAtOnce is the most agent runs the server allows at once, for
	// the line "The server allows N" beside an agent that has no limit of its
	// own. Omitted when the host does not tell it.
	ServerRunsAtOnce int `json:"serverRunsAtOnce,omitempty" example:"32"`
	// ToolChoices are the tools of the agent, from which the caller picks
	// the allowed ones: of the agent named by the "agent" query parameter,
	// else of the delegated agent.
	ToolChoices []DelegationToolOption `json:"toolChoices"`
	// ToolActs are the act grants of the agent of toolChoices now: what its
	// runs may hold at most if the person saves.
	ToolActs []string `json:"toolActs"`
	// ToolChoicesUnavailable says that the tools of that agent cannot be read
	// now, so toolChoices is empty for that reason.
	ToolChoicesUnavailable bool `json:"toolChoicesUnavailable,omitempty"`
	// AgentGone says that the delegated agent no longer exists, so its runs
	// are refused.
	AgentGone bool `json:"agentGone,omitempty"`
	// DelegatedAgents are all the delegated agents, the first one first, each
	// with what agent, agentTools, toolsChanged, reconfirm and agentGone say
	// for the first.
	DelegatedAgents []DelegatedAgentState `json:"delegatedAgents"`
	// SeveralAgents says that the add-on may be given more than one agent:
	// it declares feature level 24.
	SeveralAgents bool `json:"severalAgents,omitempty"`
	// InheritTools says that the add-on lets runs follow the agent's tools
	// (capabilities.delegation.runTools), so toolMode "inherit" may be saved.
	InheritTools bool `json:"inheritTools,omitempty"`
	// ToolNamesShown says that the add-on is told the names of the ticked
	// tools (see showToolNames).
	ToolNamesShown bool `json:"toolNamesShown"`
	// ToolCalls says that the add-on may run the ticked reading tools itself
	// (tool.call).
	ToolCalls bool `json:"toolCalls"`
	// Conversations says that the add-on may post into the conversations in
	// which the caller used it (conversation.post).
	Conversations bool `json:"conversations"`
	// Inbox says that the add-on may add notifications to the caller's inbox
	// (inbox.post), and that a message of connector.notify that no chosen
	// connection can take goes to the inbox.
	Inbox bool `json:"inbox"`
	// Connections are the connections the add-on's messages go to, the first
	// one (binding) first, each with the purposes it carries. A choice saved
	// before purposes is its binding with no purpose: every purpose.
	Connections []DelegationConnection `json:"connections"`
	// Purposes are what the add-on's messages are for, and Roles the roles
	// that its agents can have, as the add-on declares them
	// (capabilities.delegation). Empty when it declares none.
	Purposes []DelegationKeyView `json:"purposes"`
	Roles    []DelegationKeyView `json:"roles"`
	// Resource is the add-on's word for its resources, when it declares one.
	Resource *DelegationNounView `json:"resource,omitempty"`
	// InboxRemindersOnly says that the inbox shown here was chosen for
	// reminders only and that the add-on now asks for an operation that would
	// use it. It does not use it until the person saves again.
	InboxRemindersOnly bool `json:"inboxRemindersOnly,omitempty"`
	// ConnectionsRemindersOnly says the same of the connections shown here.
	ConnectionsRemindersOnly bool `json:"connectionsRemindersOnly,omitempty"`
}

// DelegatedAgentState is one delegated agent as its owner reads it.
type DelegatedAgentState struct {
	Agent string `json:"agent" example:"a1b2c3"`
	// Roles are the roles of the add-on that the person gave the agent.
	Roles        []string `json:"roles"`
	AgentTools   []string `json:"agentTools"`
	ToolsChanged []string `json:"toolsChanged"`
	Reconfirm    bool     `json:"reconfirm"`
	AgentGone    bool     `json:"agentGone,omitempty"`
	// ToolsUnavailable says that the tools of the agent cannot be read now,
	// for example because its folder was deleted. AgentTools are then the
	// tools the person allowed, as stored. A save may keep them or take some
	// away, but cannot add one.
	ToolsUnavailable bool `json:"toolsUnavailable,omitempty"`
	// ToolMode is "inherit" when a run has every tool of the agent but
	// ExcludedTools, and absent when it has AgentTools only. AgentTools are
	// in both modes what tool.call may run.
	ToolMode      string   `json:"toolMode,omitempty" enums:"inherit" example:"inherit"`
	ExcludedTools []string `json:"excludedTools,omitempty"`
	// UnavailableTools are the tools of AgentTools that the agent does not
	// have at this moment, such as those of an add-on that is starting. They
	// stay allowed.
	UnavailableTools []string `json:"unavailableTools,omitempty"`
}

// DelegationToolOption is a tool of an agent that the caller may allow.
type DelegationToolOption struct {
	Name string `json:"name" example:"web_search"`
	// Writes says that the tool is not known to only read: it may write,
	// send or spend.
	Writes bool `json:"writes"`
	// Private says that the tool reads the caller's own files, documents or
	// collections. It is not ticked by default, and tool.call never runs it.
	Private bool `json:"private,omitempty"`
	// DefaultOn says that the tool starts ticked when the caller first
	// chooses for the add-on of the request. It is a tool that only reads,
	// not of the caller's own data and not of another add-on. A stored
	// choice does not follow it.
	DefaultOn bool `json:"defaultOn"`
	// Personal says that the tool reads other data of the caller's own, and
	// Addon is the add-on that serves it. Only DefaultOn is told of them.
	Personal bool   `json:"-"`
	Addon    string `json:"-"`
	// Hash digests who serves the tool and its definition. The page sends it
	// back with a save, so the server can tell that the tool is still the
	// one the person saw. Origin names who serves it and stays on the
	// server.
	Hash   string `json:"hash" example:"3f9a0c1d2e4b5a6978c1d2e3f4a5b6c7"`
	Origin string `json:"-"`
	// Title is a readable name of the tool and Description what it says it
	// does: the words of whoever serves it, to show as plain text.
	Title       string `json:"title" example:"Current time"`
	Description string `json:"description" example:"Tell the time of day."`
	// Source is the name of the group the tool comes from: the built-in
	// group, the add-on or the MCP server. SourceKind is "builtin", "addon"
	// or "mcp".
	Source     string `json:"source" example:"Utilities"`
	SourceKind string `json:"sourceKind" example:"builtin" enums:"builtin,addon,mcp"`
	// Unavailable says that the agent does not have the tool now: it is a
	// tool the caller allowed or switched off before. StandIn says that the
	// row is not a tool but the note of an add-on that cannot work now.
	Unavailable bool `json:"unavailable,omitempty"`
	StandIn     bool `json:"standIn,omitempty"`
	// ID and Aliases name the tool whatever it is called now; the page
	// works with names.
	ID      string   `json:"-"`
	Aliases []string `json:"-"`
}

// markDefaultTicks returns the tools with DefaultOn set for the delegation to
// the add-on addonID. It is the one rule of what a first choice ticks: the
// tools that only read, except those that read the person's own data and those
// that another add-on serves, which would show that add-on's data to this one.
func markDefaultTicks(tools []DelegationToolOption, addonID string) []DelegationToolOption {
	out := slices.Clone(tools)
	for i, t := range out {
		another := t.SourceKind == "addon" && t.Addon != addonID
		out[i].DefaultOn = !t.Writes && !t.Private && !t.Personal && !another
	}
	return out
}

// AgentToolChoices are the tools a run of an agent can be given and the act
// grants the agent holds now.
type AgentToolChoices struct {
	Tools []DelegationToolOption
	Acts  []string
}

// DelegationAgentOption is a saved agent of the caller.
type DelegationAgentOption struct {
	ID   string `json:"id" example:"a1b2c3"`
	Name string `json:"name" example:"Researcher"`
	// RunsAtOnce is the limit of runs of the agent at once that its owner set
	// on the agent, omitted when it has none. The add-on setup shows it and
	// links to the agent, where it is changed.
	RunsAtOnce int `json:"runsAtOnce,omitempty" example:"2"`
}

// DelegationRequest sets what the caller delegates. Each may be empty. The
// write replaces the whole delegation: a field left out is taken back.
type DelegationRequest struct {
	Binding string `json:"binding" example:"b-7f3a"`
	Model   string `json:"model" example:"qwen3-8b"`
	// Agent is one of the caller's own saved agents, and AgentTools the
	// names of its tools that its runs may call, from toolChoices.
	Agent      string   `json:"agent" example:"a1b2c3"`
	AgentTools []string `json:"agentTools"`
	// AgentToolHashes is what the person saw: the hash of each tool in
	// AgentTools, from toolChoices. AgentActs are the toolActs they saw. A
	// save whose tools or grants are no longer those is refused with 409
	// choice_changed, so nothing the person did not see is allowed.
	AgentToolHashes map[string]string `json:"agentToolHashes"`
	AgentActs       []string          `json:"agentActs"`
	// ToolMode is "inherit" or "list", and ExcludedTools the names of the
	// tools switched off in the inherit mode. See DelegationAgentChoice.
	ToolMode      string   `json:"toolMode,omitempty" enums:"inherit,list"`
	ExcludedTools []string `json:"excludedTools,omitempty"`
	// DelegatedAgents chooses several agents, each with its own tools and
	// what the person saw of it, in place of the four fields above, which
	// must then be left out. At most 16.
	DelegatedAgents []DelegationAgentChoice `json:"delegatedAgents,omitempty"`
	// ShowToolNames is the person's agreement that the add-on sees the names
	// of the ticked tools and where each comes from. Without it
	// delegation.get names no tool.
	ShowToolNames bool `json:"showToolNames,omitempty"`
	// ToolCalls is the person's agreement that the add-on runs the ticked
	// tools that only read itself, without the agent's model (tool.call). It
	// needs an agent and an add-on that asks for it.
	ToolCalls bool `json:"toolCalls,omitempty"`
	// Conversations is the person's agreement that the add-on posts messages
	// into the conversations in which they use it (conversation.post). It
	// needs an add-on that asks for it, and nothing else chosen.
	Conversations bool `json:"conversations,omitempty"`
	// Inbox is the person's agreement that the add-on adds notifications to
	// their inbox (inbox.post), and that a message of connector.notify that
	// no chosen connection can take goes there. It needs an add-on that asks
	// for inbox.post or connector.notify, and nothing else chosen.
	Inbox bool `json:"inbox,omitempty"`
	// Connections chooses the connections of the messages with their
	// purposes, in place of binding (which may be left out, or be the first
	// one). Each is one of the person's, once, at most 8; for an add-on that
	// declares notifyPurposes each carries one or more of them, else there
	// is one connection without purposes. A purpose on no connection goes to
	// the inbox when inbox is agreed, else it is refused to the add-on.
	Connections []DelegationConnection `json:"connections,omitempty"`
}

// DelegationAgentChoice is one agent of a DelegationRequest. The fields mean
// what agent, agentTools, agentToolHashes and agentActs mean there.
type DelegationAgentChoice struct {
	Agent           string            `json:"agent" example:"a1b2c3"`
	AgentTools      []string          `json:"agentTools"`
	AgentToolHashes map[string]string `json:"agentToolHashes"`
	AgentActs       []string          `json:"agentActs"`
	// Roles are roles the add-on declares (agentRoles) that this agent has.
	// A role is on one agent at most; agent.run may name the role in place
	// of the agent.
	Roles []string `json:"roles,omitempty"`
	// KeepChanged says that the person saved without looking at this agent:
	// the stored tools that changed stay stored, and so off, and the stored
	// act grants stay, so the read keeps asking for it (reconfirm).
	KeepChanged bool `json:"keepChanged,omitempty"`
	// ToolMode is "inherit": the runs have every tool of the agent, also
	// later ones, but ExcludedTools; or "list": they have AgentTools only.
	// AgentTools is in both modes what tool.call may run. Left out, the
	// stored mode is kept: a tool of the stored list that is left out of
	// AgentTools is then switched off, and a tool that is unavailable now is
	// kept. Sent, the save says all: an unavailable tool left out of
	// AgentTools is taken away.
	ToolMode      string   `json:"toolMode,omitempty" enums:"inherit,list"`
	ExcludedTools []string `json:"excludedTools,omitempty"`
}

// DelegationAsks is what the verified manifest of an add-on asks of a person.
type DelegationAsks struct {
	// RunToolsSince is apps.App.RunToolsSince.
	RunToolsSince uint64
	// Ops are the delegated host operations.
	Ops []string
	// SeveralAgents says that the add-on may be given more than one agent: it
	// declares contract.DelegatedAgentsFeatureLevel. An add-on built before
	// it sends no agent ID, so its runs are refused once there are two.
	SeveralAgents bool
	// Delegation is what the manifest declares in capabilities.delegation:
	// the suggested agent setup, the agent roles and the notify purposes.
	Delegation *contract.DelegationCapability
	// Resource is the add-on's word for its resources; nil when it has none.
	Resource *DelegationNounView
	// Reminders says that the host reminds people of what the add-on reports.
	// A person then chooses the inbox, connections and purposes for it; it
	// grants the add-on no operation.
	Reminders bool `json:"reminders,omitempty"`
}

// DelegationDeps is what the delegation routes need.
type DelegationDeps struct {
	// Asks returns what the add-on asks for, and whether the caller can see
	// the add-on.
	Asks func(ctx context.Context, a contract.Actor, addonID string) (DelegationAsks, bool, error)
	// Store keeps the delegations.
	Store delegations.Store
	// Owner maps the signed-in user to the owner name of the bindings.
	Owner func(user string) string
	// Bindings lists the connections of an owner.
	Bindings func(ctx context.Context, owner string) ([]DelegationBindingOption, error)
	// ModelAllowed says whether the user may use the model.
	ModelAllowed func(ctx context.Context, user, model string) bool
	// Agents lists the owner's own saved agents; nil when agents are off
	// for the owner.
	Agents func(ctx context.Context, owner string) ([]DelegationAgentOption, error)
	// ServerRunsAtOnce is the server-wide limit of agent runs at once. Nil
	// when the host does not tell it.
	ServerRunsAtOnce func() int
	// AgentTools lists the tools that a run of the owner's agent can be
	// given. ErrNoAgent means the agent is not the owner's.
	AgentTools func(ctx context.Context, owner, agent string) (AgentToolChoices, error)
	// AgentToolsRead is AgentTools for a read that only shows the state of a
	// delegation and may be a few seconds old. Nil: AgentTools is used.
	// A read that stores the person's choice must use AgentTools.
	AgentToolsRead func(ctx context.Context, owner, agent string) (AgentToolChoices, error)
	// AgentToolsWith is AgentTools for the agent as it would be after changes
	// that are not saved. It writes nothing. Nil when the owner cannot set an
	// agent up.
	AgentToolsWith func(ctx context.Context, owner, agent string, changes []AgentSetupChange) (AgentToolChoices, error)
}

// ErrNoAgent is the answer of DelegationDeps.AgentTools for an agent that is
// not one of the owner's.
var ErrNoAgent = errors.New("no such agent")

// GatewayDelegationAsks reads what the verified manifest asks for from the Apps list of the owner, so a frontend of a
// cluster checks against the same manifest as the owner.
func GatewayDelegationAsks(gw *gateway.Gateway) func(ctx context.Context, a contract.Actor, addonID string) (DelegationAsks, bool, error) {
	return func(ctx context.Context, a contract.Actor, addonID string) (DelegationAsks, bool, error) {
		var none DelegationAsks
		if gw == nil {
			return none, false, errors.New("add-ons unavailable")
		}
		list, err := gw.Apps(ctx, a)
		if err != nil {
			return none, false, err
		}
		for _, app := range list.Apps {
			if app.ID == addonID {
				return DelegationAsks{Ops: app.Delegable, SeveralAgents: app.SeveralAgents, Delegation: app.Delegation, RunToolsSince: app.RunToolsSince, Resource: nounView(app.Resources, app.ResourceTexts), Reminders: app.Reminders}, true, nil
			}
		}
		return none, false, nil
	}
}

// delegationCall reads the caller and the add-on of a delegation route. It
// writes the failure and reports false when the route cannot go on.
func delegationCall(c echo.Context, deps DelegationDeps, db *gorm.DB, s settings) (user, owner, id string, a contract.Actor, asks DelegationAsks, ok bool) {
	privateHeaders(c)
	user, ok = pinUser(c, db)
	if !ok {
		_ = failure(c, 401, "Authentication required")
		return "", "", "", a, asks, false
	}
	id = c.Param("id")
	if !addonIDParam.MatchString(id) {
		_ = failure(c, 404, "No such add-on")
		return "", "", "", a, asks, false
	}
	a, err := actor(c, db, s)
	if err != nil {
		_ = failure(c, 401, "Authentication required")
		return "", "", "", a, asks, false
	}
	asked, found, err := deps.Asks(c.Request().Context(), a, id)
	if err != nil {
		_ = failure(c, 503, "Add-ons unavailable")
		return "", "", "", a, asks, false
	}
	if !found || (len(asked.Ops) == 0 && !asked.Reminders) {
		// An add-on that asks for nothing has nothing to delegate.
		_ = failure(c, 404, "No such add-on")
		return "", "", "", a, asks, false
	}
	return user, deps.Owner(user), id, a, asked, true
}

// asksForAgents says whether the add-on asks for anything that uses saved
// agents.
func asksForAgents(asks []string) bool {
	return slices.Contains(asks, contract.AgentRunOp) || slices.Contains(asks, contract.ToolCallOp)
}

// first copies the first delegated agent into the fields that a client of a
// single agent reads.
func (r *DelegationResponse) first() {
	if len(r.DelegatedAgents) == 0 {
		return
	}
	f := r.DelegatedAgents[0]
	r.AgentTools, r.ToolsChanged, r.Reconfirm, r.AgentGone = f.AgentTools, f.ToolsChanged, f.Reconfirm, f.AgentGone
}

// agentToolsRead is the read of the tools of an agent for what the page shows.
func (d DelegationDeps) agentToolsRead() func(ctx context.Context, owner, agent string) (AgentToolChoices, error) {
	if d.AgentToolsRead != nil {
		return d.AgentToolsRead
	}
	return d.AgentTools
}

func toolIndex(list []DelegationToolOption, name string) int {
	return slices.IndexFunc(list, func(o DelegationToolOption) bool { return o.Name == name })
}

// isStandInName says whether the name is that of the stand-in of an add-on
// that cannot work, which is never a tool the person allows.
func isStandInName(name string) bool {
	return strings.HasPrefix(name, "addon__") && strings.HasSuffix(name, "__unavailable")
}

// withUnavailable adds to the choices of an agent the tools that the person
// allowed or switched off and that the agent does not have now, so that they
// stay on the page and a save keeps them.
func withUnavailable(tools []DelegationToolOption, ag delegations.DelegatedAgent) []DelegationToolOption {
	names := map[string]delegations.AgentTool{}
	_, present := listedRefs(tools)
	for _, e := range ag.Excluded {
		if e.Name != "" && !slices.ContainsFunc(tools, func(o DelegationToolOption) bool { return e.Matches(optionRef(o), present) }) {
			names[e.Name] = delegations.AgentTool{Name: e.Name}
		}
	}
	for _, t := range ag.Tools {
		names[t.Name] = t
	}
	out := slices.Clone(tools)
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if toolIndex(tools, name) >= 0 || isStandInName(name) {
			continue
		}
		// What it does cannot be read now: it counts as one that writes.
		t := names[name]
		row := DelegationToolOption{Name: name, Writes: true, Unavailable: true, Hash: t.Hash, Origin: t.Source, Title: name, Source: "LocalAI", SourceKind: "builtin"}
		if id, short, ok := strings.Cut(strings.TrimPrefix(name, "addon__"), "__"); ok && strings.HasPrefix(name, "addon__") {
			row.Title, row.Source, row.SourceKind = short, id, "addon"
		} else if id, ok := strings.CutPrefix(t.Source, "provider:"); ok {
			row.Source, row.SourceKind = id, "addon"
		} else if strings.HasPrefix(t.Source, "mcp:") {
			row.Source, row.SourceKind = "MCP", "mcp"
		}
		out = append(out, row)
	}
	return out
}

// delegatedAgentState reads one delegated agent against the agent as it is
// now: an allowed tool that changed is off until the caller allows it again.
func delegatedAgentState(ctx context.Context, deps DelegationDeps, owner string, ag delegations.DelegatedAgent, own []DelegationAgentOption, asked DelegationAsks, toolCalls bool) DelegatedAgentState {
	roles := asked.Delegation.RoleIDs()
	st := DelegatedAgentState{Agent: ag.Agent, Roles: declaredOnly(ag.Roles, roles), AgentTools: []string{}, ToolsChanged: []string{}}
	// A mode stored for a version that took it reads as a list, which is how
	// its runs behave.
	inherits := asked.confirmed(ag)
	if inherits {
		st.ToolMode, st.ExcludedTools = delegations.ModeInherit, excludedNames(ag.Excluded, nil)
	}
	if !slices.ContainsFunc(own, func(o DelegationAgentOption) bool { return o.ID == ag.Agent }) {
		st.AgentGone = true
		return st
	}
	now, err := deps.agentToolsRead()(ctx, owner, ag.Agent)
	if err != nil && !errors.Is(err, ErrNoAgent) {
		// One agent that cannot be read does not take the page away: the
		// person still sees the others, changes them and can stop.
		xlog.Warn("add-on delegation: the tools of an agent cannot be read", "agent", ag.Agent, "error", err)
		st.ToolsUnavailable = true
		for _, t := range ag.Tools {
			st.AgentTools = append(st.AgentTools, t.Name)
		}
		return st
	}
	// Also for a mode that waits for the person: what they switched off stays
	// off when they choose it again.
	if asked.Delegation.RunsFollowAgent() && len(ag.Excluded) > 0 {
		st.ExcludedTools = excludedNames(ag.Excluded, now.Tools)
	}
	for _, t := range ag.Tools {
		switch i := toolIndex(now.Tools, t.Name); {
		case i < 0:
			// Not there now: it stays allowed until the person switches it
			// off.
			if !isStandInName(t.Name) {
				st.AgentTools = append(st.AgentTools, t.Name)
				st.UnavailableTools = append(st.UnavailableTools, t.Name)
			}
		case now.Tools[i].Origin == t.Source && now.Tools[i].Hash == t.Hash:
			st.AgentTools = append(st.AgentTools, t.Name)
		default:
			st.ToolsChanged = append(st.ToolsChanged, t.Name)
		}
	}
	gained := slices.ContainsFunc(now.Acts, func(a string) bool { return !slices.Contains(ag.Acts, a) })
	// A changed definition switches nothing off in the inherit mode, but it
	// does for tool.call, which keeps the list.
	st.Reconfirm = len(st.ToolsChanged) > 0 && (!inherits || toolCalls) || gained
	return st
}

func delegationView(c echo.Context, deps DelegationDeps, owner, id string, asked DelegationAsks) error {
	asks := asked.Ops
	ctx := c.Request().Context()
	d, _, err := deps.Store.Get(ctx, owner, id)
	if err != nil {
		return failure(c, 503, "Delegations unavailable")
	}
	// A choice made for reminders only is shown with the rest, so the person
	// must be told when saving it would let an operation of the add-on use it.
	remindInbox, remindConnections := d.RemindOnly()
	notifies := slices.Contains(asks, contract.ConnectorNotifyOp)
	inboxWidens := remindInbox && (notifies || slices.Contains(asks, contract.InboxPostOp))
	connectionsWiden := remindConnections && (notifies || slices.Contains(asks, contract.ConnectorActionsOp))
	// The person reads all that they chose, reminders included.
	d = d.ForReminders()
	setupBinding := d.Binding
	if grants := d.Connections(); len(grants) > 0 {
		setupBinding = grants[0].Binding
	}
	opts := []DelegationBindingOption{}
	if deps.Bindings != nil {
		if opts, err = deps.Bindings(ctx, owner); err != nil {
			return failure(c, 503, "Connections unavailable")
		}
	}
	out := DelegationResponse{NotificationDestinations: true, Asks: append([]string{}, asks...), Delegation: d.ID, Binding: setupBinding, Model: d.Model, Bindings: opts,
		Agent: d.Agent, AgentTools: []string{}, ToolsChanged: []string{}, Agents: []DelegationAgentOption{}, ToolChoices: []DelegationToolOption{}, ToolActs: []string{},
		DelegatedAgents: []DelegatedAgentState{}, ToolNamesShown: d.ToolNamesShown(), SeveralAgents: asked.SeveralAgents,
		ToolCalls: d.ToolCallsAllowed(), Conversations: d.ConversationsAllowed(), Inbox: d.InboxAllowed(), InboxRemindersOnly: inboxWidens, ConnectionsRemindersOnly: connectionsWiden,
		Connections: connectionViews(d, asked.Delegation.PurposeIDs()), Purposes: purposeViews(asked.Delegation), Roles: roleViews(asked.Delegation), Resource: asked.Resource}
	out.Places = []string{}
	for _, conn := range d.Places() {
		for _, p := range conn.Places {
			_, destination := d.PlaceSelectors(conn.Binding, p)
			out.Places = append(out.Places, destination)
		}
	}
	roles := asked.Delegation.RoleIDs()
	out.InheritTools = asked.Delegation.RunsFollowAgent()
	if !asksForAgents(asks) || deps.Agents == nil || deps.AgentTools == nil {
		for _, ag := range d.Agents() {
			st := DelegatedAgentState{Agent: ag.Agent, Roles: declaredOnly(ag.Roles, roles), AgentTools: []string{}, ToolsChanged: []string{}}
			for _, t := range ag.Tools {
				st.AgentTools = append(st.AgentTools, t.Name)
			}
			out.DelegatedAgents = append(out.DelegatedAgents, st)
		}
		out.first()
		return c.JSON(200, out)
	}
	if out.Agents, err = deps.Agents(ctx, owner); err != nil {
		return failure(c, 503, "Agents unavailable")
	}
	if out.Agents == nil {
		out.Agents = []DelegationAgentOption{}
	}
	if deps.ServerRunsAtOnce != nil {
		out.ServerRunsAtOnce = deps.ServerRunsAtOnce()
	}
	for _, ag := range d.Agents() {
		out.DelegatedAgents = append(out.DelegatedAgents, delegatedAgentState(ctx, deps, owner, ag, out.Agents, asked, d.ToolCallsAllowed()))
	}
	out.first()
	pick := c.QueryParam("agent")
	if pick == "" {
		pick = d.Agent
	}
	if pick != "" && slices.ContainsFunc(out.Agents, func(o DelegationAgentOption) bool { return o.ID == pick }) {
		// What the person is shown may be a few seconds old: the choice they
		// save is checked against a list built then (checkAgentChoice).
		read := deps.agentToolsRead()
		if changes := previewChanges(c, id); len(changes) > 0 {
			// The tools the agent would have: only for changes that a setup
			// may apply now, so a preview shows nothing an apply could not.
			if refusal := checkSetupChanges(id, asked.Delegation, changes); refusal != "" {
				return failure(c, 400, refusal)
			}
			if asked.Delegation == nil || deps.AgentToolsWith == nil {
				return failure(c, 400, "This add-on suggests no setup for an agent")
			}
			read = func(ctx context.Context, owner, agent string) (AgentToolChoices, error) {
				return deps.AgentToolsWith(ctx, owner, agent, changes)
			}
		}
		tools, err := read(ctx, owner, pick)
		switch {
		case errors.Is(err, ErrNoAgent):
		case err != nil:
			xlog.Warn("add-on delegation: the tools of an agent cannot be read", "agent", pick, "error", err)
			out.ToolChoicesUnavailable = true
		default:
			if tools.Tools != nil {
				out.ToolChoices = markDefaultTicks(tools.Tools, id)
				if ag, ok := d.AgentByID(pick); ok {
					out.ToolChoices = withUnavailable(out.ToolChoices, ag)
				}
			}
			if tools.Acts != nil {
				out.ToolActs = tools.Acts
			}
		}
	}
	return c.JSON(200, out)
}

// previewChanges reads the changes of a tool preview from the query: the
// add-on itself, skills and act grants.
func previewChanges(c echo.Context, id string) []AgentSetupChange {
	q := c.QueryParams()
	var out []AgentSetupChange
	if q.Get("withAddon") == "true" {
		out = append(out, AgentSetupChange{Op: "addAddon", Value: id})
	}
	for _, v := range q["withSkill"] {
		out = append(out, AgentSetupChange{Op: "addSkill", Value: v})
	}
	for _, v := range q["withGrant"] {
		out = append(out, AgentSetupChange{Op: "grant", Value: v})
	}
	return out
}

// GetDelegation returns what the caller delegated to one add-on.
// @Summary Read what you delegated to an add-on
// @Description Returns the connection, the model and the saved agents with their allowed tools (delegatedAgents; agent and agentTools repeat the first) that the signed-in person delegated to the add-on, the ID the add-on uses for them, the delegated host operations the add-on asks for (connector.notify, connector.actions, model.chat, agent.run, agent.result, delegation.get), the person's connections that it may be given and, when it asks for agent.run, the person's own saved agents and the tools of one of them (toolChoices: of the agent in the "agent" query parameter, else of the delegated agent). An agent whose tools cannot be read now is marked (toolsUnavailable, toolChoicesUnavailable) and does not fail the read. severalAgents says that more than one agent may be chosen. With withAddon, withSkill or withGrant the tools and grants listed are those the agent would have after that change (the changes of the agent setup routes), so a person can tick tools before anything is saved; nothing is written, and a change the add-on does not suggest is 400. The other fields describe what is stored. An add-on whose events name people to remind may be given the inbox, connections and their purposes with no delegated operation (asks is then empty). An add-on that asks for none and reminds nobody, or that the caller cannot see, is 404.
// @Tags AddonNavigation
// @Produce json
// @Param id path string true "Add-on ID"
// @Param agent query string false "A saved agent of the caller whose tools to list"
// @Param withAddon query bool false "List the tools as if the add-on were added to the agent"
// @Param withSkill query []string false "As if these suggested skills were added" collectionFormat(multi)
// @Param withGrant query []string false "As if these suggested act grants were given" collectionFormat(multi)
// @Success 200 {object} DelegationResponse "What the caller delegated"
// @Failure 400 {object} AddonErrorResponse "A previewed change that the add-on does not suggest"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 404 {object} AddonErrorResponse "No such add-on, or it asks for nothing"
// @Failure 503 {object} AddonErrorResponse "The store or the add-on owner is unavailable"
// @Router /api/addons/{id}/delegation [get]
func GetDelegation(deps DelegationDeps, db *gorm.DB, opts ...Option) echo.HandlerFunc {
	s := resolve(opts)
	return func(c echo.Context) error {
		_, owner, id, _, asks, ok := delegationCall(c, deps, db, s)
		if !ok {
			return nil
		}
		return delegationView(c, deps, owner, id, asks)
	}
}

// PutDelegation sets what the caller delegates to an add-on.
// @Summary Choose the connection, the model and the agents an add-on may use for you
// @Description Delegates one connection of the signed-in person (connector.notify sends to its notification chat, and connector.actions reads the answers), one model (model.chat runs it as the person, against their usage and quota) and saved agents with the tools their runs may call (agent.run runs one as the person, unattended) to the add-on. With toolCalls the add-on may also run the ticked tools that only read itself, with no model (tool.call). With conversations it may post messages into the conversations in which the person used it (conversation.post). With inbox it may add notifications to the person's inbox (inbox.post). One agent is given with agent, agentTools, agentToolHashes and agentActs; several with delegatedAgents, at most 16, each checked in the same way, and only for an add-on that declares feature level 24. An already delegated agent whose tools cannot be read now is kept with at most the tools it already allows. With showToolNames the add-on is also told, by delegation.get, the names of the ticked tools that its runs would have and where each comes from. Each may be empty; the write replaces the whole delegation, except that a write without connections that names the same first connection keeps the stored connections, and an agent given without roles keeps its roles. The connection must be the person's own, the model one the person may use, the agent one of the person's own saved agents, and each tool one that the agent has. A tool the agent gains later is off until it is allowed here. Each tool is kept with who serves it and a digest of its definition, and the act grants the agent holds are kept as the most its runs hold: a tool that changes is off, and a grant the agent gains later is not held, until the person saves again (the read says reconfirm). The save carries what the person saw (agentToolHashes from the hash of each tool in toolChoices, and agentActs from toolActs); when the agent changed since, it is refused with 409 choice_changed. An agent of delegatedAgents that the person did not look at is sent with keepChanged: its changed tools and the grants it held stay as stored, so the read still says reconfirm for it. The add-on gets nothing it does not ask for. The write needs the person's own browser session (same-origin fetch with X-LocalAI-Confirm equal to the add-on ID): an API key, a bearer token, an MCP session or a tool call is refused with 403 not_human_surface, so no model or add-on can delegate for a person. The ID of the delegation stays the same across changes.
// @Tags AddonNavigation
// @Accept json
// @Produce json
// @Param id path string true "Add-on ID"
// @Param delegation body DelegationRequest true "The connection, the model and the agents"
// @Success 200 {object} DelegationResponse "What the caller delegated after the write"
// @Failure 400 {object} AddonErrorResponse "Not the caller's connection or agent, a model the caller may not use, a tool the agent does not have, or something the add-on does not ask for"
// @Failure 409 {object} AddonErrorResponse "choice_changed: the tools or the act grants of the agent are no longer those the request says the person saw"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 403 {object} AddonErrorResponse "Not the person's own browser session"
// @Failure 404 {object} AddonErrorResponse "No such add-on, or it asks for nothing"
// @Failure 503 {object} AddonErrorResponse "The store or the add-on owner is unavailable"
// @Router /api/addons/{id}/delegation [put]
func PutDelegation(deps DelegationDeps, db *gorm.DB, opts ...Option) echo.HandlerFunc {
	s := resolve(opts)
	return func(c echo.Context) error {
		user, owner, id, a, asks, ok := delegationCall(c, deps, db, s)
		if !ok {
			return nil
		}
		if !humanSurface(c, s, a, id) {
			return c.JSON(403, AddonErrorResponse{Error: AddonError{Type: gateway.HostGrantsNotHumanSurface, Code: 403, Message: "This action requires your own browser session"}})
		}
		var req DelegationRequest
		if err := decode(c, &req); err != nil {
			return failure(c, 400, "A connection and a model are expected")
		}
		ctx := c.Request().Context()
		// What is stored now: a save that leaves out connections or the
		// roles of an agent keeps them, so a page that knows nothing of them
		// (an older one) does not widen the purposes of a connection or drop
		// a role.
		stored, _, err := deps.Store.Get(ctx, owner, id)
		if err != nil {
			return failure(c, 503, "Delegations unavailable")
		}
		chose := stored.ForReminders()
		kept := chose.Connections()
		if len(req.Connections) == 0 && req.Binding != "" && len(kept) > 0 {
			if req.Binding == kept[0].Binding || req.Binding == chose.Binding {
				if len(kept) > 1 || len(kept[0].Purposes) > 0 || kept[0].Default != nil || len(kept[0].Channels) > 0 {
					req.Connections = keptConnections(kept, asks.Delegation.PurposeIDs())
					req.Binding = kept[0].Binding
				}
			} else if slices.ContainsFunc(kept, func(c delegations.Connection) bool {
				return c.Default != nil || len(c.Channels) > 0 || len(c.Purposes) > 0
			}) {
				return failure(c, 400, "Choose the purposes and destinations of this connection")
			}
		}
		purposeIDs := asks.Delegation.PurposeIDs()
		scoped := len(purposeIDs) > 0 && slices.Contains(asks.Ops, contract.ConnectorNotifyOp)
		if scoped && len(req.Connections) == 0 && req.Binding != "" && (len(kept) == 0 || kept[0].Binding != req.Binding) {
			// Older clients can still choose a connection. Pin today's purposes
			// and keep automatic delivery off until the owner opts in.
			req.Connections = []DelegationConnection{{Binding: req.Binding, Purposes: purposeIDs}}
		}
		var conns []delegations.Connection
		if len(req.Connections) > 0 {
			if !slices.Contains(asks.Ops, contract.ConnectorNotifyOp) && !asks.Reminders {
				return failure(c, 400, "This add-on does not send messages")
			}
			if req.Binding != "" && req.Binding != req.Connections[0].Binding {
				return failure(c, 400, "Binding is the first of the connections")
			}
			req.Binding = req.Connections[0].Binding
			if req.Binding == "" {
				return failure(c, 400, "That is not one of your connections")
			}
		}
		if req.Binding != "" {
			if !slices.Contains(asks.Ops, contract.ConnectorNotifyOp) && !slices.Contains(asks.Ops, contract.ConnectorActionsOp) && !asks.Reminders {
				return failure(c, 400, "This add-on does not ask for a connection")
			}
			if deps.Bindings == nil {
				return failure(c, 400, "That is not one of your connections")
			}
			list, err := deps.Bindings(ctx, owner)
			if err != nil {
				return failure(c, 503, "Connections unavailable")
			}
			if !slices.ContainsFunc(list, func(b DelegationBindingOption) bool {
				return b.ID == req.Binding && (!b.Unavailable || slices.ContainsFunc(kept, func(c delegations.Connection) bool { return c.Binding == b.ID }))
			}) {
				// Somebody else's connection and a missing one read the same.
				return failure(c, 400, "That is not one of your connections")
			}
			if len(req.Connections) > 0 {
				var refusal string
				if refusal = mergeDestinations(req.Connections, kept, list, scoped); refusal != "" {
					return failure(c, 400, refusal)
				}
				if conns, refusal = checkConnections(req.Connections, purposeIDs, list); refusal != "" {
					return failure(c, 400, refusal)
				}
			}
		}
		if req.Model != "" {
			if !slices.Contains(asks.Ops, contract.ModelChatOp) {
				return failure(c, 400, "This add-on does not ask for a model")
			}
			if len(req.Model) > 255 || deps.ModelAllowed == nil || !deps.ModelAllowed(ctx, user, req.Model) {
				return failure(c, 400, "You cannot use that model")
			}
		}
		if req.Agent == "" && (len(req.AgentTools) > 0 || req.ToolMode != "" || len(req.ExcludedTools) > 0) {
			return failure(c, 400, "Tools are chosen for an agent")
		}
		wanted := req.DelegatedAgents
		if len(wanted) > 0 {
			if req.Agent != "" || len(req.AgentToolHashes) > 0 || len(req.AgentActs) > 0 || len(req.AgentTools) > 0 || req.ToolMode != "" || len(req.ExcludedTools) > 0 {
				return failure(c, 400, "Give delegatedAgents or agent, not both")
			}
			if len(wanted) > contract.MaxDelegatedAgents {
				return failure(c, 400, fmt.Sprintf("At most %d agents", contract.MaxDelegatedAgents))
			}
		} else if req.Agent != "" {
			wanted = []DelegationAgentChoice{{Agent: req.Agent, AgentTools: req.AgentTools, AgentToolHashes: req.AgentToolHashes, AgentActs: req.AgentActs, ToolMode: req.ToolMode, ExcludedTools: req.ExcludedTools}}
		}
		if len(wanted) > 1 && !asks.SeveralAgents {
			return failure(c, 400, "This add-on can use only one agent")
		}
		for i, w := range wanted {
			if was, ok := stored.AgentByID(w.Agent); ok && w.Roles == nil {
				wanted[i].Roles = declaredOnly(was.Roles, asks.Delegation.RoleIDs())
			}
		}
		if refusal := checkRoles(wanted, asks.Delegation.RoleIDs()); refusal != "" {
			return failure(c, 400, refusal)
		}
		follows := asks.Delegation.RunsFollowAgent()
		for _, w := range wanted {
			switch w.ToolMode {
			case "", toolModeList:
			case delegations.ModeInherit:
				if !follows {
					return failure(c, 400, "This add-on takes only the tools you tick")
				}
			default:
				return failure(c, 400, "toolMode is inherit or list")
			}
			if len(w.ExcludedTools) > maxExcludedTools || slices.ContainsFunc(w.ExcludedTools, func(n string) bool { return n == "" || len(n) > 128 }) {
				return failure(c, 400, "The excluded tools are not valid")
			}
		}
		// Every agent is checked before anything is written.
		var chosen []delegations.DelegatedAgent
		if len(wanted) > 0 {
			if !asksForAgents(asks.Ops) {
				return failure(c, 400, "This add-on does not ask for an agent")
			}
			if deps.Agents == nil || deps.AgentTools == nil {
				return failure(c, 400, "You cannot use saved agents")
			}
			list, err := deps.Agents(ctx, owner)
			if err != nil {
				return failure(c, 503, "Agents unavailable")
			}
			for _, w := range wanted {
				if slices.ContainsFunc(chosen, func(a delegations.DelegatedAgent) bool { return a.Agent == w.Agent }) {
					return failure(c, 400, "An agent is chosen twice")
				}
				ag, refusal, err := checkAgentChoice(ctx, deps, owner, list, stored, w, asks)
				switch {
				case errors.Is(err, errChoiceChanged):
					return choiceChanged(c)
				case err != nil:
					return failure(c, 503, "Agents unavailable")
				case refusal != "":
					return failure(c, 400, refusal)
				}
				ag.Roles = w.Roles
				chosen = append(chosen, ag)
			}
			slices.SortStableFunc(chosen, func(a, b delegations.DelegatedAgent) int {
				return delegations.CompareRoleHolders(a.Roles, b.Roles)
			})
		}
		if req.ToolCalls && (!slices.Contains(asks.Ops, contract.ToolCallOp) || len(chosen) == 0) {
			return failure(c, 400, "Direct tool calls need an add-on that asks for them and an agent")
		}
		if req.Conversations && !slices.Contains(asks.Ops, contract.ConversationPostOp) {
			return failure(c, 400, "This add-on does not ask to write in your conversations")
		}
		if req.Inbox && !slices.Contains(asks.Ops, contract.InboxPostOp) && !slices.Contains(asks.Ops, contract.ConnectorNotifyOp) && !asks.Reminders {
			return failure(c, 400, "This add-on does not ask to notify you")
		}
		// The places are removed one by one, not by a save that leaves the
		// rest empty.
		if req.Binding == "" && req.Model == "" && len(chosen) == 0 && !req.Conversations && !req.Inbox && len(stored.Places()) == 0 {
			if err := deps.Store.Delete(ctx, owner, id); err != nil {
				return failure(c, 503, "Delegations unavailable")
			}
			return delegationView(c, deps, owner, id, asks)
		}
		// An add-on that asks for no operation which uses a choice, only for
		// reminders, gets consent to reminders only: a later version that
		// asks for such an operation does not inherit it.
		binding := req.Binding
		if len(conns) > 0 {
			binding = delegations.FirstAutomatic(conns)
		}
		remindConnections := asks.Reminders && !slices.Contains(asks.Ops, contract.ConnectorNotifyOp) && !slices.Contains(asks.Ops, contract.ConnectorActionsOp)
		remindInbox := asks.Reminders && !slices.Contains(asks.Ops, contract.ConnectorNotifyOp) && !slices.Contains(asks.Ops, contract.InboxPostOp)
		if remindConnections {
			binding = ""
		}
		if _, err := deps.Store.Put(ctx, owner, id, binding, req.Model, time.Now()); err != nil {
			return failure(c, 503, "Delegations unavailable")
		}
		var opts []delegations.SetOption
		if req.ShowToolNames {
			opts = append(opts, delegations.ShowToolNames())
		}
		if req.ToolCalls {
			opts = append(opts, delegations.AllowToolCalls())
		}
		if req.Conversations {
			opts = append(opts, delegations.AllowConversations())
		}
		switch {
		case req.Inbox && remindInbox:
			opts = append(opts, delegations.RemindInbox())
		case req.Inbox:
			opts = append(opts, delegations.AllowInbox())
		}
		switch {
		case remindConnections && req.Binding != "":
			if len(conns) == 0 {
				conns = []delegations.Connection{{Binding: req.Binding}}
			}
			opts = append(opts, delegations.RemindThrough(conns))
		case len(conns) > 0:
			opts = append(opts, delegations.WithConnections(conns))
		}
		d, err := deps.Store.SetAgents(ctx, owner, id, chosen, time.Now(), opts...)
		if err != nil {
			return failure(c, 503, "Delegations unavailable")
		}
		// Handles given earlier stop working once the agreement is gone, and
		// do not come back with a later one.
		if !req.Conversations {
			if err := deps.Store.DeleteConversations(ctx, d.ID); err != nil {
				return failure(c, 503, "Delegations unavailable")
			}
		}
		return delegationView(c, deps, owner, id, asks)
	}
}

var errChoiceChanged = errors.New("the agent changed since the person read it")

const (
	toolModeList     = "list"
	maxExcludedTools = 1024
)

// chosenMode is the mode of a saved agent: the one the save names, else the
// stored one. follows says that the add-on takes the inherit mode.
func chosenMode(was delegations.DelegatedAgent, w DelegationAgentChoice, follows bool) string {
	switch {
	case !follows || w.ToolMode == toolModeList:
		return ""
	case w.ToolMode == delegations.ModeInherit:
		return delegations.ModeInherit
	}
	return was.Mode
}

// confirmed says whether the person chose the inherit mode of ag for the
// versions of the add-on as installed now: a version without the mode in
// between asks them again.
func (a DelegationAsks) confirmed(ag delegations.DelegatedAgent) bool {
	return a.Delegation.RunsFollowAgent() && ag.Inherits() && ag.RunToolsSince == a.RunToolsSince
}

// checkAgentChoice checks one chosen agent against the owner's own agents and
// the tools and grants it has now. refusal says what the caller asked that
// they cannot have. stored is the delegation as it is.
func checkAgentChoice(ctx context.Context, deps DelegationDeps, owner string, own []DelegationAgentOption, stored delegations.Delegation, w DelegationAgentChoice, asked DelegationAsks) (delegations.DelegatedAgent, string, error) {
	follows := asked.Delegation.RunsFollowAgent()
	out := delegations.DelegatedAgent{Agent: w.Agent}
	// Somebody else's agent and a missing one read the same.
	const notYours = "That is not one of your agents"
	if !slices.ContainsFunc(own, func(o DelegationAgentOption) bool { return o.ID == w.Agent }) {
		return out, notYours, nil
	}
	now, err := deps.AgentTools(ctx, owner, w.Agent)
	if errors.Is(err, ErrNoAgent) {
		return out, notYours, nil
	}
	if err != nil {
		xlog.Warn("add-on delegation: the tools of an agent cannot be read", "agent", w.Agent, "error", err)
		kept, refusal := keepAgentChoice(stored, w, asked)
		return kept, refusal, nil
	}
	// Each tool is kept as the caller saw it, with who serves it and its
	// definition, and the grants of the agent are the most its runs hold.
	// What the caller saw must still be what the agent has: an agent edited
	// while the page was open is not approved unseen.
	if !sameActs(w.AgentActs, now.Acts) {
		return out, "", errChoiceChanged
	}
	out.Acts = now.Acts
	was, hadWas := stored.AgentByID(w.Agent)
	for _, n := range w.AgentTools {
		i := toolIndex(now.Tools, n)
		if i < 0 {
			// A tool allowed before that is unavailable now stays as it was
			// stored. Anything else is nothing the agent itself can do.
			j := slices.IndexFunc(was.Tools, func(t delegations.AgentTool) bool { return t.Name == n })
			if j < 0 || w.AgentToolHashes[n] != "" && w.AgentToolHashes[n] != was.Tools[j].Hash {
				return out, "That agent has no tool " + strconv.Quote(n), nil
			}
			out.Tools = append(out.Tools, was.Tools[j])
			continue
		}
		t := now.Tools[i]
		if seen := w.AgentToolHashes[n]; seen == "" || seen != t.Hash {
			return out, "", errChoiceChanged
		}
		out.Tools = append(out.Tools, delegations.AgentTool{Name: t.Name, Source: t.Origin, Hash: t.Hash})
	}
	out.Mode = chosenMode(was, w, follows)
	switch {
	case out.Mode != delegations.ModeInherit:
	case w.ToolMode != "":
		out.Excluded = switchedOff(was.Excluded, w.ExcludedTools, now.Tools)
	default:
		// A client that knows no mode saw the stored list only: a tool it
		// left out of that list is switched off, and one it ticked is on.
		out.Excluded = slices.Clone(was.Excluded)
		for _, t := range was.Tools {
			if i := toolIndex(now.Tools, t.Name); i >= 0 && now.Tools[i].Hash == t.Hash && !slices.Contains(w.AgentTools, t.Name) {
				out.Excluded = append(out.Excluded, delegations.ExcludedTool{Name: t.Name, ID: now.Tools[i].ID})
			}
		}
		out.Excluded = allowNames(out.Excluded, w.AgentTools, now.Tools)
	}
	// Only a save that names the mode confirms it.
	switch {
	case out.Mode == delegations.ModeInherit && w.ToolMode != "":
		out.RunToolsSince = asked.RunToolsSince
	case out.Mode == delegations.ModeInherit:
		out.RunToolsSince = was.RunToolsSince
	default:
		// What was switched off stays off for when the mode is chosen again,
		// however many saves come between. A tool ticked now is on.
		out.Excluded = allowNames(was.Excluded, w.AgentTools, now.Tools)
	}
	if hadWas && w.ToolMode == "" {
		// Such a client does not show an unavailable tool, so leaving it out
		// is not a choice.
		for _, t := range was.Tools {
			if toolIndex(now.Tools, t.Name) < 0 && !slices.Contains(w.AgentTools, t.Name) {
				out.Tools = append(out.Tools, t)
			}
		}
	}
	if hadWas && w.KeepChanged {
		keepWaiting(&out, was, now, w.AgentTools)
	}
	refs, present := listedRefs(now.Tools)
	out.Tools = slices.DeleteFunc(out.Tools, func(t delegations.AgentTool) bool {
		ref := storedRef(t)
		if i := slices.IndexFunc(refs, func(r delegations.ToolRef) bool { return r.Name == t.Name }); i >= 0 {
			ref = refs[i]
		}
		return delegations.Excludes(out.Excluded, ref, present)
	})
	return out, "", nil
}

// keepWaiting carries over what still waits for the person's review of an
// agent they did not look at: the grants stay those they approved and the
// agent still has (a grant it lost is not kept, so that it does not come back
// held when the agent gains it again), and each stored tool that changed stays as it was stored, which no longer matches the
// tool offered, so no run gets it.
func keepWaiting(out *delegations.DelegatedAgent, was delegations.DelegatedAgent, now AgentToolChoices, chosen []string) {
	out.Acts = slices.DeleteFunc(slices.Clone(was.Acts), func(g string) bool { return !slices.Contains(now.Acts, g) })
	for _, t := range was.Tools {
		i := toolIndex(now.Tools, t.Name)
		if i >= 0 && (now.Tools[i].Origin != t.Source || now.Tools[i].Hash != t.Hash) && !slices.Contains(chosen, t.Name) {
			out.Tools = append(out.Tools, t)
		}
	}
}

// keepAgentChoice is the choice for an agent whose tools cannot be read now,
// so that it does not stop the person from changing the rest: the stored
// entry, with at most the tools it already allows. Nothing is added, and no
// tool or grant is approved that cannot be checked.
func keepAgentChoice(stored delegations.Delegation, w DelegationAgentChoice, asked DelegationAsks) (delegations.DelegatedAgent, string) {
	follows := asked.Delegation.RunsFollowAgent()
	const unreadable = "The tools of that agent cannot be read now"
	was, ok := stored.AgentByID(w.Agent)
	if !ok {
		return delegations.DelegatedAgent{}, unreadable
	}
	out := delegations.DelegatedAgent{Agent: was.Agent, Acts: was.Acts}
	for _, n := range w.AgentTools {
		i := slices.IndexFunc(was.Tools, func(t delegations.AgentTool) bool { return t.Name == n })
		if seen := w.AgentToolHashes[n]; i < 0 || (seen != "" && seen != was.Tools[i].Hash) {
			return delegations.DelegatedAgent{}, unreadable
		}
		out.Tools = append(out.Tools, was.Tools[i])
	}
	// What was switched off stays off, whatever the mode.
	out.Excluded = slices.Clone(was.Excluded)
	// The list cannot become "everything" unseen; the reverse narrows.
	if was.Inherits() {
		// Nothing that cannot be read is confirmed.
		out.Mode, out.RunToolsSince = chosenMode(was, w, follows), was.RunToolsSince
	}
	if out.Mode == delegations.ModeInherit {
		for _, n := range w.ExcludedTools {
			if !slices.ContainsFunc(was.Excluded, func(e delegations.ExcludedTool) bool { return e.Name == n }) {
				out.Excluded = append(out.Excluded, delegations.ExcludedTool{Name: n})
			}
		}
		for _, t := range was.Tools {
			if !slices.Contains(w.AgentTools, t.Name) {
				out.Excluded = append(out.Excluded, delegations.ExcludedTool{Name: t.Name, ID: storedRef(t).ID})
			}
		}
		out.Tools = slices.DeleteFunc(out.Tools, func(t delegations.AgentTool) bool { return delegations.Excludes(out.Excluded, storedRef(t), nil) })
	}
	return out, ""
}

// DeleteDelegation takes back everything the caller delegated to an add-on.
// @Summary Take back what you delegated to an add-on
// @Description Removes the delegation of the signed-in person for the add-on. The add-on can no longer message the person, run their model or their agent, and the ID it kept stops working; a new choice later gets a new ID. Like the write, it needs the person's own browser session.
// @Tags AddonNavigation
// @Produce json
// @Param id path string true "Add-on ID"
// @Success 200 {object} DelegationResponse "Nothing is delegated"
// @Failure 401 {object} AddonErrorResponse "Authentication required"
// @Failure 403 {object} AddonErrorResponse "Not the person's own browser session"
// @Failure 404 {object} AddonErrorResponse "No such add-on, or it asks for nothing"
// @Failure 503 {object} AddonErrorResponse "The store or the add-on owner is unavailable"
// @Router /api/addons/{id}/delegation [delete]
func DeleteDelegation(deps DelegationDeps, db *gorm.DB, opts ...Option) echo.HandlerFunc {
	s := resolve(opts)
	return func(c echo.Context) error {
		_, owner, id, a, asks, ok := delegationCall(c, deps, db, s)
		if !ok {
			return nil
		}
		if !humanSurface(c, s, a, id) {
			return c.JSON(403, AddonErrorResponse{Error: AddonError{Type: gateway.HostGrantsNotHumanSurface, Code: 403, Message: "This action requires your own browser session"}})
		}
		if err := deps.Store.Delete(c.Request().Context(), owner, id); err != nil {
			return failure(c, 503, "Delegations unavailable")
		}
		return delegationView(c, deps, owner, id, asks)
	}
}

// ChoiceChanged is the error type of a save whose agent changed since the
// person read its tools.
const ChoiceChanged = "choice_changed"

func choiceChanged(c echo.Context) error {
	return c.JSON(409, AddonErrorResponse{Error: AddonError{Code: 409, Type: ChoiceChanged,
		Message: "The agent changed since you read its tools; review them and save again"}})
}

// sameActs tells whether two lists name the same grants.
func sameActs(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(slices.Compact(x), slices.Compact(y))
}

// declaredOnly keeps the stored names that the add-on still declares.
func declaredOnly(stored, declared []string) []string {
	out := []string{}
	for _, n := range stored {
		if slices.Contains(declared, n) {
			out = append(out, n)
		}
	}
	return out
}
