package studio

import (
	"net/http"
	"slices"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
)

// ListActRequests returns the action requests of a chat.
// @Summary List the action requests of a chat.
// @Description An action the agent's policy refused while you watch asks you in a card: an act_consent event carries the request id and the tool. The request holds a redacted summary of the arguments and their hash, never the content. A pending request that nobody waits on any more reads as expired. Another user's chat is 404.
// @Tags chats
// @Param id path string true "conversation id"
// @Success 200 {object} schema.ChatsActRequestList "The requests, oldest first"
// @Failure 404 {object} schema.ErrorResponse "No such conversation, or it is another user's"
// @Router /api/chats/{id}/act-requests [get]
func (h *Handlers) ListActRequests(c echo.Context) error {
	reqs, err := h.svc.ActRequests(c.Request().Context(), userID(c), c.Param("id"))
	if err != nil {
		return failFor(c, err)
	}
	out := schema.ChatsActRequestList{Requests: make([]schema.ChatsActRequest, 0, len(reqs))}
	for _, r := range reqs {
		out.Requests = append(out.Requests, schema.ChatsActRequest{
			ID: r.ID, Tool: r.Tool, ArgsHash: r.ArgsHash, Summary: r.Summary, Missing: r.Missing, Text: r.Text, Origin: r.Origin, State: r.State,
			Permanent: !slices.ContainsFunc(r.Missing, func(n string) bool { return !slices.Contains(builtins.ActGrants(), n) }),
			AskedAt:   r.AskedAt.Format(time.RFC3339), ExpiresAt: r.ExpiresAt.Format(time.RFC3339),
		})
	}
	return c.JSON(http.StatusOK, out)
}

// DecideActRequest answers an action request.
// @Summary Answer an action request of a chat.
// @Description once allows one call with this tool and these arguments, within ten minutes (the waiting call goes on at once); run allows the permission for this chat only, never on the agent; permanent saves it on the agent you own (it is audited like a settings change); deny refuses. The ceiling and a read only run are checked again now: a permission this account or server cannot grant is 400 act_above_ceiling and the request stays refused. The same answer again is 204; another answer is 409 already_answered. A request that expired with its turn may still be answered. Another user's chat is 404.
// @Tags chats
// @Param id path string true "conversation id"
// @Param rid path string true "request id"
// @Param request body schema.ChatsActDecision true "the answer"
// @Success 204 "The answer was stored and sent to the waiting call"
// @Failure 400 {object} schema.ErrorResponse "Not an answer, above the ceiling, or read only"
// @Failure 403 {object} schema.ErrorResponse "Only the owner of the agent can make a permission permanent"
// @Failure 404 {object} schema.ErrorResponse "No such conversation or request"
// @Failure 409 {object} schema.ErrorResponse "Answered already with another answer (already_answered)"
// @Router /api/chats/{id}/act-requests/{rid}/decide [post]
func (h *Handlers) DecideActRequest(c echo.Context) error {
	var in schema.ChatsActDecision
	if err := c.Bind(&in); err != nil {
		return fail(c, http.StatusBadRequest, typeInvalid, "the body must be {decision}")
	}
	if err := h.svc.ActDecide(c.Request().Context(), userID(c), c.Param("id"), c.Param("rid"), in.Decision); err != nil {
		return failFor(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}
