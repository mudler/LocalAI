package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// resourceSession is a connected in-memory MCP server whose tools answer the
// way github-mcp-server's get_file_contents does: a short status text plus the
// payload as an embedded resource.
func resourceSession() NamedSession {
	srv := mcp.NewServer(&mcp.Implementation{Name: "files", Version: "1"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "get_file_contents"},
		func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.TextContent{Text: "successfully downloaded text file (SHA: abc)"},
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "repo://o/r/contents/README.md", MIMEType: "text/markdown", Text: "# Title\nbody"}},
			}}, nil, nil
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "read_resource_only"},
		func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "file:///notes.txt", MIMEType: "text/plain", Text: "just the notes"}},
			}}, nil, nil
		})
	ct, st := mcp.NewInMemoryTransports()
	_, err := srv.Connect(context.Background(), st, nil)
	Expect(err).NotTo(HaveOccurred())
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(context.Background(), ct, nil)
	Expect(err).NotTo(HaveOccurred())
	return NamedSession{Name: "files", Type: "remote", Session: cs}
}

var _ = Describe("MCP tool results with embedded resources", func() {
	var exec *LocalToolExecutor
	BeforeEach(func() {
		exec = NewLocalToolExecutor(context.Background(), []NamedSession{resourceSession()})
	})

	It("gives the model the text of an embedded resource next to a text block", func() {
		out, err := exec.ExecuteTool(context.Background(), "get_file_contents", `{}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring("successfully downloaded text file"))
		Expect(out).To(ContainSubstring(`# Title\nbody`))
	})

	It("gives the model the plain text of a result that is only an embedded resource", func() {
		out, err := exec.ExecuteTool(context.Background(), "read_resource_only", `{}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal("just the notes"))
	})
})
