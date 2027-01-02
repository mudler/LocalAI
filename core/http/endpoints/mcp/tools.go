package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	localaitools "github.com/mudler/LocalAI/core/services/localaitools"
	mcpRemote "github.com/mudler/LocalAI/core/services/mcp"

	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/httpclient"
	"github.com/mudler/LocalAI/pkg/mcptransport"
	"github.com/mudler/LocalAI/pkg/signals"
	"github.com/mudler/LocalAI/pkg/stderrtail"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/mudler/xlog"
)

// NamedSession pairs an MCP session with its server name and type.
type NamedSession struct {
	Name    string
	Type    string // "remote" or "stdio"
	Session *mcp.ClientSession
	Error   string
	// state is the cache's view of a session that NamedSessionsFromMCPConfig
	// manages; nil for a session made elsewhere, whose tools are never cached.
	state *sessionState
}

// MCPToolInfo holds a discovered MCP tool along with its origin session.
type MCPToolInfo struct {
	ServerName string
	ToolName   string
	Function   functions.Function
	Session    *mcp.ClientSession
	// Meta is the _meta of the tool, where MCP Apps declare their view.
	Meta map[string]any
	// ActAsUser makes a call carry the user of its context to the server. Only
	// the in-process LocalAI Assistant server sets it: a remote MCP server
	// never learns who the user is.
	ActAsUser bool
}

