package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	localaitools "github.com/mudler/LocalAI/core/services/localaitools"
	mcpRemote "github.com/mudler/LocalAI/core/services/mcp"
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/mcpapps"
	"github.com/mudler/xlog"
)

// ToolExecutor abstracts MCP tool discovery and execution.
// Implementations handle local (in-process sessions) vs distributed (NATS) modes.
type ToolExecutor interface {
	// DiscoverTools returns the tool function schemas available from MCP servers.
	DiscoverTools(ctx context.Context) ([]functions.Function, error)
	// IsTool returns true if the given function name is an MCP tool.
	IsTool(name string) bool
	// ExecuteTool executes an MCP tool by name with the given JSON arguments.
	ExecuteTool(ctx context.Context, toolName, arguments string) (string, error)
	// HasTools returns true if any MCP tools are available.
	HasTools() bool
}

// ServerNamer is an executor that knows which configured server serves a
// tool.
type ServerNamer interface {
	// ServerOf is the name of the server that a call of tool goes to, or
	// empty.
	ServerOf(tool string) string
}

// ServerOf implements ServerNamer.
func (e *LocalToolExecutor) ServerOf(tool string) string {
	for _, t := range e.tools {
		if t.ToolName == tool {
			return t.ServerName
		}
	}
	return ""
}

// ServerOf implements ServerNamer.
func (e *DistributedToolExecutor) ServerOf(tool string) string {
	for _, t := range e.toolDefs {
		if t.ToolName == tool {
			return t.ServerName
		}
	}
	return ""
}

// LocalToolExecutor uses in-process MCP sessions for tool operations.
type LocalToolExecutor struct {
	tools []MCPToolInfo
}

// NewLocalToolExecutor creates a ToolExecutor from local named sessions.
// It discovers tools immediately and caches the result.
func NewLocalToolExecutor(ctx context.Context, sessions []NamedSession) *LocalToolExecutor {
	tools, err := DiscoverMCPTools(ctx, sessions)
	if err != nil {
		xlog.Error("Failed to discover MCP tools (local)", "error", err)
	}
	return &LocalToolExecutor{tools: tools}
}

func (e *LocalToolExecutor) DiscoverTools(_ context.Context) ([]functions.Function, error) {
	var fns []functions.Function
	for _, t := range e.tools {
		fns = append(fns, t.Function)
	}
	return fns, nil
}

func (e *LocalToolExecutor) IsTool(name string) bool {
	return IsMCPTool(e.tools, name)
}

func (e *LocalToolExecutor) ExecuteTool(ctx context.Context, toolName, arguments string) (string, error) {
	return ExecuteMCPToolCall(ctx, e.tools, toolName, arguments)
}

func (e *LocalToolExecutor) HasTools() bool {
	return len(e.tools) > 0
}

// DistributedToolExecutor routes tool operations to agent workers.
type DistributedToolExecutor struct {
	agentControl AgentControl
	modelName    string
	remote       config.MCPGenericConfig[config.MCPRemoteServers]
	stdio        config.MCPGenericConfig[config.MCPSTDIOServers]
	// enabled names the servers the executor may use; empty means all.
	enabled  []string
	toolDefs []mcpRemote.MCPToolDef
}

// NewDistributedToolExecutor creates a ToolExecutor that routes to agent workers.
// It discovers tools immediately with a discovery request to an agent worker.
// enabledServers names the servers to use; empty means all of them.
func NewDistributedToolExecutor(ctx context.Context, agentControl AgentControl, modelName string,
	remote config.MCPGenericConfig[config.MCPRemoteServers],
	stdio config.MCPGenericConfig[config.MCPSTDIOServers],
	enabledServers []string,
) *DistributedToolExecutor {
	e := &DistributedToolExecutor{
		agentControl: agentControl,
		modelName:    modelName,
		remote:       remote,
		stdio:        stdio,
		enabled:      enabledServers,
	}
	resp, err := DiscoverMCPToolsRemote(ctx, agentControl, modelName, remote, stdio, enabledServers)
	if err != nil {
		xlog.Error("Failed to discover MCP tools (distributed)", "error", err)
	} else if resp != nil {
		e.toolDefs = enabledToolDefs(resp.Tools, enabledServers)
	}
	return e
}

// enabledToolDefs keeps the tools of the enabled servers, as
// NamedSessionsFromMCPConfig keeps their sessions. No enabled servers keeps
// every tool. The slice it returns is a new one, so a cached answer is not
// changed.
// The worker answers for the enabled servers only; an older worker does not
// know the choice and answers for every server.
func enabledToolDefs(defs []mcpRemote.MCPToolDef, enabledServers []string) []mcpRemote.MCPToolDef {
	if len(enabledServers) == 0 {
		return defs
	}
	var kept []mcpRemote.MCPToolDef
	for _, td := range defs {
		if slices.Contains(enabledServers, td.ServerName) {
			kept = append(kept, td)
		}
	}
	return kept
}

func (e *DistributedToolExecutor) DiscoverTools(_ context.Context) ([]functions.Function, error) {
	var fns []functions.Function
	for _, td := range e.toolDefs {
		fns = append(fns, td.Function)
	}
	return fns, nil
}

