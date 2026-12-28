package cli

import (
	"context"
	"net/http"
	"net/http/httptest"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/mudler/LocalAI/core/config"
	mcpTools "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	mcpRemote "github.com/mudler/LocalAI/core/services/mcp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// workerControl hands the frontend's MCP requests straight to the handlers of
// an agent worker, so a spec covers both ends of the distributed path.
type workerControl struct{}

func (workerControl) ExecuteMCPTool(ctx context.Context, req mcpRemote.MCPToolRequest) (*mcpRemote.MCPToolResponse, error) {
	resp := handleMCPToolRequest(ctx, req)
	return &resp, nil
}

func (workerControl) DiscoverMCPTools(ctx context.Context, req mcpRemote.MCPDiscoveryRequest) (*mcpRemote.MCPDiscoveryResponse, error) {
	resp := handleMCPDiscoveryRequest(ctx, req)
	return &resp, nil
}

// lookupServer serves the tool "lookup", which answers with the name of the
// server, and one tool that only this server has.
func lookupServer(name string) string {
	srv := mcp.NewServer(&mcp.Implementation{Name: name, Version: "1"}, nil)
	answer := func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: name}}}, nil, nil
	}
	mcp.AddTool(srv, &mcp.Tool{Name: "lookup", Description: "says which server answered"}, answer)
	mcp.AddTool(srv, &mcp.Tool{Name: "only_" + name, Description: "a tool of one server"}, answer)
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	// The client keeps a stream open; Close would wait for it.
	DeferCleanup(func() { ts.CloseClientConnections(); ts.Close() })
	return ts.URL
}

// A model can list several servers that offer a tool of the same name, such as
// one server per tenant. The caller's choice of servers has to hold on the
// worker too: otherwise the first server by name answers for all of them.
var _ = Describe("the MCP servers a caller chose, in a cluster", func() {
	const model = "agent-worker-mcp-servers-spec"

	var (
		remote config.MCPGenericConfig[config.MCPRemoteServers]
		stdio  config.MCPGenericConfig[config.MCPSTDIOServers]
	)

	BeforeEach(func() {
		remote = config.MCPGenericConfig[config.MCPRemoteServers]{Servers: config.MCPRemoteServers{
			"first":  {URL: lookupServer("first")},
			"second": {URL: lookupServer("second")},
		}}
	})

	AfterEach(func() {
		mcpTools.CloseMCPSessions(model)
	})

	names := func(exec mcpTools.ToolExecutor) []string {
		fns, err := exec.DiscoverTools(context.Background())
		Expect(err).ToNot(HaveOccurred())
		var out []string
		for _, f := range fns {
			out = append(out, f.Name)
		}
		return out
	}

	build := map[string]func(servers []string) mcpTools.ToolExecutor{
		"a plain executor": func(servers []string) mcpTools.ToolExecutor {
			return mcpTools.NewToolExecutor(context.Background(), workerControl{}, model, remote, stdio, servers)
		},
		"an executor with a discovery cache": func() func(servers []string) mcpTools.ToolExecutor {
			cache := &mcpTools.DiscoveryCache{}
			return func(servers []string) mcpTools.ToolExecutor {
				return cache.NewToolExecutor(context.Background(), workerControl{}, model, remote, stdio, servers)
			}
		}(),
	}

	for kind, executor := range build {
		It("sends a call to the chosen server, not to the first with that tool: "+kind, func() {
			for _, server := range []string{"second", "first", "second"} {
				exec := executor([]string{server})
				Expect(exec.ExecuteTool(context.Background(), "lookup", "{}")).To(Equal(server))
			}
		})

		It("offers and runs no tool of a server that was not chosen: "+kind, func() {
			exec := executor([]string{"second"})
			Expect(names(exec)).To(ConsistOf("lookup", "only_second"))
			_, err := exec.ExecuteTool(context.Background(), "only_first", "{}")
			Expect(err).To(MatchError(ContainSubstring(`MCP tool "only_first" not found`)))
		})

		It("offers every server when none was chosen: "+kind, func() {
			Expect(names(executor(nil))).To(ConsistOf("lookup", "only_first", "only_second"))
		})
	}
})
