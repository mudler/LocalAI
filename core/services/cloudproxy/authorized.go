// SPDX-License-Identifier: MIT

package cloudproxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/cloudproxy/modelauth"
	"github.com/mudler/LocalAI/pkg/model"
)

const authorizationKey = "localai.cloudModelAuthorization"

var errAuthorizationRejected = errors.New("OpenAI authorization rejected")

func WithAuthorization(service *modelauth.Service) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set(authorizationKey, service)
			return next(c)
		}
	}
}

func Authorization(c echo.Context) *modelauth.Service {
	service, _ := c.Get(authorizationKey).(*modelauth.Service)
	return service
}

func NeedsAuthorization(c echo.Context, name string) error {
	c.Response().Header().Set(model.CloudAuthorizationHeader, name)
	return c.JSON(http.StatusPreconditionRequired, map[string]any{"error": map[string]string{"code": "cloud_authorization", "message": "The model administrator must connect OpenAI on the Authorization tab."}})
}

// AuthorizedChat supplies a request-scoped token. Only the frontend has
// access to the refresh token and the administrator's registration.
func AuthorizedChat(c echo.Context, cfg *config.ModelConfig, body []byte, loader *model.ModelLoader, appConfig *config.ApplicationConfig) error {
	err := authorizedForward(c.Request().Context(), Authorization(c), cfg, body, loader, appConfig, "/v1/chat/completions", relayHTTP(c, streaming(body)))
	if errors.Is(err, modelauth.ErrConnect) {
		return NeedsAuthorization(c, cfg.Name)
	}
	return err
}

// AuthorizedResponses returns the native event stream to the Responses
// handler, which owns the local response ID, history and client transport.
func AuthorizedResponses(ctx context.Context, service *modelauth.Service, cfg *config.ModelConfig, body []byte, loader *model.ModelLoader, appConfig *config.ApplicationConfig, consume func(io.Reader) error) error {
	return authorizedForward(ctx, service, cfg, body, loader, appConfig, "/v1/responses", func(status int, _ string, r io.Reader) error {
		switch status {
		case http.StatusOK:
			return consume(r)
		case http.StatusBadRequest:
			return echo.NewHTTPError(status, "Unsupported ChatGPT Responses input or tools")
		case http.StatusTooManyRequests:
			return echo.NewHTTPError(status, "ChatGPT usage limit reached")
		default:
			return echo.NewHTTPError(http.StatusBadGateway, "OpenAI refused the inference request")
		}
	})
}

func authorizedForward(ctx context.Context, service *modelauth.Service, cfg *config.ModelConfig, body []byte, loader *model.ModelLoader, appConfig *config.ApplicationConfig, path string, relay forwardRelay) error {
	if service == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "Cloud authorization unavailable")
	}
	if cfg.Proxy.OAuth != config.ProxyProviderOpenAI || cfg.Backend != model.CloudProxyBackend {
		return echo.ErrBadRequest
	}
	if _, err := cfg.Proxy.ResolveAPIKey(nil); err != nil {
		return echo.ErrBadRequest
	}
	if secs := cfg.Proxy.RequestTimeoutSeconds; secs > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(secs)*time.Second)
		defer cancel()
	}
	token, err := service.Token(ctx, cfg.Name)
	if errors.Is(err, modelauth.ErrConnect) {
		return modelauth.ErrConnect
	}
	if err != nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "Could not read or renew the OpenAI authorization")
	}
	if token == "" {
		return modelauth.ErrConnect
	}
	err = forwardViaBackend(ctx, cfg, body, loader, appConfig, token, path, relay)
	if errors.Is(err, errAuthorizationRejected) {
		service.Reject(ctx, cfg.Name, token)
		return modelauth.ErrConnect
	}
	return err
}
