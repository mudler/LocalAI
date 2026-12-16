package studio

import (
	"net/http"
	"strconv"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/http/auth"
	addonsendpoint "github.com/mudler/LocalAI/core/http/endpoints/addons"
	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/handover"
)

// SubAgents lists the sub-agent runs of a chat.
// @Summary List the sub-agents of a chat.
// @Description Each sub-agent run is its own conversation. This lists the runs of one chat with their state, from the shared store, so runs started on any frontend show. A chat runs at most background_limit in the background at once. Live starts and ends arrive as sub_agent_started and sub_agent_done events.
// @Tags chats
// @Param id path string true "conversation id"
// @Success 200 {object} schema.ChatsSubAgentList "The sub-agent runs"
// @Router /api/chats/{id}/agents [get]
func (h *Handlers) SubAgents(c echo.Context) error {
	runs, err := h.svc.SubAgents(c.Request().Context(), userID(c), c.Param("id"))
	if err != nil {
		return failFor(c, err)
	}
	out := schema.ChatsSubAgentList{SubAgents: make([]schema.ChatsSubAgent, 0, len(runs)), BackgroundLimit: h.svc.SubAgentLimit()}
	for _, r := range runs {
		if r.Turn.Running {
			out.Running++
		}
		agent := schema.ChatsSubAgent{ID: r.Chat.ID, Title: r.Chat.Title, Created: r.Chat.Created,
			Updated: r.Chat.Updated, Running: r.Turn.Running, LastTurn: string(r.Turn.Last)}
		if r.Loop != nil {
			j := loopJSON(*r.Loop)
			agent.Loop = &j
		}
		if r.Handover != nil {
			agent.Handover = handoverJSON(*r.Handover)
		}
		out.SubAgents = append(out.SubAgents, agent)
	}
	return c.JSON(http.StatusOK, out)
}

// SubAgentMessages reads the transcript of a sub-agent run.
// @Summary Read a sub-agent's transcript.
// @Tags chats
// @Param id path string true "conversation id of the parent"
// @Param agent_id path string true "sub-agent run id"
// @Param after query int false "only lines after this sequence number"
// @Param limit query int false "most lines to return (default 200, at most 1000)"
// @Success 200 {object} schema.ChatsMessageList "Transcript lines in order"
// @Router /api/chats/{id}/agents/{agent_id}/messages [get]
func (h *Handlers) SubAgentMessages(c echo.Context) error {
	after, _ := strconv.ParseInt(c.QueryParam("after"), 10, 64)
	entries, err := h.svc.SubAgentMessages(c.Request().Context(), userID(c), c.Param("id"), c.Param("agent_id"), after, intParam(c, "limit", defaultMessages, maxMessages))
	if err != nil {
		return failFor(c, err)
	}
	return c.JSON(http.StatusOK, messageList(h.svc.Principal(userID(c)), entries))
}

// StopSubAgent stops a sub-agent run.
// @Summary Stop a sub-agent.
// @Description Ends the run's turn, wherever it runs. The parent goes on and sees a failed sub-agent.
// @Tags chats
// @Param id path string true "conversation id of the parent"
// @Param agent_id path string true "sub-agent run id"
// @Success 200 {object} map[string]bool "stopped"
// @Router /api/chats/{id}/agents/{agent_id}/stop [post]
func (h *Handlers) StopSubAgent(c echo.Context) error {
	if err := h.svc.StopSubAgent(c.Request().Context(), userID(c), c.Param("id"), c.Param("agent_id")); err != nil {
		return failFor(c, err)
	}
	return c.JSON(http.StatusOK, map[string]bool{"stopped": true})
}

// handoverJSON is a job as the API gives it: what waits for the person, without
// the held change or its digest.
func handoverJSON(j handover.Job) *schema.ChatsHandover {
	out := &schema.ChatsHandover{Code: j.Code, State: string(j.State), Requests: []schema.ChatsHandoverRequest{}}
	if j.State.Final() {
		return out
	}
	for _, r := range j.Requests {
		if r.Pending() {
			out.Requests = append(out.Requests, schema.ChatsHandoverRequest{Code: r.Code, Kind: r.Kind,
				Text: studiosvc.RequestText(r), Connection: r.Connection, Status: r.Status, Expires: r.Expires})
		}
	}
	return out
}

