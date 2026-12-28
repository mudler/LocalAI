package mcp

import (
	"context"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/functions"
)

// MCPToolRequest is the NATS request-reply payload for executing an MCP tool
// on an agent worker. The frontend serializes the model's MCP server config
// so the worker can create sessions and execute the tool.
type MCPToolRequest struct {
	ModelName     string                                           `json:"model_name"`
	ToolName      string                                           `json:"tool_name"`
	Arguments     map[string]any                                   `json:"arguments,omitempty"`
	RemoteServers config.MCPGenericConfig[config.MCPRemoteServers] `json:"remote_servers"`
	StdioServers  config.MCPGenericConfig[config.MCPSTDIOServers]  `json:"stdio_servers"`
	// EnabledServers names the servers the caller may use; empty means all of
	// them. RemoteServers and StdioServers always hold the whole configuration
	// of the model, because the worker keeps one set of sessions per model.
	EnabledServers []string `json:"enabled_servers,omitempty"`
}

// ToolHandler serves one MCP tool request on an agent worker. It returns no
// error because every failure is an answer: the reply carries it in Error, so
// the requester never waits out its budget on silence.
type ToolHandler func(ctx context.Context, req MCPToolRequest) MCPToolResponse

// DiscoveryHandler serves one MCP discovery request on an agent worker, with
// the same failure contract as ToolHandler.
type DiscoveryHandler func(ctx context.Context, req MCPDiscoveryRequest) MCPDiscoveryResponse

// MCPToolResponse is the NATS reply for an MCP tool execution.
type MCPToolResponse struct {
	Result string `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

// MCPDiscoveryRequest is the NATS request-reply payload for discovering
// available MCP tools, prompts, and resources from a model's MCP servers.
type MCPDiscoveryRequest struct {
	ModelName     string                                           `json:"model_name"`
	RemoteServers config.MCPGenericConfig[config.MCPRemoteServers] `json:"remote_servers"`
	StdioServers  config.MCPGenericConfig[config.MCPSTDIOServers]  `json:"stdio_servers"`
	// EnabledServers names the servers the caller may use; empty means all of
	// them. RemoteServers and StdioServers always hold the whole configuration
	// of the model, because the worker keeps one set of sessions per model.
	EnabledServers []string `json:"enabled_servers,omitempty"`
}

// MCPDiscoveryResponse is the NATS reply for an MCP discovery request.
type MCPDiscoveryResponse struct {
	Servers []MCPServerInfo `json:"servers,omitempty"`
	Tools   []MCPToolDef    `json:"tools,omitempty"` // flattened tool list with functions
	Error   string          `json:"error,omitempty"`
}

// MCPServerInfo describes an MCP server and its available capabilities.
type MCPServerInfo struct {
	Name      string   `json:"name"`
	Type      string   `json:"type"`
	Tools     []string `json:"tools"`
	Prompts   []string `json:"prompts,omitempty"`
	Resources []string `json:"resources,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// MCPToolDef is a serializable tool definition (function schema) that can
// travel over NATS. Unlike MCPToolInfo which holds a live session pointer,
// this is pure data.
type MCPToolDef struct {
	ServerName string             `json:"server_name"`
	ToolName   string             `json:"tool_name"`
	Function   functions.Function `json:"function"`
}
