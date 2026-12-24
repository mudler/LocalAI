package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/mudler/LocalAI/core/schema"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// contextSession connects to a server with one prompt and one resource.
func contextSession() NamedSession {
	srv := mcp.NewServer(&mcp.Implementation{Name: "ctx", Version: "1"}, nil)
	srv.AddPrompt(&mcp.Prompt{Name: "greet"},
		func(context.Context, *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{
				{Role: "user", Content: &mcp.TextContent{Text: "prompt text"}},
			}}, nil
		})
	srv.AddResource(&mcp.Resource{URI: "test://doc", Name: "doc"},
		func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{
				{URI: "test://doc", Text: "resource body"},
			}}, nil
		})
	ct, st := mcp.NewInMemoryTransports()
	_, err := srv.Connect(context.Background(), st, nil)
	Expect(err).NotTo(HaveOccurred())
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(context.Background(), ct, nil)
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(cs.Close)
	return NamedSession{Name: "ctx", Type: "remote", Session: cs}
}

var _ = Describe("MCP prompt and resource injection", func() {
	// The chat templates read StringContent, so the injected text must be
	// there and not only in Content.
	It("puts the prompt and the resource in StringContent", func() {
		res, err := InjectMCPContext(context.Background(), []NamedSession{contextSession()}, "greet", nil, []string{"test://doc"})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.PromptMessages).To(HaveLen(1))
		Expect(res.PromptMessages[0].StringContent).To(Equal("prompt text"))

		messages := []schema.Message{{Role: "user", Content: "question", StringContent: "question"}}
		messages = append(res.PromptMessages, messages...)
		AppendResourceSuffix(messages, res.ResourceSuffix)
		last := messages[len(messages)-1]
		Expect(last.StringContent).To(HavePrefix("question"))
		Expect(last.StringContent).To(ContainSubstring("resource body"))
		Expect(last.Content).To(Equal(last.StringContent))
	})

	It("adds the resource as a text part to array content", func() {
		messages := []schema.Message{{
			Role:          "user",
			Content:       []any{map[string]any{"type": "text", "text": "question"}},
			StringContent: "question",
		}}
		AppendResourceSuffix(messages, "\n\nsuffix")
		Expect(messages[0].StringContent).To(Equal("question\n\nsuffix"))
		proto := schema.Messages(messages).ToProto()
		Expect(proto[0].Content).To(Equal("question\n\nsuffix"))
	})
})
