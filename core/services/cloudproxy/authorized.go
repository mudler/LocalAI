// SPDX-License-Identifier: MIT

package cloudproxy

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/cloudproxy/modelauth"
	"github.com/mudler/LocalAI/pkg/httpclient"
	"github.com/mudler/LocalAI/pkg/model"
)

const authorizationKey = "localai.cloudModelAuthorization"

func WithAuthorization(service *modelauth.Service) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(authorizationKey, service)
			return next(c)
		}
	}
}

func needsAuthorization(c echo.Context, name string) error {
	c.Response().Header().Set(model.CloudAuthorizationHeader, name)
	return c.JSON(http.StatusPreconditionRequired, map[string]any{"error": map[string]string{"code": "cloud_authorization", "message": "The model administrator must connect OpenAI on the Authorization tab."}})
}

var responsesClient = httpclient.New(httpclient.WithExternalOnly())

// The frontend terminates this login. Never copy a token, the incoming
// Authorization header or user-controlled headers into a model load or trace.
func AuthorizedChat(c echo.Context, cfg *config.ModelConfig, in *schema.OpenAIRequest) error {
	service, _ := c.Get(authorizationKey).(*modelauth.Service)
	if service == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "Cloud authorization unavailable")
	}
	if cfg.Proxy.OAuth != config.ProxyProviderOpenAI || !cfg.IsCloudProxyBackendPassthrough() {
		return echo.ErrBadRequest
	}
	if _, err := cfg.Proxy.ResolveAPIKey(nil); err != nil {
		return echo.ErrBadRequest
	}
	ctx := c.Request().Context()
	if secs := cfg.Proxy.RequestTimeoutSeconds; secs > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(secs)*time.Second)
		defer cancel()
	}
	token, err := service.Token(ctx, cfg.Name)
	if errors.Is(err, modelauth.ErrConnect) {
		return needsAuthorization(c, cfg.Name)
	}
	if err != nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "Could not read or renew the OpenAI authorization")
	}
	body, err := responsesBody(in, cfg.Proxy.UpstreamModel)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "Unsupported ChatGPT request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, config.OpenAIResponsesURL, bytes.NewReader(body))
	if err != nil {
		return echo.ErrInternalServerError
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := responsesClient.Do(req)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadGateway, "OpenAI request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUnauthorized {
		service.Reject(ctx, cfg.Name, token)
		return needsAuthorization(c, cfg.Name)
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusTooManyRequests {
			return echo.NewHTTPError(resp.StatusCode, "ChatGPT usage limit reached")
		}
		return echo.NewHTTPError(http.StatusBadGateway, "OpenAI refused the inference request")
	}
	if err := writeChatResponse(c, in, resp); err != nil {
		return echo.NewHTTPError(http.StatusBadGateway, "OpenAI response interrupted")
	}
	return nil
}
