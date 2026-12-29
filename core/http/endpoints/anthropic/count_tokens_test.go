package anthropic

import (
	"net/http"
	"net/http/httptest"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("CountTokensEndpoint", func() {
	DescribeTable("answers 404 for a model without a Messages upstream", func(cfg config.ModelConfig) {
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, countTokensPath, nil), rec)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, &schema.AnthropicRequest{Model: "m"})
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &cfg)
		Expect(CountTokensEndpoint(nil, config.NewApplicationConfig())(c)).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusNotFound))
		Expect(rec.Body.String()).To(ContainSubstring("not_found_error"))
	},
		Entry("a local model", config.ModelConfig{Name: "m", Backend: "llama-cpp"}),
		Entry("a chat completions upstream", config.ModelConfig{Name: "m", Backend: "cloud-proxy",
			Proxy: config.ProxyConfig{UpstreamURL: "https://example.com/v1/chat/completions"}}),
	)

	DescribeTable("isMessagesURL", func(raw string, want bool) { Expect(isMessagesURL(raw)).To(Equal(want)) },
		Entry("Anthropic", "https://api.anthropic.com/v1/messages", true),
		Entry("a gateway with a prefix and a slash", "https://example.com/anthropic/v1/messages/", true),
		Entry("a bare host", "https://example.com", false),
		Entry("another endpoint", "https://example.com/v1/chat/completions", false),
	)
})
