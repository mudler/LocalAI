package studio

import (
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/studio/datareach"
)

// GetReach says where the data of a chat can go.
// @Summary Read where the data of a chat can go.
// @Description The level of the chat (local, tools or remote) and the facts behind it. local: every model a turn can reach (the chat's model, the target of its alias, its failover targets, router candidates and pipeline stages) runs on a backend of this instance or its cluster, and nothing on in the chat is known to send data outside. tools: the model is local, but tools that are on (web search, add-ons, MCP servers and connectors, commands with network, helper models on a proxy) can send data to other services, or it is not known that they cannot. remote: a model of the chain is served through a proxy backend (cloud-proxy, localai-proxy), runs on an external gRPC backend at a network address, or has no configuration. Remote wins over tools, and nothing unknown is local. It costs what GET /api/chats/{id}/tools and GET /api/chats/{id}/egress cost together; read it again when the chat's model or tools change.
// @Tags chats
// @Param id path string true "conversation id"
// @Success 200 {object} schema.ChatsReach "The level and its reasons"
// @Failure 404 {object} schema.ErrorResponse "No such conversation, or it is another user's"
// @Router /api/chats/{id}/reach [get]
func (h *Handlers) GetReach(c echo.Context) error {
	r, err := h.svc.Reach(c.Request().Context(), userID(c), c.Param("id"))
	if err != nil {
		return failFor(c, err)
	}
	return c.JSON(http.StatusOK, reachOut(r))
}

// DraftReach says where the data of a new chat would go.
// @Summary Read where the data of a new chat would go.
// @Description What GET /api/chats/{id}/reach returns, for a chat that does not exist yet, as GET /api/chats/draft/addons takes it: the model, the saved agent and the switches the composer made so far.
// @Tags chats
// @Param model query string false "the model of the new chat"
// @Param agent_id query string false "a saved agent of yours"
// @Param addons_off query string false "comma-separated add-on IDs the draft switched off"
// @Param builtins_off query string false "comma-separated built-in groups the draft switched off"
// @Param builtins_on query string false "comma-separated opt-in built-in groups the draft switched on"
// @Param mcp_off query string false "comma-separated MCP switches the draft turned off"
// @Param connections query string false "comma-separated addon:binding pairs the draft enabled"
// @Success 200 {object} schema.ChatsReach "The level and its reasons"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid"
// @Failure 403 {object} schema.ErrorResponse "Refused"
// @Failure 404 {object} schema.ErrorResponse "No such agent"
// @Router /api/chats/draft/reach [get]
func (h *Handlers) DraftReach(c echo.Context) error {
	model, agentID, ok := h.draftQuery(c)
	if !ok {
		return nil
	}
	r, err := h.svc.DraftReach(c.Request().Context(), userID(c), model, agentID, draftSwitches(c))
	if err != nil {
		return failFor(c, err)
	}
	return c.JSON(http.StatusOK, reachOut(r))
}

func reachOut(r datareach.Result) schema.ChatsReach {
	out := schema.ChatsReach{Level: string(r.Level), Reasons: make([]schema.ChatsReachReason, 0, len(r.Reasons))}
	for _, x := range r.Reasons {
		out.Reasons = append(out.Reasons, schema.ChatsReachReason{Code: x.Code, Level: string(x.Level), Subject: x.Subject, Title: x.Title,
			Detail: x.Detail, Via: x.Via, Group: x.Group, Upstream: x.Upstream, Count: x.Count, Unknown: x.Unknown, Change: x.Change})
	}
	return out
}
