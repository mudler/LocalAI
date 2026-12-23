// SPDX-License-Identifier: MIT
package localai

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/cloudproxy/modelauth"
	"github.com/mudler/LocalAI/pkg/model"
)

type CloudAuthorizationRequest struct {
	Action string `json:"action"`
	modelauth.Callback
}
type CloudAuthorizationStatus struct {
	OAuth             string `json:"oauth,omitempty"`
	Connected         bool   `json:"connected"`
	URL               string `json:"url,omitempty"`
	RevocationPending bool   `json:"revocation_unconfirmed,omitempty"`
}

// CloudAuthorizationEndpoint manages the administrator's shared model connection.
// @Summary Read a cloud model's authorization status
// @Tags models
// @Param name path string true "Model name"
// @Success 200 {object} CloudAuthorizationStatus
// @Router /api/models/authorization/{name} [get]
func CloudAuthorizationEndpoint(cl *config.ModelConfigLoader, svc *modelauth.Service) echo.HandlerFunc {
	return func(c echo.Context) error {
		c.Response().Header().Set("Cache-Control", "no-store")
		name, err := url.PathUnescape(c.Param("name"))
		if err != nil {
			return echo.ErrBadRequest
		}
		cfg, ok := cl.GetModelConfig(name)
		if !ok || cfg.Backend != model.CloudProxyBackend {
			return echo.ErrNotFound
		}
		status := CloudAuthorizationStatus{OAuth: cfg.Proxy.OAuth}
		if cfg.Proxy.OAuth != config.ProxyProviderOpenAI {
			if c.Request().Method != http.MethodGet {
				return echo.ErrBadRequest
			}
			return c.JSON(http.StatusOK, status)
		}
		if _, err = cfg.Proxy.ResolveAPIKey(nil); err != nil {
			return echo.ErrBadRequest
		}
		if svc == nil {
			return echo.NewHTTPError(http.StatusServiceUnavailable, "Cloud authorization unavailable")
		}
		ctx := c.Request().Context()
		if c.Request().Method == http.MethodPost {
			if !strings.EqualFold(strings.TrimSpace(strings.SplitN(c.Request().Header.Get("Content-Type"), ";", 2)[0]), "application/json") {
				return echo.ErrUnsupportedMediaType
			}
			var in CloudAuthorizationRequest
			if err = json.NewDecoder(http.MaxBytesReader(c.Response(), c.Request().Body, 16<<10)).Decode(&in); err != nil {
				return echo.ErrBadRequest
			}
			owner := auth.GetStorageUserID(c)
			switch in.Action {
			case "start":
				status.URL, err = svc.Start(ctx, name, owner)
			case "complete":
				err = svc.Complete(ctx, name, owner, in.Callback)
			case "disconnect":
				var revoked bool
				revoked, err = svc.Disconnect(ctx, name)
				status.RevocationPending = !revoked
			default:
				return echo.ErrBadRequest
			}
			if err != nil {
				return echo.NewHTTPError(http.StatusConflict, "OpenAI authorization did not complete. Try again.")
			}
		}
		status.Connected, err = svc.Connected(ctx, name)
		if err != nil {
			return echo.ErrServiceUnavailable
		}
		return c.JSON(http.StatusOK, status)
	}
}

// UpdateCloudAuthorizationEndpoint starts, completes or disconnects an OpenAI login.
// @Summary Change the shared authorization for a cloud model
// @Tags models
// @Param name path string true "Model name"
// @Param body body CloudAuthorizationRequest true "start, complete or disconnect"
// @Success 200 {object} CloudAuthorizationStatus
// @Router /api/models/authorization/{name} [post]
func UpdateCloudAuthorizationEndpoint(cl *config.ModelConfigLoader, svc *modelauth.Service) echo.HandlerFunc {
	return CloudAuthorizationEndpoint(cl, svc)
}
