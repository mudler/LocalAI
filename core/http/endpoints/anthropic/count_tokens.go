package anthropic

import (
	"net/url"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/pkg/model"
)

const countTokensPath = "/v1/messages/count_tokens"

// CountTokensEndpoint asks the upstream of a cloud-proxy model in passthrough
// mode how many input tokens a Messages request has. LocalAI does not count
// for other models: a client then falls back to its own estimate.
// @Summary Count the input tokens of a Messages request (cloud-proxy models in passthrough mode).
// @Tags inference
// @Param request body schema.AnthropicRequest true "query params"
// @Success 200 {object} schema.AnthropicCountTokensResponse "Response"
// @Router /v1/messages/count_tokens [post]
func CountTokensEndpoint(ml *model.ModelLoader, appConfig *config.ApplicationConfig) echo.HandlerFunc {
	return func(c echo.Context) error {
		input, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST).(*schema.AnthropicRequest)
		if !ok || input.Model == "" {
			return sendAnthropicError(c, 400, "invalid_request_error", "model is required")
		}
		cfg, ok := c.Get(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG).(*config.ModelConfig)
		if !ok || cfg == nil {
			return sendAnthropicError(c, 400, "invalid_request_error", "model configuration not found")
		}
		if !cfg.IsCloudProxyBackendPassthrough() || !isMessagesURL(cfg.Proxy.UpstreamURL) {
			return sendAnthropicError(c, 404, "not_found_error", "token counting is not available for this model")
		}
		if cfg.DropsClientTools() {
			input.Tools = nil
			input.ToolChoice = nil
		}
		return forwardCloudProxyAnthropicViaBackend(c, cfg, countTokensPath, input, ml, appConfig)
	}
}

// isMessagesURL reports whether an upstream URL is a Messages endpoint. Any
// other endpoint would take the count for a request of its own.
func isMessagesURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/v1/messages")
}
