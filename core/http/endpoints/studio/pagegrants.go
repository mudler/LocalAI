// SPDX-License-Identifier: MIT
package studio

import (
	"net/http"

	"github.com/labstack/echo/v4"

	addonsendpoint "github.com/mudler/LocalAI/core/http/endpoints/addons"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/studio/pages"
)

// The routes of the author grants of a page. A page declares what it wants to
// call in the grants block of its page.json; the author publishes a grant in
// author mode here, for the version of the page they looked at, and takes it
// back at any time. Publishing is the author's decision alone, like sharing:
// the routes accept only the person's own browser session (a same-origin
// fetch, X-LocalAI-Confirm equal to the page name, no API key and no tool,
// agent or MCP marker). No MCP tool maps to them. The assistant can only
// propose the same change as a card of kind page_grant.

func grantJSON(g pages.Grant) schema.PageGrant {
	out := schema.PageGrant{Kind: g.Kind, ID: g.ID, Mode: g.Mode}
	if g.Limits != nil {
		out.Limits = &schema.PageGrantLimits{RatePerMinute: g.Limits.RatePerMinute, DailyTokens: g.Limits.DailyTokens}
	}
	return out
}

// pageGrantCall checks what every call of these routes needs: the author's
// own browser session first, then the pages feature and the files. On failure
// it has written the response and returns false.
func (h *Handlers) pageGrantCall(c echo.Context) (fileCall, bool) {
	if !addonsendpoint.HumanSession(c, c.Param("name")) {
		_ = fail(c, http.StatusForbidden, "not_human_surface", "This action requires your own browser session")
		return fileCall{}, false
	}
	return h.pagesOn(c)
}

func (h *Handlers) pageGrantsJSON(c echo.Context, fc fileCall) error {
	st, err := h.svc.PageGrants().State(c.Request().Context(), fc.p, c.Param("name"))
	if err != nil {
		return failPage(c, err)
	}
	out := schema.PageGrantsResponse{Hash: st.Hash, Declared: make([]schema.PageGrant, 0, len(st.Declared)),
		Published: make([]schema.PagePublishedGrant, 0, len(st.Published))}
	for _, g := range st.Declared {
		out.Declared = append(out.Declared, grantJSON(g))
	}
	for _, p := range st.Published {
		out.Published = append(out.Published, schema.PagePublishedGrant{Kind: p.Kind, ID: p.ID, Stale: p.Stale, ConfirmedAt: p.ConfirmedAt,
			Limits: schema.PageGrantLimits{RatePerMinute: p.Limits.RatePerMinute, DailyTokens: p.Limits.DailyTokens}})
	}
	return c.JSON(http.StatusOK, out)
}

// ListPageGrants lists what a page declares and what you published for it.
// @Summary List the grants a page of your home declares and the ones you published (owner, UI only).
// @Description declared is the grants block of the page's page.json: what the page asks to call (a model, a saved agent or the chat), in mode viewer (the call runs as whoever views the page) or author (it runs as you). published is the author grants you confirmed, with the limits each viewer gets; stale is set on one that you confirmed for an earlier version of the page, which does not work until you publish it again. hash is the version of the page that a publish binds to. Accepted only from your own browser session (same-origin fetch, X-LocalAI-Confirm equal to the page name, no API key, no tool, agent or MCP marker). A page that is not yours and a page that does not exist get 404. No MCP tool maps to this route.
// @Tags pages
// @Param name path string true "page name"
// @Success 200 {object} schema.PageGrantsResponse "The declared and the published grants"
// @Failure 403 {object} schema.ErrorResponse "Not your own browser session, or the pages feature is off"
// @Failure 404 {object} schema.ErrorResponse "No such page"
// @Router /api/chats/pages/{name}/grants [get]
func (h *Handlers) ListPageGrants(c echo.Context) error {
	fc, ok := h.pageGrantCall(c)
	if !ok {
		return nil
	}
	return h.pageGrantsJSON(c, fc)
}

// PublishPageGrant publishes an author grant of a page of your home.
// @Summary Publish a model or an agent for a page of your home (owner, UI only).
// @Description Lets the viewers of the page call the model or saved agent as you, within the limits, for the version of the page that runs now. The page must declare the same grant with mode author in its page.json (409 otherwise). limits default to the ones the page declares; rate_per_minute is 1 to 600 and daily_tokens 1 to 10000000, for each viewer. When hash is sent and the page is another version, the answer is 409 and nothing is published. Any change to the page's code needs a new publish. For an agent, all viewers share one agent and its context. It has the same effect as confirming a page_grant card. Accepted only from your own browser session (same-origin fetch, X-LocalAI-Confirm equal to the page name, no API key, no tool, agent or MCP marker). Safe to repeat. No MCP tool maps to this route: only you can grant author access.
// @Tags pages
// @Param name path string true "page name"
// @Param request body schema.PagePublishGrantRequest true "The model or agent, and the limits"
// @Success 200 {object} schema.PageGrantsResponse "The grants after the change"
// @Failure 400 {object} schema.ErrorResponse "A grant that is not valid"
// @Failure 403 {object} schema.ErrorResponse "Not your own browser session, or the pages feature is off"
// @Failure 404 {object} schema.ErrorResponse "No such page"
// @Failure 409 {object} schema.ErrorResponse "The page does not declare this grant in author mode, or it changed since you looked at it"
// @Router /api/chats/pages/{name}/grants/published [put]
func (h *Handlers) PublishPageGrant(c echo.Context) error {
	fc, ok := h.pageGrantCall(c)
	if !ok {
		return nil
	}
	req, ok := bind[schema.PagePublishGrantRequest](c, msgNotJSON)
	if !ok {
		return nil
	}
	var limits *pages.GrantLimits
	if req.Limits != nil {
		limits = &pages.GrantLimits{RatePerMinute: req.Limits.RatePerMinute, DailyTokens: req.Limits.DailyTokens}
	}
	if _, err := h.svc.PageGrants().Publish(c.Request().Context(), fc.p, c.Param("name"), req.Kind, req.ID, limits, req.Hash); err != nil {
		return failPage(c, err)
	}
	return h.pageGrantsJSON(c, fc)
}

// RevokePageGrant takes a published grant of a page back.
// @Summary Take back a model or an agent that you published for a page (owner, UI only).
// @Description Removes the published grant. It holds from the next call of the page on every frontend: a page that is open stops at that call with the error not_published. Calls that already streamed are not cut. Accepted only from your own browser session (same-origin fetch, X-LocalAI-Confirm equal to the page name, no API key, no tool, agent or MCP marker). Safe to repeat. Only a model or an agent is ever published (a chat runs as the viewer), so the id is required. No MCP tool maps to this route.
// @Tags pages
// @Param name path string true "page name"
// @Param kind path string true "model or agent"
// @Param id path string true "model or agent id"
// @Success 200 {object} schema.PageGrantsResponse "The grants after the change"
// @Failure 403 {object} schema.ErrorResponse "Not your own browser session, or the pages feature is off"
// @Failure 404 {object} schema.ErrorResponse "No such page"
// @Router /api/chats/pages/{name}/grants/published/{kind}/{id} [delete]
func (h *Handlers) RevokePageGrant(c echo.Context) error {
	fc, ok := h.pageGrantCall(c)
	if !ok {
		return nil
	}
	if err := h.svc.PageGrants().Revoke(c.Request().Context(), fc.p, c.Param("name"), c.Param("kind"), c.Param("id")); err != nil {
		return failPage(c, err)
	}
	return h.pageGrantsJSON(c, fc)
}
