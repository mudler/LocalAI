package studio

import (
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
)

func (h *Handlers) mcpHost(c echo.Context) (*mcpconns.Service, bool) {
	return feature(c, h.svc.MCPConnectors(), func(c echo.Context) error {
		return fail(c, http.StatusConflict, "mcp_connectors_off", "MCP connectors are not available")
	})
}

var mcpRules = []errRule{
	fixed(http.StatusNotFound, typeNotFound, "connector not found", mcpconns.ErrNotFound),
	verbatim(http.StatusForbidden, typeAuthz, mcpconns.ErrForbidden.Error()+": ", mcpconns.ErrForbidden),
	verbatim(http.StatusBadRequest, typeInvalid, mcpconns.ErrInvalid.Error()+": ", mcpconns.ErrInvalid),
}

func failMCP(c echo.Context, err error) error { return mapErr(c, err, mcpRules, failFor) }

func mcpOut(m mcpconns.Connector) schema.ChatsMCPConnector {
	args := m.Args
	if args == nil {
		args = []string{}
	}
	out := schema.ChatsMCPConnector{ID: m.ID, Name: m.Name, Transport: m.Transport, URL: m.URL, Command: m.Command, Args: args,
		HasToken: m.HasToken, HasHeaders: m.HasHeaders, HasEnv: m.HasEnv, Enabled: m.Enabled, AgentsOnly: m.AgentsOnly,
		Created: m.Created, Updated: m.Updated,
		PluginInstall: m.PluginInstallID, PluginServer: m.PluginServer}
	if status := m.OAuthStatus; status != nil {
		out.LoopbackCallback = status.LoopbackCallback
		out.ClientID = status.ClientID
		out.RequestedScopes = status.Requested
		out.OAuth = &schema.ChatsConnectorOAuth{State: status.State, Reason: status.Reason, Scopes: status.Scopes, ExpiresAt: status.Expires}
	}
	return out
}

func mcpIn(r schema.ChatsMCPConnectorWrite) mcpconns.Input {
	return mcpconns.Input{OAuth: r.OAuth, LoopbackCallback: r.LoopbackCallback, ClientID: r.ClientID, Scopes: r.RequestedScopes, Name: r.Name, Transport: r.Transport, URL: r.URL, Command: r.Command, Args: r.Args,
		Token: r.Token, Headers: r.Headers, Env: r.Env, Enabled: r.Enabled, AgentsOnly: r.AgentsOnly}
}

// ListMCPConnectors lists your MCP connectors.
// @Summary List your MCP connectors.
// @Description An MCP connector is an MCP server that you defined. Your chats use the enabled ones next to the MCP servers of the model, and a saved agent can name one as connector:<id>. A connector with agents_only is used only by the saved agents that name it, never by a chat without an agent. Tokens, headers and the environment of a local command are never returned. Needs the MCP feature.
// @Tags chats
// @Success 200 {object} schema.ChatsMCPConnectorList "Your connectors, sorted by name"
// @Router /api/chats/mcp-connectors [get]
func (h *Handlers) ListMCPConnectors(c echo.Context) error {
	host, ok := h.mcpHost(c)
	if !ok {
		return nil
	}
	list, err := host.List(c.Request().Context(), userID(c))
	if err != nil {
		return failMCP(c, err)
	}
	out := schema.ChatsMCPConnectorList{Connectors: make([]schema.ChatsMCPConnector, 0, len(list))}
	for _, m := range list {
		out.Connectors = append(out.Connectors, mcpOut(m))
	}
	return c.JSON(http.StatusOK, out)
}

// CreateMCPConnector creates an MCP connector.
// @Summary Create an MCP connector.
// @Description transport is http (a remote server, streamable HTTP with a fall back to SSE) or stdio (a command run on the host, administrators only and refused in distributed mode). The address of an http connector must be http or https; an address on a private network is refused unless an administrator allows it (the mcp_connectors_allow_private setting), and the check is made again when the connection is opened. token, headers and env are sealed at rest and never returned. agents_only keeps the connector out of chats without an agent; a saved agent that names it still uses it. At most 20 connectors; names are unique per user. Set oauth to true for browser sign-in on HTTPS servers. Optionally supply a public client_id and space-separated requested_scopes. Set loopback_callback for manual OAuth completion in the same browser. OAuth connectors start disabled.
// @Tags chats
// @Param request body schema.ChatsMCPConnectorWrite true "the connector"
// @Success 201 {object} schema.ChatsMCPConnector "The connector"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid"
// @Router /api/chats/mcp-connectors [post]
func (h *Handlers) CreateMCPConnector(c echo.Context) error {
	host, ok := h.mcpHost(c)
	if !ok {
		return nil
	}
	var req schema.ChatsMCPConnectorWrite
	if err := c.Bind(&req); err != nil {
		return fail(c, http.StatusBadRequest, "invalid_request_error", "the body is not valid JSON")
	}
	m, err := host.Create(c.Request().Context(), userID(c), mcpIn(req))
	if err != nil {
		return failMCP(c, err)
	}
	return c.JSON(http.StatusCreated, mcpOut(m))
}

