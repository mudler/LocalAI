package studio

import (
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
)

// The errors of the choice live here, not in the table of studio.go: that
// file writes no add-on name, and the type of one of these names the sandbox.
func init() {
	chatRules = append(chatRules,
		fixed(http.StatusForbidden, typeAuthz, "only an administrator can run the commands of a chat on this machine", studiosvc.ErrHostCommandsAdmin),
		fixed(http.StatusConflict, "host_commands_off", "this server does not run commands on this machine", studiosvc.ErrHostCommandsOff),
		fixed(http.StatusConflict, "host_commands_no_sandbox", "no add-on that isolates commands is installed, so there is nothing to bypass", studiosvc.ErrHostCommandsNoSandbox),
		fixed(http.StatusConflict, "host_commands_chat", "commands on this machine can be chosen only for a chat a person works in", studiosvc.ErrHostCommandsChat),
	)
}

func hostCommandsJSON(v studiosvc.HostCommandsView) schema.ChatsHostCommands {
	return schema.ChatsHostCommands{Available: v.Available, Allowed: v.Allowed, Reason: v.Reason, Selected: v.Selected, Active: v.Active, Consent: v.Consent}
}

// GetHostCommands returns whether the commands of a chat run on this machine.
// @Summary Read where the commands of a chat run.
// @Description Says whether an add-on that isolates commands (the Sandbox) serves you, so the choice to run this chat's commands on this machine means something (available), whether you may turn it on (allowed: an administrator, on a server whose setting chats_host_exec is ask or on; reason says why not), the choice as stored (selected), and whether the next command really runs on this machine (active). consent is ask when each command waits for a yes in the chat. Another user's chat is 404.
// @Tags chats
// @Param id path string true "conversation id"
// @Success 200 {object} schema.ChatsHostCommands "The choice of the chat"
// @Failure 404 {object} schema.ErrorResponse "No such conversation, or it is another user's"
// @Router /api/chats/{id}/host-commands [get]
func (h *Handlers) GetHostCommands(c echo.Context) error {
	v, err := h.svc.HostCommands(c.Request().Context(), userID(c), c.Param("id"))
	if err != nil {
		return failFor(c, err)
	}
	return c.JSON(http.StatusOK, hostCommandsJSON(v))
}

// PutHostCommands sets whether the commands of a chat run on this machine.
// @Summary Run the commands of a chat on this machine, or back in the sandbox.
// @Description Only for this chat, the commands run directly on this machine, with no isolation, instead of in the add-on that isolates them; the add-on keeps serving every other chat and its other tools. It needs an administrator (403 otherwise), a server whose setting chats_host_exec is ask or on (409 host_commands_off) and an add-on that isolates commands (409 host_commands_no_sandbox). Every rule of the built-in bash applies: in ask mode each command waits for an administrator's yes in the chat. The choice is checked again at each command, so a demoted user or a setting turned off puts the chat back in the sandbox. Turning it off always works. A sub-agent follows its parent (409). New chats can take the same choice as host_commands in the create request. The default is the sandbox.
// @Tags chats
// @Param id path string true "conversation id"
// @Param request body schema.ChatsHostCommandsSet true "the choice"
// @Success 200 {object} schema.ChatsHostCommands "The choice of the chat"
// @Failure 403 {object} schema.ErrorResponse "Administrators only"
// @Failure 404 {object} schema.ErrorResponse "No such conversation, or it is another user's"
// @Failure 409 {object} schema.ErrorResponse "The server does not run commands on this machine, no sandbox is installed, or the chat is a sub-agent"
// @Router /api/chats/{id}/host-commands [put]
func (h *Handlers) PutHostCommands(c echo.Context) error {
	var in schema.ChatsHostCommandsSet
	if err := c.Bind(&in); err != nil {
		return fail(c, http.StatusBadRequest, typeInvalid, "the body must be {enabled}")
	}
	ctx := c.Request().Context()
	if err := h.svc.SetHostCommands(ctx, userID(c), c.Param("id"), in.Enabled); err != nil {
		return failFor(c, err)
	}
	v, err := h.svc.HostCommands(ctx, userID(c), c.Param("id"))
	if err != nil {
		return failFor(c, err)
	}
	return c.JSON(http.StatusOK, hostCommandsJSON(v))
}

// DraftHostCommands says what a new chat may choose about where its commands run.
// @Summary Read where the commands of a new chat may run.
// @Description Like GET /api/chats/{id}/host-commands for a chat that does not exist yet: available (an add-on that isolates commands serves you) and allowed (you may run a chat's commands on this machine), with the reason when not. Nothing is selected or active. To start a chat this way, send host_commands in the create request.
// @Tags chats
// @Success 200 {object} schema.ChatsHostCommands "What a new chat may choose"
// @Router /api/chats/host-commands [get]
func (h *Handlers) DraftHostCommands(c echo.Context) error {
	return c.JSON(http.StatusOK, hostCommandsJSON(h.svc.HostCommandsDraft(c.Request().Context(), userID(c))))
}
