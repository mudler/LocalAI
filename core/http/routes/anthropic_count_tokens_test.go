package routes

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

var _ = Describe("setAnthropicRequestContext", func() {
	DescribeTable("requires max_tokens for a message, not for counting", func(path string, reached bool) {
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, path, nil), httptest.NewRecorder())
		c.SetPath(path)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, &schema.AnthropicRequest{Model: "m"})
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, &config.ModelConfig{Name: "m"})
		called := false
		err := setAnthropicRequestContext(config.NewApplicationConfig())(func(echo.Context) error { called = true; return nil })(c)
		Expect(called).To(Equal(reached))
		Expect(err == nil).To(Equal(reached))
	},
		Entry("message", "/v1/messages", false),
		Entry("count", "/v1/messages/count_tokens", true),
	)
})