// GetMCPConnector reads an MCP connector.
// @Summary Read an MCP connector.
// @Tags chats
// @Param id path string true "the connector's id"
// @Success 200 {object} schema.ChatsMCPConnector "The connector"
// @Router /api/chats/mcp-connectors/{id} [get]
func (h *Handlers) GetMCPConnector(c echo.Context) error {
	host, ok := h.mcpHost(c)
	if !ok {
		return nil
	}
	m, err := host.Get(c.Request().Context(), userID(c), c.Param("id"))
	if err != nil {
		return failMCP(c, err)
	}
	return c.JSON(http.StatusOK, mcpOut(m))
}

// UpdateMCPConnector replaces an MCP connector.
// @Summary Replace an MCP connector.
// @Description The body replaces every field: enabled and agents_only are false when left out. token, headers and env keep the stored value when left out, and are cleared by an empty one. The open session of the connector is closed.
// @Tags chats
// @Param id path string true "the connector's id"
// @Param request body schema.ChatsMCPConnectorWrite true "the connector"
// @Success 200 {object} schema.ChatsMCPConnector "The connector"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid"
// @Router /api/chats/mcp-connectors/{id} [put]
func (h *Handlers) UpdateMCPConnector(c echo.Context) error {
	host, ok := h.mcpHost(c)
	if !ok {
		return nil
	}
	var req schema.ChatsMCPConnectorWrite
	if err := c.Bind(&req); err != nil {
		return fail(c, http.StatusBadRequest, "invalid_request_error", "the body is not valid JSON")
	}
	m, err := host.Update(c.Request().Context(), userID(c), c.Param("id"), mcpIn(req))
	if err != nil {
		return failMCP(c, err)
	}
	return c.JSON(http.StatusOK, mcpOut(m))
}

