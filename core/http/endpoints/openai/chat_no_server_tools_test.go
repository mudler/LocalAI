package openai

import (
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	mcpTools "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A call made with auth.WithoutServerTools (an add-on running a person's
// model) must reach no tool on the server, also on a model with mcp.auto and
// also when the request names MCP servers or the assistant in its metadata.
var _ = Describe("ChatEndpoint without server tools", func() {
	run := func(fx *mcpAutoFixture, off bool, metadata map[string]string) []string {
		modelName := "no-server-tools-" + uuid.NewString()
		DeferCleanup(func() { mcpTools.CloseMCPSessions(modelName) })
		cfg := &config.ModelConfig{Name: modelName}
		cfg.MCP.Servers = `{"mcpServers": {"fixture": {"url": "` + fx.url + `"}}}`
		cfg.MCP.Auto = true
		cfg.Compression.Enabled = true
		input := &schema.OpenAIRequest{
			PredictionOptions: schema.PredictionOptions{BasicModelRequest: schema.BasicModelRequest{Model: modelName}},
			Messages:          []schema.Message{{Role: "user", Content: "hi", StringContent: "hi"}},
			Metadata:          metadata,
		}
		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}"))
		if off {
			req = req.WithContext(auth.WithoutServerTools(req.Context()))
		}
		c := e.NewContext(req, httptest.NewRecorder())
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		handler := ChatEndpoint(nil, nil, nil, &config.ApplicationConfig{}, nil, nil, nil, stopCompressor{})
		Expect(handler(c)).To(MatchError(ContainSubstring(errStopAfterTools.Error())))
		var names []string
		for _, t := range input.Tools {
			names = append(names, t.Function.Name)
		}
		return names
	}

	It("offers the model's MCP tools to an ordinary call (the control)", func() {
		fx := newMCPAutoFixture()
		Expect(run(fx, false, nil)).To(ContainElement("lookup"))
	})

	It("contacts no MCP server with mcp.auto", func() {
		fx := newMCPAutoFixture()
		Expect(run(fx, true, nil)).To(BeEmpty())
		Expect(fx.requests.Load()).To(BeZero(), "no MCP server may be contacted")
	})

	It("keeps the tool keys of the metadata away from the backend", func() {
		metadata := map[string]string{
			"mcp_servers": "fixture", "mcp_prompt": "p", "mcp_prompt_args": `{"a":"b"}`, "mcp_resources": "r",
			mcpTools.MetadataKeyLocalAIAssistant: "true",
			mcpTools.MetadataKeyAddonTools:       "true",
			mcpTools.MetadataKeyAddonToolIDs:     "notes",
			"enable_thinking":                    "false",
		}
		run(newMCPAutoFixture(), true, metadata)
		Expect(metadata).To(Equal(map[string]string{"enable_thinking": "false"}))
	})

	It("ignores MCP servers, prompts and the assistant named in the metadata", func() {
		fx := newMCPAutoFixture()
		Expect(run(fx, true, map[string]string{"mcp_servers": "fixture", "mcp_prompt": "p", "localai_assistant": "true", "localai_addon_tools": "true"})).To(BeEmpty())
		Expect(fx.requests.Load()).To(BeZero())
	})
})