// MCPServerInfo describes an MCP server and its available tools, prompts, and resources.
type MCPServerInfo struct {
	Name      string   `json:"name"`
	Type      string   `json:"type"`
	Tools     []string `json:"tools"`
	Prompts   []string `json:"prompts,omitempty"`
	Resources []string `json:"resources,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// MCPPromptInfo holds a discovered MCP prompt along with its origin session.
type MCPPromptInfo struct {
	ServerName  string
	PromptName  string
	Description string
	Title       string
	Arguments   []*mcp.PromptArgument
	Session     *mcp.ClientSession
}

// MCPResourceInfo holds a discovered MCP resource along with its origin session.
type MCPResourceInfo struct {
	ServerName  string
	Name        string
	URI         string
	Description string
	MIMEType    string
	Session     *mcp.ClientSession
}

type sessionCache struct {
	mu      sync.Mutex
	cache   map[string][]*mcp.ClientSession
	cancels map[string]context.CancelFunc
}

var (
	cache = sessionCache{
		cache:   make(map[string][]*mcp.ClientSession),
		cancels: make(map[string]context.CancelFunc),
	}

	client = mcp.NewClient(&mcp.Implementation{Name: "LocalAI", Version: "v1.0.0"},
		&mcp.ClientOptions{ToolListChangedHandler: onToolListChanged})
)

// AgentControl carries the frontend's MCP verbs to one agent worker. A decoded
// reply is returned with a nil error even when its Error field is set: that is
// the worker's own answer. nodes.ErrNoRoute (wrapped) means no agent worker
// could be offered the request. A timeout, a transport fault or an unreadable
// reply is an ordinary error and never ErrNoRoute.
type AgentControl interface {
	ExecuteMCPTool(ctx context.Context, req mcpRemote.MCPToolRequest) (*mcpRemote.MCPToolResponse, error)
	DiscoverMCPTools(ctx context.Context, req mcpRemote.MCPDiscoveryRequest) (*mcpRemote.MCPDiscoveryResponse, error)
}

// MetadataKeyLocalAIAssistant is the request-metadata key the chat handler
// inspects to decide whether to wire the in-process admin MCP server. UI
// callers MUST use this constant rather than the raw string.
const MetadataKeyLocalAIAssistant = "localai_assistant"

// LocalAIAssistantFromMetadata reports whether the request opted into the
// "LocalAI Assistant" chat modality (admin in-process MCP tool surface).
// The MetadataKeyLocalAIAssistant key is consumed so it doesn't leak to
// the backend. Truthy values: "1", "true", "yes" (case-insensitive).
func LocalAIAssistantFromMetadata(metadata map[string]string) bool {
	raw, ok := metadata[MetadataKeyLocalAIAssistant]
	if !ok {
		return false
	}
	delete(metadata, MetadataKeyLocalAIAssistant)
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true
	}
	return false
}

// MCPServersFromMetadata extracts the MCP server list from the metadata map
// and returns the list. The "mcp_servers" key is consumed (deleted from the map)
// so it doesn't leak to the backend.
func MCPServersFromMetadata(metadata map[string]string) []string {
	raw, ok := metadata["mcp_servers"]
	if !ok || raw == "" {
		return nil
	}
	delete(metadata, "mcp_servers")
	servers := strings.Split(raw, ",")
	for i := range servers {
		servers[i] = strings.TrimSpace(servers[i])
	}
	return servers
}

// connectMCP performs the MCP initialize handshake with a bounded timeout.
//
// Without this bound, an unreachable remote server (capped only by the 360s
// httpClient timeout) or a stdio server whose handshake never completes blocks
// the caller indefinitely. Because the session cache mutex is held across
// connection setup, one stalled server also wedges every other MCP request for
// the same model, which surfaces in the UI as the server widget "spinning
// forever" (mudler/LocalAI#10880) - most visibly for cloud-proxy models, whose
// chat path never warms the session cache in the background.
//
// The session, once established, stays bound to the shared ctx (it is cancelled
// later via the cached cancel func on eviction/shutdown), so we cannot pass a
// WithTimeout context to Connect: firing the timeout would tear a healthy
// session down. Instead we run Connect on the shared ctx in a goroutine and stop
// waiting after the timeout. We deliberately do NOT cancel here - the ctx is
// shared with sibling servers that may already have connected. A genuinely
// stalled goroutine holds only that shared ctx and is reaped when the model's
// sessions are cancelled on eviction/shutdown.
func connectMCP(ctx context.Context, transport mcp.Transport, timeout time.Duration) (*mcp.ClientSession, error) {
	type result struct {
		session *mcp.ClientSession
		err     error
	}
	// Buffered so the goroutine can always send and exit, even after we stop
	// waiting on the timeout branch.
	done := make(chan result, 1)
	go func() {
		s, err := client.Connect(ctx, transport, nil)
		done <- result{session: s, err: err}
	}()
	select {
	case r := <-done:
		return r.session, r.err
	case <-time.After(timeout):
		return nil, fmt.Errorf("timed out after %s establishing MCP session (server unreachable?)", timeout)
	}
}

func SessionsFromMCPConfig(
	name string,
	remote config.MCPGenericConfig[config.MCPRemoteServers],
	stdio config.MCPGenericConfig[config.MCPSTDIOServers],
) ([]*mcp.ClientSession, error) {
	cache.mu.Lock()
	defer cache.mu.Unlock()

	sessions, exists := cache.cache[name]

	// Verify cached sessions are still alive.
	if exists {
		pingCtx, pingCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer pingCancel()
		alive := true
		for _, s := range sessions {
			if err := s.Ping(pingCtx, nil); err != nil {
				xlog.Warn("MCP session dead, evicting cache", "name", name, "error", err)
				alive = false
				break
			}
		}
		if !alive {
			if cancel, ok := cache.cancels[name]; ok {
				cancel()
			}
			delete(cache.cache, name)
			delete(cache.cancels, name)
			exists = false
		}
	}

	if exists {
		return sessions, nil
	}

	allSessions := []*mcp.ClientSession{}

	ctx, cancel := context.WithCancel(context.Background())

	// Get the list of all the tools that the Agent will be esposed to
	for _, server := range remote.Servers {
		xlog.Debug("[MCP remote server] Configuration", "server", server)
		authTransport, err := newRemoteServerTransport(server, httpclient.HardenedTransport())
		if err != nil {
			xlog.Error("Invalid MCP server authentication", "error", err, "url", server.URL)
			continue
		}
		httpClient := httpclient.New(
			httpclient.WithTimeout(config.DefaultMCPToolTimeout),
			httpclient.WithTransport(authTransport),
		)

		mcpSession, err := mcptransport.Connect(ctx, client, server.URL, httpClient, config.DefaultMCPDiscoveryTimeout)
		if err != nil {
			xlog.Error("Failed to connect to MCP server", "error", err, "url", server.URL)
			continue
		}
		xlog.Debug("[MCP remote server] Connected to MCP server", "url", server.URL)
		cache.cache[name] = append(cache.cache[name], mcpSession)
		allSessions = append(allSessions, mcpSession)
	}

	for name, server := range stdio.Servers {
		if err := stdioRefusal(); err != nil {
			xlog.Warn("Refusing to start a stdio MCP server", "name", name, "reason", err)
			continue
		}
		xlog.Debug("[MCP stdio server] Configuration", "server", server)
		command, tail := newStdioCommand(server)
		transport := &mcp.CommandTransport{Command: command}
		mcpSession, err := connectMCP(ctx, transport, config.DefaultMCPDiscoveryTimeout)
		if err != nil {
			xlog.Error("Failed to start MCP server", "error", err, "command", command, "command_output", stdioFailureOutput(tail, server))
			continue
		}
		xlog.Debug("[MCP stdio server] Connected to MCP server", "command", command)
		rememberTail(mcpSession, tail, server)
		cache.cache[name] = append(cache.cache[name], mcpSession)
		allSessions = append(allSessions, mcpSession)
	}

	cache.cancels[name] = cancel

	return allSessions, nil
}

// IsAddonToolName reports whether a tool name is in the add-on namespace, which
// belongs to the broker. A consumer of shared MCP sessions uses it to drop such
// a tool, so only the adapter's own importers name the namespace.
func IsAddonToolName(name string) bool { return addontools.IsToolName(name) }

// DiscoverMCPTools queries each session for its tools and converts them to functions.Function.
// Deduplicates by tool name (first server wins).
func DiscoverMCPTools(ctx context.Context, sessions []NamedSession) ([]MCPToolInfo, error) {
	seen := make(map[string]bool)
	var result []MCPToolInfo

	lists := listTools(ctx, sessions)
	for i, ns := range sessions {
		for _, tool := range lists[i] {
			if seen[tool.Name] {
				continue
			}
			// The add-on namespace belongs to the broker. A session is shared
			// by every user of its model, so a tool it publishes under that
			// namespace is never offered: it could pass for a brokered call.
			if addontools.IsToolName(tool.Name) {
				xlog.Warn("Ignoring MCP tool in the reserved add-on namespace", "tool", tool.Name, "server", ns.Name)
				continue
			}
			seen[tool.Name] = true

			f := functions.Function{
				Name:        tool.Name,
				Description: tool.Description,
			}

			// Convert InputSchema to map[string]any for functions.Function
			if tool.InputSchema != nil {
				schemaBytes, err := json.Marshal(tool.InputSchema)
				if err == nil {
					var params map[string]any
					if err := json.Unmarshal(schemaBytes, &params); err == nil {
						f.Parameters = params
					} else {
						xlog.Warn("Failed to unmarshal MCP tool input schema", "tool", tool.Name, "error", err)
					}
				}
			}
			if f.Parameters == nil {
				f.Parameters = map[string]any{
					"type":       "object",
					"properties": map[string]any{},
				}
			}

			result = append(result, MCPToolInfo{
				ServerName: ns.Name,
				ToolName:   tool.Name,
				Function:   f,
				Session:    ns.Session,
				Meta:       tool.Meta,
			})
		}
	}
	return result, nil
}

// callMCPTool finds the tool of a server (any server when server is empty) and
// calls it. The add-on namespace is refused here, so no caller can reach it.
func callMCPTool(ctx context.Context, tools []MCPToolInfo, server, toolName string, arguments string) (*mcp.CallToolResult, error) {
	if addontools.IsToolName(toolName) {
		return nil, ErrAddonToolsUnsupported
	}
	var toolInfo *MCPToolInfo
	for i := range tools {
		if tools[i].ToolName == toolName && (server == "" || tools[i].ServerName == server) {
			toolInfo = &tools[i]
			break
		}
	}
	if toolInfo == nil {
		return nil, fmt.Errorf("MCP tool %q not found", toolName)
	}

	// A tool without parameters is called with an empty object, never null:
	// many MCP servers validate the arguments against an object schema and
	// reject null ("got null, want object"), and a model may send "", "null"
	// or nothing at all for such a tool.
	args := map[string]any{}
	if arguments != "" {
		if err := json.Unmarshal([]byte(arguments), &args); err != nil {
			return nil, fmt.Errorf("failed to parse arguments for tool %q: %w", toolName, err)
		}
		if args == nil {
			args = map[string]any{}
		}
	}

	params := &mcp.CallToolParams{
		Name:      toolName,
		Arguments: args,
	}
	if toolInfo.ActAsUser {
		meta, release := localaitools.ActingUserMeta(ctx)
		defer release()
		params.Meta = meta
	}
	result, err := toolInfo.Session.CallTool(ctx, params)
	if st := stateOf(toolInfo.Session); st != nil {
		if err != nil {
			// The session may be dead: the next lookup pings it, and connects
			// again if it does not answer.
			st.suspect()
		} else {
			st.answered()
		}
	}
	if err != nil {
		output := tailOutput(toolInfo.Session)
		if output != "" {
			xlog.Warn("MCP tool call failed", "error", err, "server", toolInfo.ServerName, "tool", toolName, "command_output", output)
		}
		return nil, stderrtail.Wrap(fmt.Errorf("MCP tool %q call failed: %w", toolName, err), output)
	}
	return result, nil
}

// resultText is the text a model sees for a tool result.
func resultText(result *mcp.CallToolResult) string {
	var texts []string
	for _, content := range result.Content {
		switch c := content.(type) {
		case *mcp.TextContent:
			texts = append(texts, c.Text)
		case *mcp.EmbeddedResource:
			// Servers such as github-mcp-server send the payload (a file's
			// contents) as an embedded resource next to a short status text.
			if c.Resource != nil && c.Resource.Text != "" {
				texts = append(texts, c.Resource.Text)
			}
		}
	}
	if len(texts) == 0 {
		// Fallback: marshal the whole result
		data, _ := json.Marshal(result.Content)
		return string(data)
	}
	if len(texts) == 1 {
		return texts[0]
	}
	combined, _ := json.Marshal(texts)
	return string(combined)
}

// ExecuteMCPToolCall finds the matching tool and executes it.
func ExecuteMCPToolCall(ctx context.Context, tools []MCPToolInfo, toolName string, arguments string) (string, error) {
	result, err := callMCPTool(ctx, tools, "", toolName, arguments)
	if err != nil {
		return "", err
	}
	return resultText(result), nil
}

// withoutRefusedStdio is the stdio config to send to an agent worker: empty
// when the policy refuses stdio servers, so the frontend never asks a worker
// to start a command that it would not start itself.
func withoutRefusedStdio(stdio config.MCPGenericConfig[config.MCPSTDIOServers]) config.MCPGenericConfig[config.MCPSTDIOServers] {
	if len(stdio.Servers) == 0 {
		return stdio
	}
	if err := stdioRefusal(); err != nil {
		xlog.Warn("Not sending stdio MCP servers to an agent worker", "reason", err)
		return config.MCPGenericConfig[config.MCPSTDIOServers]{}
	}
	return stdio
}

// ExecuteMCPToolCallRemote routes an MCP tool execution request to an agent worker.
// Used in distributed mode when the frontend doesn't hold MCP sessions locally.
// Only the servers of enabledServers are asked (all of them when it is empty).
func ExecuteMCPToolCallRemote(
	ctx context.Context,
	agentControl AgentControl,
	modelName string,
	remote config.MCPGenericConfig[config.MCPRemoteServers],
	stdio config.MCPGenericConfig[config.MCPSTDIOServers],
	enabledServers []string,
	toolName, arguments string,
) (string, error) {
	if addontools.IsToolName(toolName) {
		return "", ErrAddonToolsUnsupported
	}
	if agentControl == nil {
		return "", fmt.Errorf("agent control not configured for distributed MCP")
	}

	var args map[string]any
	if arguments != "" {
		if err := json.Unmarshal([]byte(arguments), &args); err != nil {
			return "", fmt.Errorf("invalid tool arguments JSON: %w", err)
		}
	}
	stdio = withoutRefusedStdio(stdio)

	req := mcpRemote.MCPToolRequest{
		ModelName:      modelName,
		ToolName:       toolName,
		Arguments:      args,
		RemoteServers:  remote,
		StdioServers:   stdio,
		EnabledServers: enabledServers,
	}

	ctx, cancel := context.WithTimeout(ctx, config.DefaultMCPToolTimeout)
	defer cancel()
	resp, err := agentControl.ExecuteMCPTool(ctx, req)
	if err != nil {
		return "", fmt.Errorf("remote MCP tool request failed: %w", err)
	}
	if resp.Error != "" {
		return "", fmt.Errorf("remote MCP tool error: %s", resp.Error)
	}
	return resp.Result, nil
}

// DiscoverMCPToolsRemote routes an MCP discovery request to an agent worker.
// Returns server info and tool function schemas from the remote worker, for the
// servers of enabledServers (all of them when it is empty).
func DiscoverMCPToolsRemote(
	ctx context.Context,
	agentControl AgentControl,
	modelName string,
	remote config.MCPGenericConfig[config.MCPRemoteServers],
	stdio config.MCPGenericConfig[config.MCPSTDIOServers],
	enabledServers []string,
) (*mcpRemote.MCPDiscoveryResponse, error) {
	if agentControl == nil {
		return nil, fmt.Errorf("agent control not configured for distributed MCP")
	}

	stdio = withoutRefusedStdio(stdio)
	req := mcpRemote.MCPDiscoveryRequest{
		ModelName:      modelName,
		RemoteServers:  remote,
		StdioServers:   stdio,
		EnabledServers: enabledServers,
	}

	ctx, cancel := context.WithTimeout(ctx, config.DefaultMCPDiscoveryTimeout)
	defer cancel()
	resp, err := agentControl.DiscoverMCPTools(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("remote MCP discovery request failed: %w", err)
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("remote MCP discovery error: %s", resp.Error)
	}
	return resp, nil
}

// maxListPages bounds how many pages one list call follows, so a server that
// keeps returning a cursor cannot hold a request for as long as its context
// lives.
const maxListPages = 100

// collectPages follows nextCursor until the server stops returning one. A
// failed page fails the whole list, so that a partial one is never cached. A
// server that is still offering pages after maxListPages makes the list fail
// too, for the same reason.
func collectPages[T any](page func(cursor string) (items []T, next string, err error)) ([]T, error) {
	var items []T
	cursor := ""
	for range maxListPages {
		got, next, err := page(cursor)
		if err != nil {
			return nil, err
		}
		items = append(items, got...)
		if next == "" {
			return items, nil
		}
		cursor = next
	}
	return nil, fmt.Errorf("the server still returned a cursor after %d pages", maxListPages)
}

func sessionTools(ctx context.Context, s *mcp.ClientSession) ([]*mcp.Tool, error) {
	return collectPages(func(cursor string) ([]*mcp.Tool, string, error) {
		res, err := s.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, "", err
		}
		return res.Tools, res.NextCursor, nil
	})
}

func sessionPrompts(ctx context.Context, s *mcp.ClientSession) ([]*mcp.Prompt, error) {
	return collectPages(func(cursor string) ([]*mcp.Prompt, string, error) {
		res, err := s.ListPrompts(ctx, &mcp.ListPromptsParams{Cursor: cursor})
		if err != nil {
			return nil, "", err
		}
		return res.Prompts, res.NextCursor, nil
	})
}

func sessionResources(ctx context.Context, s *mcp.ClientSession) ([]*mcp.Resource, error) {
	return collectPages(func(cursor string) ([]*mcp.Resource, string, error) {
		res, err := s.ListResources(ctx, &mcp.ListResourcesParams{Cursor: cursor})
		if err != nil {
			return nil, "", err
		}
		return res.Resources, res.NextCursor, nil
	})
}

// ListMCPServers returns server info with tool, prompt, and resource names for each session.
func ListMCPServers(ctx context.Context, sessions []NamedSession) ([]MCPServerInfo, error) {
	var result []MCPServerInfo
	for _, ns := range sessions {
		info := MCPServerInfo{
			Name:  ns.Name,
			Type:  ns.Type,
			Tools: []string{},
			Error: ns.Error,
		}
		if ns.Session == nil {
			result = append(result, info)
			continue
		}
		tools, err := sessionTools(ctx, ns.Session)
		if err != nil {
			xlog.Error("Failed to list tools from MCP server", "error", err, "server", ns.Name)
			info.Error = fmt.Sprintf("failed to list tools: %v", err)
		} else {
			for _, tool := range tools {
				info.Tools = append(info.Tools, tool.Name)
			}
		}

		prompts, err := sessionPrompts(ctx, ns.Session)
		if err != nil {
			xlog.Debug("Failed to list prompts from MCP server", "error", err, "server", ns.Name)
		} else {
			for _, p := range prompts {
				info.Prompts = append(info.Prompts, p.Name)
			}
		}

		resources, err := sessionResources(ctx, ns.Session)
		if err != nil {
			xlog.Debug("Failed to list resources from MCP server", "error", err, "server", ns.Name)
		} else {
			for _, r := range resources {
				info.Resources = append(info.Resources, r.URI)
			}
		}

		result = append(result, info)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Type != result[j].Type {
			return result[i].Type < result[j].Type
		}
		return result[i].Name < result[j].Name
	})
	return result, nil
}

// IsMCPTool checks if a tool name is in the MCP tool list.
func IsMCPTool(tools []MCPToolInfo, name string) bool {
	for _, t := range tools {
		if t.ToolName == name {
			return true
		}
	}
	return false
}

// DiscoverMCPPrompts queries each session for its prompts.
// Deduplicates by prompt name (first server wins).
func DiscoverMCPPrompts(ctx context.Context, sessions []NamedSession) ([]MCPPromptInfo, error) {
	seen := make(map[string]bool)
	var result []MCPPromptInfo

	for _, ns := range sessions {
		if ns.Session == nil {
			continue
		}
		prompts, err := sessionPrompts(ctx, ns.Session)
		if err != nil {
			xlog.Error("Failed to list prompts from MCP server", "error", err, "server", ns.Name)
			continue
		}
		for _, p := range prompts {
			if seen[p.Name] {
				continue
			}
			seen[p.Name] = true
			result = append(result, MCPPromptInfo{
				ServerName:  ns.Name,
				PromptName:  p.Name,
				Description: p.Description,
				Title:       p.Title,
				Arguments:   p.Arguments,
				Session:     ns.Session,
			})
		}
	}
	return result, nil
}

// GetMCPPrompt finds and expands a prompt by name using the discovered prompts list.
func GetMCPPrompt(ctx context.Context, prompts []MCPPromptInfo, name string, args map[string]string) ([]*mcp.PromptMessage, error) {
	var info *MCPPromptInfo
	for i := range prompts {
		if prompts[i].PromptName == name {
			info = &prompts[i]
			break
		}
	}
	if info == nil {
		return nil, fmt.Errorf("MCP prompt %q not found", name)
	}

	result, err := info.Session.GetPrompt(ctx, &mcp.GetPromptParams{
		Name:      name,
		Arguments: args,
	})
	if err != nil {
		return nil, fmt.Errorf("MCP prompt %q get failed: %w", name, err)
	}
	return result.Messages, nil
}

// DiscoverMCPResources queries each session for its resources.
// Deduplicates by URI (first server wins).
func DiscoverMCPResources(ctx context.Context, sessions []NamedSession) ([]MCPResourceInfo, error) {
	seen := make(map[string]bool)
	var result []MCPResourceInfo

	for _, ns := range sessions {
		if ns.Session == nil {
			continue
		}
		resources, err := sessionResources(ctx, ns.Session)
		if err != nil {
			xlog.Error("Failed to list resources from MCP server", "error", err, "server", ns.Name)
			continue
		}
		for _, r := range resources {
			if seen[r.URI] {
				continue
			}
			seen[r.URI] = true
			result = append(result, MCPResourceInfo{
				ServerName:  ns.Name,
				Name:        r.Name,
				URI:         r.URI,
				Description: r.Description,
				MIMEType:    r.MIMEType,
				Session:     ns.Session,
			})
		}
	}
	return result, nil
}

// ReadMCPResource reads a resource by URI from the matching session.
func ReadMCPResource(ctx context.Context, resources []MCPResourceInfo, uri string) (string, error) {
	var info *MCPResourceInfo
	for i := range resources {
		if resources[i].URI == uri {
			info = &resources[i]
			break
		}
	}
	if info == nil {
		return "", fmt.Errorf("MCP resource %q not found", uri)
	}

	result, err := info.Session.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		return "", fmt.Errorf("MCP resource %q read failed: %w", uri, err)
	}

	var texts []string
	for _, c := range result.Contents {
		if c.Text != "" {
			texts = append(texts, c.Text)
		}
	}
	return strings.Join(texts, "\n"), nil
}

// MCPPromptFromMetadata extracts the prompt name and arguments from metadata.
// The "mcp_prompt" and "mcp_prompt_args" keys are consumed (deleted from the map).
func MCPPromptFromMetadata(metadata map[string]string) (string, map[string]string) {
	name, ok := metadata["mcp_prompt"]
	if !ok || name == "" {
		return "", nil
	}
	delete(metadata, "mcp_prompt")

	var args map[string]string
	if raw, ok := metadata["mcp_prompt_args"]; ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &args)
		delete(metadata, "mcp_prompt_args")
	}
	return name, args
}

// MCPResourcesFromMetadata extracts resource URIs from metadata.
// The "mcp_resources" key is consumed (deleted from the map).
func MCPResourcesFromMetadata(metadata map[string]string) []string {
	raw, ok := metadata["mcp_resources"]
	if !ok || raw == "" {
		return nil
	}
	delete(metadata, "mcp_resources")
	uris := strings.Split(raw, ",")
	for i := range uris {
		uris[i] = strings.TrimSpace(uris[i])
	}
	return uris
}

// PromptMessageToText extracts text from a PromptMessage's Content.
func PromptMessageToText(msg *mcp.PromptMessage) string {
	if tc, ok := msg.Content.(*mcp.TextContent); ok {
		return tc.Text
	}
	// Fallback: marshal content
	data, _ := json.Marshal(msg.Content)
	return string(data)
}

// CloseMCPSessions closes all MCP sessions for a given model and removes them from the cache.
// This should be called when a model is unloaded or shut down.
func CloseMCPSessions(modelName string) {
	// Close sessions in the unnamed cache
	cache.mu.Lock()
	if sessions, ok := cache.cache[modelName]; ok {
		for _, s := range sessions {
			_ = s.Close()
		}
		delete(cache.cache, modelName)
	}
	if cancel, ok := cache.cancels[modelName]; ok {
		cancel()
		delete(cache.cancels, modelName)
	}
	cache.mu.Unlock()

	// Close sessions in the named cache
	if m := takeNamed(modelName); m != nil {
		m.close()
	}

	xlog.Debug("Closed MCP sessions for model", "model", modelName)
}

// CloseAllMCPSessions closes all cached MCP sessions across all models.
// This should be called during graceful shutdown.
func CloseAllMCPSessions() {
	cache.mu.Lock()
	for name, sessions := range cache.cache {
		for _, s := range sessions {
			_ = s.Close()
		}
		if cancel, ok := cache.cancels[name]; ok {
			cancel()
		}
	}
	cache.cache = make(map[string][]*mcp.ClientSession)
	cache.cancels = make(map[string]context.CancelFunc)
	cache.mu.Unlock()

	closeAllNamed()

	xlog.Debug("Closed all MCP sessions")
}

func init() {
	signals.RegisterGracefulTerminationHandler(func() {
		CloseAllMCPSessions()
	})
}

// MCPContextResult holds the results of MCP prompt and resource discovery
// so callers can inject them into their message slices.
type MCPContextResult struct {
	// PromptMessages are schema.Message values converted from MCP prompts,
	// intended to be prepended to the conversation.
	PromptMessages []schema.Message

	// ResourceSuffix is the formatted text of all discovered MCP resources,
	// intended to be appended to the last user message's content.
	// Empty string when no resources were requested or found.
	ResourceSuffix string
}

// InjectMCPContext discovers MCP prompts and resources from the given named sessions
// and returns them in a form ready for injection into any endpoint's message list.
func InjectMCPContext(
	ctx context.Context,
	namedSessions []NamedSession,
	mcpPromptName string,
	mcpPromptArgs map[string]string,
	mcpResourceURIs []string,
) (*MCPContextResult, error) {
	result := &MCPContextResult{}

	if mcpPromptName != "" {
		prompts, discErr := DiscoverMCPPrompts(ctx, namedSessions)
		if discErr != nil {
			xlog.Error("Failed to discover MCP prompts", "error", discErr)
		} else {
			promptMsgs, getErr := GetMCPPrompt(ctx, prompts, mcpPromptName, mcpPromptArgs)
			if getErr != nil {
				xlog.Error("Failed to get MCP prompt", "error", getErr)
			} else {
				for _, pm := range promptMsgs {
					text := PromptMessageToText(pm)
					result.PromptMessages = append(result.PromptMessages, schema.Message{
						Role:          string(pm.Role),
						Content:       text,
						StringContent: text,
					})
				}
				xlog.Debug("MCP prompt discovered", "prompt", mcpPromptName, "messages", len(result.PromptMessages))
			}
		}
	}

	if len(mcpResourceURIs) > 0 {
		resources, discErr := DiscoverMCPResources(ctx, namedSessions)
		if discErr != nil {
			xlog.Error("Failed to discover MCP resources", "error", discErr)
		} else {
			var resourceTexts []string
			for _, uri := range mcpResourceURIs {
				content, readErr := ReadMCPResource(ctx, resources, uri)
				if readErr != nil {
					xlog.Error("Failed to read MCP resource", "error", readErr, "uri", uri)
					continue
				}
				name := uri
				for _, r := range resources {
					if r.URI == uri {
						name = r.Name
						break
					}
				}
				resourceTexts = append(resourceTexts, fmt.Sprintf("--- MCP Resource: %s ---\n%s", name, content))
			}
			if len(resourceTexts) > 0 {
				result.ResourceSuffix = "\n\n" + strings.Join(resourceTexts, "\n\n")
				xlog.Debug("MCP resources discovered", "count", len(resourceTexts))
			}
		}
	}

	return result, nil
}

// AppendResourceSuffix appends the resource suffix from an MCPContextResult
// to the last message's content in the given message slice. The suffix goes
// into StringContent too, which the chat templates read; array content gets
// it as one more text part.
func AppendResourceSuffix(messages []schema.Message, suffix string) {
	if suffix == "" || len(messages) == 0 {
		return
	}
	last := &messages[len(messages)-1]
	switch ct := last.Content.(type) {
	case string:
		last.Content = ct + suffix
	case []any:
		last.Content = append(ct, map[string]any{"type": "text", "text": suffix})
	case nil:
		last.Content = last.StringContent + suffix
	default:
		last.Content = fmt.Sprintf("%v%s", ct, suffix)
	}
	last.StringContent += suffix
}