// DeleteMCPConnector deletes an MCP connector.
// @Summary Delete an MCP connector.
// @Description Its open session is closed. A saved agent that names it gets a note that it could not be used.
// @Tags chats
// @Param id path string true "the connector's id"
// @Success 204 "Deleted"
// @Router /api/chats/mcp-connectors/{id} [delete]
func (h *Handlers) DeleteMCPConnector(c echo.Context) error {
	host, ok := h.mcpHost(c)
	if !ok {
		return nil
	}
	if err := host.Delete(c.Request().Context(), userID(c), c.Param("id")); err != nil {
		return failMCP(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}

func (h *Handlers) setMCPEnabled(c echo.Context, on bool) error {
	host, ok := h.mcpHost(c)
	if !ok {
		return nil
	}
	m, err := host.SetEnabled(c.Request().Context(), userID(c), c.Param("id"), on)
	if err != nil {
		return failMCP(c, err)
	}
	return c.JSON(http.StatusOK, mcpOut(m))
}

// EnableMCPConnector switches an MCP connector on.
// @Summary Switch an MCP connector on.
// @Description The address is checked again; one on a private network is refused unless an administrator allows it.
// @Tags chats
// @Param id path string true "the connector's id"
// @Success 200 {object} schema.ChatsMCPConnector "The connector"
// @Router /api/chats/mcp-connectors/{id}/enable [post]
func (h *Handlers) EnableMCPConnector(c echo.Context) error { return h.setMCPEnabled(c, true) }

// DisableMCPConnector switches an MCP connector off.
// @Summary Switch an MCP connector off.
// @Tags chats
// @Param id path string true "the connector's id"
// @Success 200 {object} schema.ChatsMCPConnector "The connector"
// @Router /api/chats/mcp-connectors/{id}/disable [post]
func (h *Handlers) DisableMCPConnector(c echo.Context) error { return h.setMCPEnabled(c, false) }

// TestMCPConnector connects to an MCP connector and lists its tools.
// @Summary Test an MCP connector.
// @Description Connects with the stored definition, with the same address and credential checks as a chat, and lists the tools, with the description each one has in tool_details. It works for a connector that is switched off. A server that cannot be used is a 200 with ok false and the reason, which never holds a header value. When a local command fails, output holds the last text it wrote to its error stream, with secrets removed.
// @Tags chats
// @Param id path string true "the connector's id"
// @Param detect_oauth query bool false "Check for OAuth metadata when anonymous initialization returns 401 or 403"
// @Success 200 {object} schema.ChatsMCPConnectorTest "The tools, or the reason"
// @Router /api/chats/mcp-connectors/{id}/test [post]
func (h *Handlers) TestMCPConnector(c echo.Context) error {
	host, ok := h.mcpHost(c)
	if !ok {
		return nil
	}
	p, err := host.TestWithDiscovery(c.Request().Context(), userID(c), c.Param("id"), c.QueryParam("detect_oauth") == "true")
	if err != nil {
		return failMCP(c, err)
	}
	tools := p.Tools
	if tools == nil {
		tools = []string{}
	}
	details := make([]schema.ChatsMCPConnectorTool, 0, len(p.Details))
	for _, d := range p.Details {
		details = append(details, schema.ChatsMCPConnectorTool{Name: d.Name, Description: d.Description})
	}
	return c.JSON(http.StatusOK, schema.ChatsMCPConnectorTest{OAuthAvailable: p.OAuthAvailable, OK: p.Error == "", Tools: tools, ToolDetails: details, Error: p.Error, Output: p.Output})
}

func toolsPanel(c echo.Context, h *Handlers) error {
	p, err := h.svc.Tools(c.Request().Context(), userID(c), c.Param("id"))
	if err != nil {
		return failFor(c, err)
	}
	return writeToolsPanel(c, p)
}

func writeToolsPanel(c echo.Context, p studiosvc.ToolsPanel) error {
	out := schema.ChatsToolsPanel{Builtins: make([]schema.ChatsBuiltinGroup, 0, len(p.Builtins)), Addons: make([]schema.ChatsAddon, 0, len(p.Addons)), Servers: make([]schema.ChatsMCPServerSwitch, 0, len(p.Servers)),
		Connectors: make([]schema.ChatsMCPConnectorSwitch, 0, len(p.Connectors)), Off: p.Off}
	for _, g := range p.Builtins {
		out.Builtins = append(out.Builtins, schema.ChatsBuiltinGroup{Group: g.Group, Tools: g.Tools, Off: g.Off, OptIn: g.OptIn,
			Usable: g.Usable, Reason: g.Reason, Provider: g.Provider, Providers: g.Providers, Deferred: g.Deferred,
			Title: g.Title, Description: g.Description, WhenOff: g.WhenOff})
	}
	out.Memory = memoryStateOut(p.Memory)
	if tc := p.ToolCap; tc != nil {
		cut := &schema.ChatsToolCap{Limit: tc.Cap, Offered: tc.Offered, Total: tc.Offered + tc.Cut, Cut: tc.Cut, Addons: make([]schema.ChatsToolCapAddon, 0, len(tc.Addons))}
		for _, a := range tc.Addons {
			cut.Addons = append(cut.Addons, schema.ChatsToolCapAddon{ID: a.ID, Title: a.Title, Cut: a.Cut})
		}
		out.ToolCap = cut
	}
	for _, a := range p.Addons {
		out.Addons = append(out.Addons, addonOut(c, a))
	}
	for _, f := range p.Fallbacks {
		out.Fallbacks = append(out.Fallbacks, schema.ChatsToolFallback{Tool: f.Tool, Addon: f.AddonID, AddonTitle: f.Title, Builtin: f.Builtin})
	}
	for _, s := range p.Servers {
		out.Servers = append(out.Servers, schema.ChatsMCPServerSwitch{Name: s.Name, Off: s.Off, Usable: s.Usable, Reason: s.Reason})
	}
	for _, s := range p.Connectors {
		out.Connectors = append(out.Connectors, schema.ChatsMCPConnectorSwitch{ID: s.ID, Name: s.Name, Off: s.Off, Usable: s.Usable, Reason: s.Reason, PluginInstall: s.PluginInstall})
	}
	return c.JSON(http.StatusOK, out)
}

// ListChatTools lists what a chat can use besides its built-in tools.
// @Summary List the tools a chat can switch on and off.
// @Description The groups of built-in tools (shell, web, files, media, collections, subagents, triggers, memory, saved_agents and history; a group the server does not offer is absent, and shell is listed even when nothing can run commands, not usable with the reason), add-ons, the MCP servers of the chat's model and your MCP connectors, each with the chat's switch and whether it can be used now (with the reason when not). deferred is true on a group whose tools the chat loads on demand behind tool_search, tool_describe and tool_call (the localai_client and localai_admin groups, see the setting chats_tool_search). A chat with a saved agent lists only what the agent grants. memory says whether memory works in the chat and, when it does not, the level that turned it off (code, blocked_by) and where to turn it on (fix). fallbacks lists the built-in tools (bash, web_search, web_fetch) that an installed add-on replaces but that no add-on serves in this chat now, with the add-on and whether the built-in serves instead. tool_cap is present only when the server's limit on add-on tools (64 per chat) left tools out: it gives the limit, how many tools are offered, the total your add-ons declare, how many were cut and the add-ons that lost tools (id, title, cut). Switching add-ons off in one chat does not bring the cut tools back; stop or disable the add-ons you do not use.
// @Tags chats
// @Param id path string true "conversation id"
// @Success 200 {object} schema.ChatsToolsPanel "The tools and their switches"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid"
// @Failure 404 {object} schema.ErrorResponse "No such conversation, or it is another user's"
// @Router /api/chats/{id}/tools [get]
func (h *Handlers) ListChatTools(c echo.Context) error { return toolsPanel(c, h) }

// SetChatBuiltins sets the groups of built-in tools a chat has switched off,
// and the opt-in groups it has switched on.
// @Summary Switch groups of built-in tools on and off for a chat.
// @Description off replaces the earlier list of groups that are off. The groups are shell (bash, whether the Sandbox add-on or the built-in bash on this machine serves it), web (web_search and web_fetch), files (list_files, read_file, write_file, edit_file, move_file, delete_file, search_files and read_document), media (describe_image and transcribe_audio), collections (list_collections and search_collection), subagents (spawn_agent), triggers (propose_trigger, list_triggers, update_trigger and delete_trigger), memory (your notes: off makes the chat a private chat that neither reads nor saves memory) saved_agents and history (search_chats and read_chat), localai_client (the LocalAI client tools) and localai_admin (the LocalAI admin tools: opt-in, administrators only). A sub-agent follows the switches of its parent chat. An opt-in group (opt_in in the list, such as saved_agents: list_agents and the agent argument of spawn_agent) is off until on names it; on replaces the earlier list of opt-in groups that are on, and an opt-in group in off is ignored. Omit on to keep it. A switch never adds what the administrator has off or the user may not use. The next turn of the chat gets the tools that are on.
// @Tags chats
// @Param id path string true "conversation id"
// @Param request body schema.ChatsBuiltinSwitches true "the groups that are off"
// @Success 200 {object} schema.ChatsToolsPanel "The tools and their switches now in force"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid"
// @Failure 404 {object} schema.ErrorResponse "No such conversation, or it is another user's"
// @Router /api/chats/{id}/builtins [put]
func (h *Handlers) SetChatBuiltins(c echo.Context) error {
	var req schema.ChatsBuiltinSwitches
	if err := c.Bind(&req); err != nil {
		return fail(c, http.StatusBadRequest, "invalid_request_error", "off is required")
	}
	if err := h.svc.SetBuiltinsOff(c.Request().Context(), userID(c), c.Param("id"), req.Off); err != nil {
		return failFor(c, err)
	}
	if req.On != nil {
		if err := h.svc.SetBuiltinsOn(c.Request().Context(), userID(c), c.Param("id"), *req.On); err != nil {
			return failFor(c, err)
		}
	}
	return toolsPanel(c, h)
}

// SetChatMCP sets the MCP servers and connectors a chat has switched off.
// @Summary Switch MCP servers and connectors on and off for a chat.
// @Description The list replaces the earlier one: the name of a server of the model, or connector:<id>. A switch only takes away; a chat with a saved agent never gets more than the agent grants. The next turn of the chat gets the tools that are on.
// @Tags chats
// @Param id path string true "conversation id"
// @Param request body schema.ChatsMCPSwitches true "what is off"
// @Success 200 {object} schema.ChatsToolsPanel "The tools and their switches now in force"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid"
// @Failure 404 {object} schema.ErrorResponse "No such conversation, or it is another user's"
// @Router /api/chats/{id}/mcp [put]
func (h *Handlers) SetChatMCP(c echo.Context) error {
	var req schema.ChatsMCPSwitches
	if err := c.Bind(&req); err != nil {
		return fail(c, http.StatusBadRequest, "invalid_request_error", "off is required")
	}
	if err := h.svc.SetMcpOff(c.Request().Context(), userID(c), c.Param("id"), req.Off); err != nil {
		return failFor(c, err)
	}
	return toolsPanel(c, h)
}
