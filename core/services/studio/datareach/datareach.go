// SPDX-License-Identifier: MIT

// Package datareach decides where the data of a chat can go: it stays on this
// LocalAI server or cluster, tools of the chat send some of it to other
// services, or the model itself is served outside.
//
// The rules are conservative. A chat is local only when every model a turn
// can reach runs on a backend of this instance and nothing switched on in the
// chat is known to reach outside. Anything the code cannot establish counts
// as reaching outside: an unknown model or backend makes the chat outside, an
// unknown tool makes it tools. Outside wins over tools.
//
// Classify is a pure function of Input, so the rules are tested without a
// server. The studio service fills Input from the chat's tools panel, its
// network view and the model configurations.
package datareach

import "slices"

// Level is where the data of a chat can go.
type Level string

const (
	// Local: the model runs on this instance or its workers, and nothing on in
	// the chat is known to send data outside.
	Local Level = "local"
	// Tools: the model is local, but tools that are on can send data to
	// other services, or it is not known that they cannot.
	Tools Level = "tools"
	// Remote: the model, or a model the request can be handed to, is served
	// outside this server, or where it runs is not known.
	Remote Level = "remote"
)

func (l Level) rank() int {
	switch l {
	case Local:
		return 0
	case Tools:
		return 1
	default:
		return 2
	}
}

// The reason codes. The interface writes the sentence for each code.
const (
	// The model, and every model it can hand the request to, runs here.
	CodeModelLocal = "model_local"
	// A model of the chain is served through a proxy backend.
	CodeModelProxy = "model_proxy"
	// A model of the chain has no configuration, so its backend is unknown.
	CodeModelUnknown = "model_unknown"
	// A model of the chain runs on an external gRPC backend at a network
	// address that is not this machine.
	CodeModelExternal = "model_external"
	// The chain is longer than the walk follows.
	CodeModelTooDeep = "model_too_deep"
	// A model of the chain has tools attached in its configuration (MCP
	// servers, an agent loop): a request to it can run them.
	CodeModelTools = "model_tools"

	// The web tools (web_search, web_fetch) are on.
	CodeWeb = "web"
	// bash runs on this machine with its network.
	CodeShellHost = "shell_host"
	// bash runs in an isolated sandbox that enforces a network preset that
	// reaches outside (registries or all).
	CodeShellNetwork = "shell_network"
	// bash runs in a sandbox whose network is off, but the chat allows some
	// hosts.
	CodeShellRules = "shell_rules"
	// bash runs in a sandbox that does not report that it enforces the
	// network policy.
	CodeShellUnenforced = "shell_unenforced"
	// bash runs in a sandbox that enforces a network that is off.
	CodeShellOffline = "shell_offline"
	// An add-on's tools are on. Add-ons do not declare where their tools
	// connect, so this is never local.
	CodeAddon = "addon"
	// An MCP server of the model's configuration is on.
	CodeMCPServer = "mcp_server"
	// One of the person's MCP connectors is on.
	CodeMCPConnector = "mcp_connector"
	// A tool group that uses a helper model (media, collections) and the
	// helper model is not local.
	CodeHelperModel = "helper_model"
	// The LocalAI client tools are on and some models of this instance are
	// served through a proxy backend.
	CodeClientTools = "client_tools"
	// Saved agents are on: they run with their own model and tools.
	CodeSavedAgents = "saved_agents"
	// The LocalAI admin tools are on: they can download models and backends.
	CodeAdminTools = "admin_tools"
	// A group of built-in tools this version does not classify.
	CodeUnknownGroup = "unknown_group"
	// Nothing that is on sends data outside.
	CodeNoTools = "no_tools"
)

// Where the interface can send the person to change a reason.
const (
	ChangeModel      = "model"      // the model picker of the chat
	ChangeTools      = "tools"      // the tools menu of the chat
	ChangeNetwork    = "network"    // the network row of the chat's tools
	ChangeAddon      = "addon"      // the add-on's page (Subject is its ID)
	ChangeConnectors = "connectors" // the person's MCP connectors
	ChangeSettings   = "settings"   // an administrator's setting
)

// Reason is one fact behind the level.
type Reason struct {
	Code string `json:"code"`
	// Level is the level this fact alone gives.
	Level Level `json:"level"`
	// Subject is what the fact is about: a model name, an add-on ID, a tool
	// group, an MCP server.
	Subject string `json:"subject,omitempty"`
	// Title is the display name of Subject when it has one (an add-on, a
	// connector).
	Title string `json:"title,omitempty"`
	// Detail adds one value: the backend, the network preset, the helper
	// group, the step of the chain (Via).
	Detail string `json:"detail,omitempty"`
	// Via says how the model was reached from the chat's model: alias,
	// failover, router, ... Empty for the chat's own model.
	Via string `json:"via,omitempty"`
	// Group is the tool group of a helper model reason (media, collections).
	Group string `json:"group,omitempty"`
	// Upstream is the host the proxy forwards to, when known.
	Upstream string `json:"upstream,omitempty"`
	// Count is a number the sentence uses: connections, allowed hosts,
	// remote models.
	Count int `json:"count,omitempty"`
	// Unknown is true when the destination could not be established and the
	// level is the conservative one.
	Unknown bool `json:"unknown,omitempty"`
	// Change says where the person can change it; empty when nowhere.
	Change string `json:"change,omitempty"`
}

