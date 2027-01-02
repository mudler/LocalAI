package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type zoneIn struct {
	Zone string `json:"zone"`
}

// argsSession is a connected in-memory MCP server whose tools echo the raw
// arguments they received, so a test can assert what LocalAI forwarded.
func argsSession(name string) NamedSession {
	srv := mcp.NewServer(&mcp.Implementation{Name: name, Version: "1"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "noop"},
		func(_ context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(req.Params.Arguments)}}}, nil, nil
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "zone"},
		func(_ context.Context, req *mcp.CallToolRequest, _ zoneIn) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(req.Params.Arguments)}}}, nil, nil
		})
	ct, st := mcp.NewInMemoryTransports()
	_, err := srv.Connect(context.Background(), st, nil)
	Expect(err).NotTo(HaveOccurred())
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(context.Background(), ct, nil)
	Expect(err).NotTo(HaveOccurred())
	return NamedSession{Name: name, Type: "remote", Session: cs}
}

var _ = Describe("callMCPTool arguments", func() {
	It("sends an empty object for a tool with no arguments", func() {
		tools := []MCPToolInfo{{ServerName: "clock", ToolName: "noop", Session: argsSession("clock").Session}}
		for _, arguments := range []string{"", "null", "{}"} {
			res, err := callMCPTool(context.Background(), tools, "", "noop", arguments)
			Expect(err).NotTo(HaveOccurred(), arguments)
			Expect(res.Content).To(HaveLen(1))
			text, ok := res.Content[0].(*mcp.TextContent)
			Expect(ok).To(BeTrue())
			Expect(text.Text).To(Equal("{}"), "arguments input %q", arguments)
		}
	})

	It("passes real arguments through unchanged", func() {
		tools := []MCPToolInfo{{ServerName: "clock", ToolName: "zone", Session: argsSession("clock").Session}}
		res, err := callMCPTool(context.Background(), tools, "", "zone", `{"zone":"UTC"}`)
		Expect(err).NotTo(HaveOccurred())
		text, ok := res.Content[0].(*mcp.TextContent)
		Expect(ok).To(BeTrue())
		Expect(text.Text).To(MatchJSON(`{"zone":"UTC"}`))
	})
})
