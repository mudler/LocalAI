// SPDX-License-Identifier: MIT
package config

import "fmt"

// The values of the setting mcp_stdio. It decides who may save and start an
// MCP server of the stdio kind, which runs a command on the machine that runs
// LocalAI. MCP servers reached over HTTP are never affected.
const (
	// MCPStdioOff: no stdio MCP server is saved or started.
	MCPStdioOff = "off"
	// MCPStdioAdmin: only an administrator saves one; a saved one starts.
	MCPStdioAdmin = "admin"
	// MCPStdioOn: the same rules as admin, with no account needed. It is the
	// default when accounts are off: the one person who reaches the API is
	// its administrator already.
	MCPStdioOn = "on"
)

// ValidMCPStdio reports whether m is a value of mcp_stdio or empty (the default).
func ValidMCPStdio(m string) bool {
	return m == "" || m == MCPStdioOff || m == MCPStdioAdmin || m == MCPStdioOn
}

// EffectiveMCPStdio is mcp_stdio as it applies now. Empty is the default:
// admin when accounts are on, on when they are off.
func (o *ApplicationConfig) EffectiveMCPStdio() string {
	if m := o.ChatSelectionSnapshot().MCPStdio; m != "" {
		return m
	}
	if o.Auth.Enabled {
		return MCPStdioAdmin
	}
	return MCPStdioOn
}

// mcpStdioOffMessage is the message of a stdio MCP server that the setting refuses.
const mcpStdioOffMessage = "stdio MCP servers are turned off on this server (mcp_stdio is off): they run a command on the host. Use a remote HTTP MCP server, or ask an administrator to change the setting mcp_stdio"

// MCPStdioError says why a stdio MCP server may not be saved or started, or
// nil when it may. An administrator is required to save one with accounts on
// (admin), which the caller checks with its own view of the user.
func (o *ApplicationConfig) MCPStdioError() error {
	if o.EffectiveMCPStdio() == MCPStdioOff {
		return fmt.Errorf("%s", mcpStdioOffMessage)
	}
	return nil
}

// HasStdioServers reports whether the model config defines a stdio MCP server.
func (c MCPConfig) HasStdioServers() bool {
	if c.Stdio == "" {
		return false
	}
	_, stdio, err := (&c).MCPConfigFromYAML()
	return err != nil || len(stdio.Servers) > 0 // an unreadable value is treated as one: the safe side
}

// DefinesStdioMCP reports whether the model config defines a stdio MCP
// server, in its own MCP block or in the profile of an alias.
func (c *ModelConfig) DefinesStdioMCP() bool {
	return c.MCP.HasStdioServers() || c.Profile.MCP.HasStdioServers()
}
