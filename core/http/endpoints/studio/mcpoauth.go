// SPDX-License-Identifier: MIT
package studio

import (
	"errors"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
)

const (
	MCPClientPath   = "/.well-known/localai-mcp-client.json"
	MCPCallbackPath = "/api/chats/mcp-connectors/oauth/callback"
)

func mcpOAuthURLs(c echo.Context) (callback, document string) {
	callback, ok := callbackURI(c, MCPCallbackPath)
	if !ok {
		return "", ""
	}
	return callback, strings.TrimSuffix(callback, MCPCallbackPath) + MCPClientPath
}

// MCPClientDocument supplies public registration metadata only.
// @Summary OAuth client metadata for remote MCP providers
// @Tags chats
// @Success 200 {object} object
// @Router /.well-known/localai-mcp-client.json [get]
func MCPClientDocument(c echo.Context) error {
	callback, document := mcpOAuthURLs(c)
	if !strings.HasPrefix(document, "https://") {
		return c.NoContent(http.StatusNotFound)
	}
	return c.JSON(http.StatusOK, struct {
		ClientID string `json:"client_id"`
		oauthex.ClientRegistrationMetadata
	}{document, mcpconns.ClientMetadata(callback)})
}

// StartMCPOAuth starts a browser login for the connector owner.
// @Summary Start OAuth for a personal MCP connector
// @Tags chats
// @Param id path string true "Connector ID"
// @Success 200 {object} schema.ChatsConnectorOAuthStarted
// @Router /api/chats/mcp-connectors/{id}/oauth/start [post]
func (h *Handlers) StartMCPOAuth(c echo.Context) error {
	host, ok := h.mcpHost(c)
	if !ok {
		return nil
	}
	callback, document := mcpOAuthURLs(c)
	if callback == "" {
		return fail(c, http.StatusConflict, "base_url_required", "set LOCALAI_BASE_URL to the public HTTPS address")
	}
	start, err := host.StartOAuth(c.Request().Context(), userID(c), c.Param("id"), callback, document)
	if err != nil {
		return failMCP(c, err)
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	setNonceCookie(c, studiosvc.LoginCookieSuffix(start.State), start.Nonce)
	return c.JSON(http.StatusOK, schema.ChatsConnectorOAuthStarted{AuthorizeURL: start.URL, Expires: start.Expires})
}

// MCPOAuthCallback returns the browser to the saved connector.
// @Summary Complete an MCP OAuth login
// @Tags chats
// @Param state query string true "Single-use state"
// @Param code query string false "Authorization code"
// @Param iss query string false "Authorization server issuer"
// @Param error query string false "Provider error"
// @Success 303 "Back to MCP servers"
// @Router /api/chats/mcp-connectors/oauth/callback [get]
func (h *Handlers) MCPOAuthCallback(c echo.Context) error {
	c.Response().Header().Set("Cache-Control", "no-store")
	c.Response().Header().Set("Referrer-Policy", "no-referrer")
	target := "/app/mcp-connectors"
	outcome := studiosvc.LoginInvalidState
	suffix := studiosvc.LoginCookieSuffix(c.QueryParam("state"))
	cookie, err := c.Cookie(oauthNonceCookie + suffix)
	callback, _ := mcpOAuthURLs(c)
	if host := h.svc.MCPConnectors(); host != nil && err == nil && callback != "" {
		setNonceCookie(c, suffix, "")
		id, err := host.CompleteOAuth(c.Request().Context(), userID(c), cookie.Value, callback, c.QueryParams())
		if id != "" {
			target += "?detail=" + id
		}
		switch {
		case err == nil:
			outcome = studiosvc.LoginOK
		case errors.Is(err, mcpconns.ErrDenied):
			outcome = studiosvc.LoginDenied
		case !errors.Is(err, mcpconns.ErrLoginState):
			outcome = studiosvc.LoginExchangeFailed
		}
	}
	return c.Redirect(http.StatusSeeOther, oauthReturnURL(c, target, outcome))
}

// DisconnectMCPOAuth drops local credentials before requesting revocation.
// @Summary Disconnect an MCP OAuth login
// @Tags chats
// @Param id path string true "Connector ID"
// @Success 200 {object} schema.ChatsConnectorOAuthDisconnected
// @Router /api/chats/mcp-connectors/{id}/oauth/disconnect [post]
func (h *Handlers) DisconnectMCPOAuth(c echo.Context) error {
	host, ok := h.mcpHost(c)
	if !ok {
		return nil
	}
	revoked, err := host.DisconnectOAuth(c.Request().Context(), userID(c), c.Param("id"))
	if err != nil {
		return failMCP(c, err)
	}
	return c.JSON(http.StatusOK, schema.ChatsConnectorOAuthDisconnected{Revoked: revoked})
}
