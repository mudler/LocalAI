package openai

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

var _ = Describe("ImageEndpoint response_format handling", func() {
	newContext := func(format any) echo.Context {
		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		c := e.NewContext(req, httptest.NewRecorder())
		input := &schema.OpenAIRequest{}
		input.Model = "m"
		input.ResponseFormat = format
		cfg := &config.ModelConfig{}
		if s, ok := format.(string); ok {
			cfg.ResponseFormat = s
		}
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, input)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		return c
	}

	It("accepts an omitted, url or b64_json response_format", func() {
		for _, f := range []any{nil, "", "url", "b64_json"} {
			Expect(ImageEndpoint(nil, nil, config.NewApplicationConfig())(newContext(f))).To(Succeed(), "%v", f)
		}
	})

	It("rejects an unknown response_format with 400", func() {
		for _, f := range []any{"b64", "base64", "png", map[string]any{"type": "b64_json"}} {
			err := ImageEndpoint(nil, nil, config.NewApplicationConfig())(newContext(f))
			Expect(err).To(HaveOccurred(), "%v", f)
			httpErr, ok := err.(*echo.HTTPError)
			Expect(ok).To(BeTrue(), "%v", f)
			Expect(httpErr.Code).To(Equal(http.StatusBadRequest), "%v", f)
		}
	})
})
