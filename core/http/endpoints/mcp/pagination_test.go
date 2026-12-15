package mcp

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// pagedSession connects to a server that returns one item per list page.
func pagedSession() NamedSession {
	srv := mcp.NewServer(&mcp.Implementation{Name: "paged", Version: "1"}, &mcp.ServerOptions{PageSize: 1})
	for _, name := range []string{"first", "second"} {
		mcp.AddTool(srv, &mcp.Tool{Name: name},
			func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
				return &mcp.CallToolResult{}, nil, nil
			})
		srv.AddPrompt(&mcp.Prompt{Name: name},
			func(context.Context, *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
				return &mcp.GetPromptResult{}, nil
			})
		srv.AddResource(&mcp.Resource{URI: "test://" + name, Name: name},
			func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return &mcp.ReadResourceResult{}, nil
			})
	}
	ct, st := mcp.NewInMemoryTransports()
	_, err := srv.Connect(context.Background(), st, nil)
	Expect(err).NotTo(HaveOccurred())
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(context.Background(), ct, nil)
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(cs.Close)
	return NamedSession{Name: "paged", Type: "remote", Session: cs}
}

var _ = Describe("MCP list pagination", func() {
	var sessions []NamedSession
	BeforeEach(func() {
		sessions = []NamedSession{pagedSession()}
	})

	It("discovers the tools of every page", func() {
		tools, err := DiscoverMCPTools(context.Background(), sessions)
		Expect(err).NotTo(HaveOccurred())
		Expect(tools).To(HaveLen(2))
	})

	It("discovers the prompts of every page", func() {
		prompts, err := DiscoverMCPPrompts(context.Background(), sessions)
		Expect(err).NotTo(HaveOccurred())
		Expect(prompts).To(HaveLen(2))
	})

	It("discovers the resources of every page", func() {
		resources, err := DiscoverMCPResources(context.Background(), sessions)
		Expect(err).NotTo(HaveOccurred())
		Expect(resources).To(HaveLen(2))
	})

	It("reports every page in the server listing", func() {
		servers, err := ListMCPServers(context.Background(), sessions)
		Expect(err).NotTo(HaveOccurred())
		Expect(servers).To(HaveLen(1))
		Expect(servers[0].Tools).To(ConsistOf("first", "second"))
		Expect(servers[0].Prompts).To(ConsistOf("first", "second"))
		Expect(servers[0].Resources).To(ConsistOf("test://first", "test://second"))
	})

	It("gives up on a server that never stops returning a cursor", func() {
		calls := 0
		_, err := collectPages(func(string) ([]int, string, error) {
			calls++
			return []int{calls}, "more", nil
		})
		Expect(err).To(HaveOccurred())
		Expect(calls).To(Equal(maxListPages))
	})

	It("fails the list when a later page fails", func() {
		_, err := collectPages(func(cursor string) ([]int, string, error) {
			if cursor == "" {
				return []int{1}, "next", nil
			}
			return nil, "", errors.New("boom")
		})
		Expect(err).To(MatchError("boom"))
	})
})
