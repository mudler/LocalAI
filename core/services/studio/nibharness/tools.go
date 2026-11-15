package nibharness

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mudler/cogito"
	"github.com/mudler/nib/chat"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// toolServer serves the session's tools over an in-memory MCP transport.
type toolServer struct {
	srv    *mcp.Server
	t      mcp.Transport
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// newToolServer returns the server, the client side transport for nib, and
// nothing else: the tools pass through chat.HostTransport.
func newToolServer(tools []session.Tool, withProgress func(context.Context, func(*contract.ToolProgress)) context.Context, emit func(session.Event)) (*toolServer, mcp.Transport, error) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "session-tools", Version: "v1"}, nil)
	for _, tl := range tools {
		if tl.Name == "" || tl.Run == nil {
			return nil, nil, fmt.Errorf("nib: tool %q is not complete", tl.Name)
		}
		var schema map[string]any
		if err := json.Unmarshal(tl.Schema, &schema); err != nil {
			return nil, nil, fmt.Errorf("nib: tool %q: bad schema: %w", tl.Name, err)
		}
		schema = normalizeObjectSchemas(schema)
		run := tl.Run
		srv.AddTool(&mcp.Tool{Name: tl.Name, Description: tl.Description, InputSchema: schema},
			func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				// Cogito sets this metadata from ToolChoice.ID on tools/call. Never
				// infer it from model arguments or from the most recent tool_start.
				if id, _ := req.Params.Meta[cogito.MCPToolCallIDMetaKey].(string); id != "" && withProgress != nil && emit != nil {
					ctx = withProgress(ctx, func(p *contract.ToolProgress) {
						var progress *session.ToolProgress
						if p != nil {
							progress = &session.ToolProgress{Message: p.Message, Percent: p.Percent}
						}
						emit(session.NewToolProgress(id, progress))
					})
				}
				out, err := run(ctx, req.Params.Arguments)
				if err != nil {
					return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil
				}
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out}}}, nil
			})
	}
	srvT, cliT := mcp.NewInMemoryTransports()
	return &toolServer{srv: srv, t: srvT}, chat.HostTransport(cliT), nil
}

// normalizeObjectSchemas makes a tool schema acceptable to upstream model
// providers whose validator requires every object schema to carry a
// "required" array (an empty one is valid JSON Schema). Providers that
// validate against a metaschema treat a missing "required" key as null and
// reject the whole tool list, so fill it in recursively.
func normalizeObjectSchemas(node any) map[string]any {
	m, ok := node.(map[string]any)
	if !ok {
		return nil
	}
	for k, v := range m {
		switch vv := v.(type) {
		case map[string]any:
			m[k] = normalizeObjectSchemas(vv)
		case []any:
			for i, item := range vv {
				if child, ok := item.(map[string]any); ok {
					vv[i] = normalizeObjectSchemas(child)
				}
			}
		}
	}
	_, hasProperties := m["properties"]
	required, ok := m["required"]
	if !ok {
		if hasProperties || m["type"] == "object" {
			m["required"] = []any{}
		}
		return m
	}
	if _, isList := required.([]any); !isList {
		m["required"] = []any{}
	}
	return m
}

func (s *toolServer) start(ctx context.Context) {
	ctx, s.cancel = context.WithCancel(ctx)
	s.wg.Go(func() {
		_ = s.srv.Run(ctx, s.t)
	})
}

func (s *toolServer) stop() {
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
}