// Result is the level of a chat and the facts behind it, the ones that
// decide the level first.
type Result struct {
	Level   Level    `json:"level"`
	Reasons []Reason `json:"reasons"`
}

// ModelHop is one model a turn of the chat can reach (see
// config.ModelConfigLoader.ServingChain).
type ModelHop struct {
	Model, Via string
	Found      bool
	Backend    string
	Remote     bool
	Upstream   string
	// External is true when the backend is an external gRPC backend at a
	// network address that is not this machine.
	External bool
	Tools    []string
	TooDeep  bool
}

// Group is a group of built-in tools of the chat as its tools panel lists it.
type Group struct {
	Name string
	// On is true when the group is switched on and can serve the chat.
	On bool
	// Provider is "builtin", "mixed" or the ID of the add-on that serves it.
	Provider string
}

// Shell is how bash runs in the chat, when the shell group is on.
type Shell struct {
	// Host is true when commands run on this machine without isolation.
	Host bool
	// Addon is the add-on that runs the commands when not on the host.
	Addon string
	// Enforced is true when that add-on reports that it enforces the network
	// policy.
	Enforced bool
	// Preset is the network preset in force: off, registries or all.
	Preset string
	// AllowRules is the number of hosts the chat allowed by a rule.
	AllowRules int
}

// Addon is an add-on whose tools the chat gets.
type Addon struct {
	ID, Title   string
	Connections int
}

// Connector is one of the person's MCP connectors.
type Connector struct{ ID, Name string }

// Input is what Classify needs to know about a chat.
type Input struct {
	// Chain is the serving chain of the chat's model. Empty means the model
	// is not known.
	Chain []ModelHop
	// Groups are the built-in tool groups of the chat.
	Groups []Group
	// Shell is set when bash can run in the chat.
	Shell *Shell
	// Addons are the add-ons whose tools the chat gets.
	Addons []Addon
	// MCPServers are the MCP servers of the model that are on and usable.
	MCPServers []string
	// Connectors are the person's MCP connectors that are on and usable.
	Connectors []Connector
	// Helpers maps a tool group to the serving chains of the helper models it
	// uses (media: vision and transcription; collections: embeddings).
	Helpers map[string][][]ModelHop
	// RemoteModels are the models of this instance on a proxy backend, for
	// the LocalAI client tools that can call any of them.
	RemoteModels []string
}

// The tool groups whose tools stay on this server. A group that is not here
// and has no rule of its own is unknown, so it is never local by default.
var localGroups = map[string]bool{
	"files": true, "changes": true, "projects": true, "memory": true, "history": true,
	"triggers": true, "subagents": true,
}

// Group names with a rule of their own.
const (
	groupWeb         = "web"
	groupShell       = "shell"
	groupMedia       = "media"
	groupCollections = "collections"
	groupClient      = "localai_client"
	groupAdmin       = "localai_admin"
	groupSavedAgents = "saved_agents"
)

// Classify decides the level of a chat.
func Classify(in Input) Result {
	var r []Reason
	r = append(r, modelReasons(in.Chain)...)
	tools := toolReasons(in)
	if len(tools) == 0 {
		tools = append(tools, Reason{Code: CodeNoTools, Level: Local, Change: ChangeTools})
	}
	r = append(r, tools...)
	level := Local
	for _, x := range r {
		if x.Level.rank() > level.rank() {
			level = x.Level
		}
	}
	// The facts that decide the level first; the order of the walk otherwise.
	slices.SortStableFunc(r, func(a, b Reason) int { return b.Level.rank() - a.Level.rank() })
	return Result{Level: level, Reasons: r}
}

// modelReasons classifies the serving chain of the chat's model. Every hop
// that is not local is a reason; when all are local, one reason says so for
// the chat's own model.
func modelReasons(chain []ModelHop) []Reason {
	if len(chain) == 0 {
		return []Reason{{Code: CodeModelUnknown, Level: Remote, Unknown: true, Change: ChangeModel}}
	}
	var out []Reason
	for _, h := range chain {
		switch {
		case !h.Found:
			out = append(out, Reason{Code: CodeModelUnknown, Level: Remote, Subject: h.Model, Via: h.Via, Unknown: true, Change: ChangeModel})
		case h.Remote:
			out = append(out, Reason{Code: CodeModelProxy, Level: Remote, Subject: h.Model, Via: h.Via, Detail: h.Backend, Upstream: h.Upstream, Change: ChangeModel})
		case h.External:
			out = append(out, Reason{Code: CodeModelExternal, Level: Remote, Subject: h.Model, Via: h.Via, Detail: h.Backend, Unknown: true, Change: ChangeModel})
		}
		if h.TooDeep {
			out = append(out, Reason{Code: CodeModelTooDeep, Level: Remote, Subject: h.Model, Via: h.Via, Unknown: true, Change: ChangeModel})
		}
		if h.Found && len(h.Tools) > 0 {
			out = append(out, Reason{Code: CodeModelTools, Level: Tools, Subject: h.Model, Via: h.Via, Detail: h.Tools[0], Count: len(h.Tools), Unknown: true, Change: ChangeModel})
		}
	}
	if !anyLevel(out, Remote) {
		// The backend shown is the first one written in the chain: an alias or
		// a failover chain has none of its own. Empty means it is detected
		// when the model loads.
		backend := ""
		for _, h := range chain {
			if h.Backend != "" {
				backend = h.Backend
				break
			}
		}
		out = append([]Reason{{Code: CodeModelLocal, Level: Local, Subject: chain[0].Model, Detail: backend, Count: len(chain), Change: ChangeModel}}, out...)
	}
	return out
}