func (e *DistributedToolExecutor) IsTool(name string) bool {
	return slices.ContainsFunc(e.toolDefs, func(td mcpRemote.MCPToolDef) bool {
		return td.ToolName == name
	})
}

func (e *DistributedToolExecutor) ExecuteTool(ctx context.Context, toolName, arguments string) (string, error) {
	return ExecuteMCPToolCallRemote(ctx, e.agentControl, e.modelName, e.remote, e.stdio, e.enabled, toolName, arguments)
}

func (e *DistributedToolExecutor) HasTools() bool {
	return len(e.toolDefs) > 0
}

// NewToolExecutor creates the appropriate ToolExecutor based on the current mode.
// When agentControl is non-nil, returns a DistributedToolExecutor that routes to agent workers.
// When agentControl is nil, creates local sessions and returns a LocalToolExecutor.
func NewToolExecutor(ctx context.Context, agentControl AgentControl, modelName string,
	remote config.MCPGenericConfig[config.MCPRemoteServers],
	stdio config.MCPGenericConfig[config.MCPSTDIOServers],
	enabledServers []string,
) ToolExecutor {
	if agentControl != nil {
		return NewDistributedToolExecutor(ctx, agentControl, modelName, remote, stdio, enabledServers)
	}
	sessions, err := namedSessions(ctx, modelName, remote, stdio, enabledServers)
	if err != nil || len(sessions) == 0 {
		if err != nil {
			xlog.Error("Failed to create MCP sessions", "error", err)
		}
		return &LocalToolExecutor{} // empty, HasTools() returns false
	}
	return NewLocalToolExecutor(ctx, sessions)
}

// AsUser returns an executor that runs every tool call with the rights of u:
// the user travels in the context of the call to the LocalAI Assistant
// server, whose inference tools then reach the API as that user. A nil user or
// nil executor returns exec unchanged.
func AsUser(exec ToolExecutor, u *auth.User) ToolExecutor {
	if exec == nil || u == nil {
		return exec
	}
	if ae, ok := exec.(AppExecutor); ok {
		return userAppExecutor{AppExecutor: ae, user: u}
	}
	return userExecutor{ToolExecutor: exec, user: u}
}

type userExecutor struct {
	ToolExecutor
	user *auth.User
}

func (e userExecutor) ExecuteTool(ctx context.Context, name, args string) (string, error) {
	return e.ToolExecutor.ExecuteTool(localaitools.WithUser(ctx, e.user), name, args)
}

type userAppExecutor struct {
	AppExecutor
	user *auth.User
}

func (e userAppExecutor) ExecuteTool(ctx context.Context, name, args string) (string, error) {
	return e.AppExecutor.ExecuteTool(localaitools.WithUser(ctx, e.user), name, args)
}

func (e userAppExecutor) ExecuteAppTool(ctx context.Context, server, tool string, args json.RawMessage) (mcpapps.CallResult, error) {
	return e.AppExecutor.ExecuteAppTool(localaitools.WithUser(ctx, e.user), server, tool, args)
}

// WithFiles returns an executor that runs every tool call with fs as the file
// store of the LocalAI client tools: they then read and write files only
// through fs. It is how a chat fences the client tools to the files the chat
// itself may reach. A nil fs or exec returns exec unchanged.
func WithFiles(exec ToolExecutor, fs localaitools.FileStore) ToolExecutor {
	if exec == nil || fs == nil {
		return exec
	}
	return filesExecutor{ToolExecutor: exec, fs: fs}
}

type filesExecutor struct {
	ToolExecutor
	fs localaitools.FileStore
}

func (e filesExecutor) ExecuteTool(ctx context.Context, name, args string) (string, error) {
	return e.ToolExecutor.ExecuteTool(localaitools.WithFiles(ctx, e.fs), name, args)
}

// Only returns an executor that offers and runs the tools for which keep is
// true. A call to another tool is refused, not passed on. It is how one MCP
// server serves two groups of tools to different callers.
func Only(exec ToolExecutor, keep func(name string) bool) ToolExecutor {
	if exec == nil || keep == nil {
		return exec
	}
	return filteredExecutor{ToolExecutor: exec, keep: keep}
}

type filteredExecutor struct {
	ToolExecutor
	keep func(name string) bool
}

func (e filteredExecutor) DiscoverTools(ctx context.Context) ([]functions.Function, error) {
	fns, err := e.ToolExecutor.DiscoverTools(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(fns), func(f functions.Function) bool { return !e.keep(f.Name) }), nil
}

func (e filteredExecutor) IsTool(name string) bool {
	return e.keep(name) && e.ToolExecutor.IsTool(name)
}

func (e filteredExecutor) ExecuteTool(ctx context.Context, name, args string) (string, error) {
	if !e.keep(name) {
		return "", fmt.Errorf("the tool %q is not offered here", name)
	}
	return e.ToolExecutor.ExecuteTool(ctx, name, args)
}

func (e filteredExecutor) HasTools() bool {
	fns, err := e.DiscoverTools(context.Background())
	return err == nil && len(fns) > 0
}
