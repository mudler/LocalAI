package studio

import (
	"context"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/http/auth"
	addonsendpoint "github.com/mudler/LocalAI/core/http/endpoints/addons"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// addonActionStates says, for each add-on line with actions, whether one can
// still be chosen or which one was.
func (h *Handlers) addonActionStates(ctx context.Context, entries []session.Entry, out schema.ChatsMessageList) {
	for i, e := range entries {
		if i < len(out.Messages) && out.Messages[i].Addon != nil && len(e.Addon.Actions) > 0 {
			st := h.svc.AddonActionStateOf(ctx, *e.Addon)
			out.Messages[i].Addon.Open, out.Messages[i].Addon.Answered = st.Open, st.Answered
		}
	}
}

// AnswerAddonAction chooses an action of an add-on message.
// @Summary Choose an action of a message that an add-on posted into a chat.
// @Description An add-on posts with conversation.post, and may offer up to 4 actions. This records the one you chose; the add-on reads it with connector.actions. Nothing else happens: no turn runs. Only the first choice of a message counts. Accepted only from your own browser session (same-origin fetch, X-LocalAI-Confirm equal to the conversation id, no API key, no tool, agent or MCP marker), so no model or add-on can answer for you. No MCP tool maps to this route.
// @Tags chats
// @Param id path string true "conversation id"
// @Param request body schema.ChatsAddonAnswer true "the token of the action, from the message"
// @Success 200 {object} map[string]string "label of the chosen action"
// @Failure 400 {object} schema.ErrorResponse "The request is not valid"
// @Failure 403 {object} schema.ErrorResponse "Not your own browser session"
// @Failure 404 {object} schema.ErrorResponse "No such conversation, or it is another user's"
// @Failure 409 {object} schema.ErrorResponse "action_gone: already answered, expired or withdrawn"
// @Router /api/chats/{id}/addon-actions [post]
func (h *Handlers) AnswerAddonAction(c echo.Context) error {
	mode := h.oauth.Mode
	if mode == "" {
		mode = auth.AddonModeNamedUser
	}
	if !addonsendpoint.OwnerSession(c, mode, c.Param("id")) {
		return fail(c, http.StatusForbidden, "not_human_surface", "This action requires your own browser session")
	}
	req, ok := bind[schema.ChatsAddonAnswer](c, msgNotJSON)
	if !ok {
		return nil
	}
	label, err := h.svc.AnswerAddonAction(c.Request().Context(), userID(c), c.Param("id"), req.Token)
	if err != nil {
		return failFor(c, err)
	}
	return c.JSON(http.StatusOK, map[string]string{"label": label})
}