func anyLevel(rs []Reason, l Level) bool {
	return slices.ContainsFunc(rs, func(r Reason) bool { return r.Level == l })
}

// toolReasons classifies what is on in the chat besides the model.
func toolReasons(in Input) []Reason {
	var out []Reason
	shellAddon := ""
	for _, g := range in.Groups {
		if !g.On {
			continue
		}
		switch {
		case g.Name == groupWeb:
			out = append(out, Reason{Code: CodeWeb, Level: Tools, Subject: g.Name, Detail: g.Provider, Change: ChangeTools})
		case g.Name == groupShell:
			if in.Shell == nil {
				// The group is on, but how its commands run is not known.
				out = append(out, Reason{Code: CodeShellUnenforced, Level: Tools, Subject: g.Name, Unknown: true, Change: ChangeTools})
				continue
			}
			shellAddon = in.Shell.Addon
			out = append(out, shellReason(*in.Shell))
		case g.Name == groupMedia || g.Name == groupCollections:
			out = append(out, helperReasons(g.Name, in.Helpers[g.Name])...)
		case g.Name == groupClient:
			if n := len(in.RemoteModels); n > 0 {
				out = append(out, Reason{Code: CodeClientTools, Level: Tools, Subject: g.Name, Count: n, Change: ChangeTools})
			}
		case g.Name == groupSavedAgents:
			out = append(out, Reason{Code: CodeSavedAgents, Level: Tools, Subject: g.Name, Unknown: true, Change: ChangeTools})
		case g.Name == groupAdmin:
			out = append(out, Reason{Code: CodeAdminTools, Level: Tools, Subject: g.Name, Change: ChangeTools})
		case localGroups[g.Name]:
		default:
			out = append(out, Reason{Code: CodeUnknownGroup, Level: Tools, Subject: g.Name, Unknown: true, Change: ChangeTools})
		}
	}
	for _, a := range in.Addons {
		// The add-on that runs bash is judged by its network policy above;
		// its other tools run in the same sandbox.
		if a.ID == shellAddon && in.Shell != nil && in.Shell.Enforced {
			continue
		}
		out = append(out, Reason{Code: CodeAddon, Level: Tools, Subject: a.ID, Title: a.Title, Count: a.Connections, Unknown: true, Change: ChangeAddon})
	}
	for _, n := range in.MCPServers {
		out = append(out, Reason{Code: CodeMCPServer, Level: Tools, Subject: n, Unknown: true, Change: ChangeTools})
	}
	for _, c := range in.Connectors {
		out = append(out, Reason{Code: CodeMCPConnector, Level: Tools, Subject: c.ID, Title: c.Name, Unknown: true, Change: ChangeConnectors})
	}
	return out
}

// shellReason classifies how bash runs. Only an isolated runner that reports
// that it enforces a network that is off, with no host allowed, is local.
func shellReason(sh Shell) Reason {
	switch {
	case sh.Host:
		return Reason{Code: CodeShellHost, Level: Tools, Subject: groupShell, Change: ChangeTools}
	case !sh.Enforced:
		return Reason{Code: CodeShellUnenforced, Level: Tools, Subject: sh.Addon, Unknown: true, Change: ChangeTools}
	case sh.Preset != "off":
		return Reason{Code: CodeShellNetwork, Level: Tools, Subject: sh.Addon, Detail: sh.Preset, Change: ChangeNetwork}
	case sh.AllowRules > 0:
		return Reason{Code: CodeShellRules, Level: Tools, Subject: sh.Addon, Count: sh.AllowRules, Change: ChangeNetwork}
	default:
		return Reason{Code: CodeShellOffline, Level: Local, Subject: sh.Addon, Detail: sh.Preset, Change: ChangeNetwork}
	}
}

// helperReasons classifies the helper models of a tool group. A helper model
// that is not local makes the group send data outside: the person's images,
// audio or documents go to it. An empty list means the group has no helper
// model to call.
func helperReasons(group string, chains [][]ModelHop) []Reason {
	var out []Reason
	for _, chain := range chains {
		for _, r := range modelReasons(chain) {
			if r.Level == Local {
				continue
			}
			r.Code, r.Level, r.Group, r.Change = CodeHelperModel, Tools, group, ChangeSettings
			out = append(out, r)
		}
	}
	return out
}