// AnswerSubAgent answers a question of a sub-agent's job.
// @Summary Answer a question of a sub-agent.
// @Description A saved agent that the server runs for a chat can ask the person a question (the handover of its sub-agent run, kind question). This answers it; the agent gets the answer as its next message.
// @Tags chats
// @Param id path string true "conversation id of the parent"
// @Param agent_id path string true "sub-agent run id"
// @Param request body schema.ChatsSubAgentAnswer true "the code of the request and the answer"
// @Success 200 {object} map[string]bool "answered"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid"
// @Failure 404 {object} schema.ErrorResponse "No such job in this conversation, or it is another user's"
// @Failure 409 {object} schema.ErrorResponse "The request is closed"
// @Router /api/chats/{id}/agents/{agent_id}/answer [post]
func (h *Handlers) AnswerSubAgent(c echo.Context) error {
	req, ok := bind[schema.ChatsSubAgentAnswer](c, msgNotJSON)
	if !ok {
		return nil
	}
	if err := h.svc.AnswerSubAgent(c.Request().Context(), userID(c), c.Param("id"), c.Param("agent_id"), req.Request, req.Text); err != nil {
		return failFor(c, err)
	}
	return c.JSON(http.StatusOK, map[string]bool{"answered": true})
}

// ApproveSubAgent approves or denies a change that a sub-agent's job asks to make.
// @Summary Approve or deny a change of a sub-agent.
// @Description Decides one held add-on write of a saved agent that the server runs for a chat (a request of kind approval or web). approve true runs it once, false cancels it; the agent gets the outcome as its next message. You decide as the owner, as on the Add-ons page. Accepted only from your own browser session (same-origin fetch, X-LocalAI-Confirm equal to the request code, no API key, no tool, agent or MCP marker), so no model can approve. No MCP tool maps to this route.
// @Tags chats
// @Param id path string true "conversation id of the parent"
// @Param agent_id path string true "sub-agent run id"
// @Param request body schema.ChatsSubAgentApproval true "the code of the request and the decision"
// @Success 200 {object} map[string]bool "decided"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid"
// @Failure 403 {object} schema.ErrorResponse "Not your own browser session"
// @Failure 404 {object} schema.ErrorResponse "No such job in this conversation, or it is another user's"
// @Failure 409 {object} schema.ErrorResponse "The request is closed, or the change differs from the one that was asked"
// @Failure 502 {object} schema.ErrorResponse "The change was not applied, or its outcome is not known"
// @Failure 503 {object} schema.ErrorResponse "The change could not be checked; the request is still open"
// @Router /api/chats/{id}/agents/{agent_id}/approve [post]
func (h *Handlers) ApproveSubAgent(c echo.Context) error {
	mode := h.oauth.Mode
	if mode == "" {
		mode = auth.AddonModeNamedUser
	}
	confirm := c.Request().Header.Get(addonsendpoint.ConfirmHeader)
	refuse := func() error {
		return fail(c, http.StatusForbidden, "not_human_surface", "This action requires your own browser session")
	}
	// The session is checked before the body: a key or a tool learns nothing.
	if !addonsendpoint.OwnerSession(c, mode, confirm) {
		return refuse()
	}
	req, ok := bind[schema.ChatsSubAgentApproval](c, msgNotJSON)
	if !ok {
		return nil
	}
	if req.Approve == nil {
		return fail(c, http.StatusBadRequest, typeInvalid, "approve must be true or false")
	}
	if confirm != req.Request {
		return refuse()
	}
	person, err := auth.AddonActorForMode(c, mode)
	if err != nil {
		return refuse()
	}
	ctx := studiosvc.WithPersonConfirm(c.Request().Context(), person)
	if err := h.svc.ApproveSubAgent(ctx, userID(c), c.Param("id"), c.Param("agent_id"), req.Request, *req.Approve); err != nil {
		return failFor(c, err)
	}
	return c.JSON(http.StatusOK, map[string]bool{"decided": true})
}
