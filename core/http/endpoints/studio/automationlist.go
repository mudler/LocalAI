package studio

import (
	"encoding/json"
	"net/http"

	"github.com/labstack/echo/v4"

	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
)

func automationOut(t schema.ChatsTrigger, source triggers.Trigger) schema.ChatsAutomation {
	a := schema.ChatsAutomation{ChatsTrigger: t, Start: string(source.Kind), Does: "ask", Status: "paused"}
	switch {
	case source.Watch != nil:
		a.Start, a.Does = "watch", "remind"
	case source.Kind == triggers.KindEvent && source.Source == triggers.SourceWebhook:
		a.Start = "webhook"
	}
	switch {
	case t.LastRun != nil && (t.LastRun.Status == string(triggers.StatusFailed) || t.LastRun.Status == string(triggers.StatusBlocked)):
		a.Status = "needs_attention"
	case t.Enabled:
		a.Status = "on"
	}
	return a
}

// ListAutomations is the one list of what starts by itself.
// @Summary List your automations.
// @Description Every watch, webhook, event, schedule and file trigger of yours as one list, each with how it starts, what it does and its status. Proposals and reminders are not listed. Create and change an automation with the trigger routes.
// @Tags chats
// @Success 200 {object} schema.ChatsAutomationList "Your automations, sorted by name"
// @Failure 409 {object} schema.ErrorResponse "Triggers are off on this server"
// @Router /api/chats/automations [get]
func (h *Handlers) ListAutomations(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	ctx := c.Request().Context()
	list, err := host.ListTriggers(ctx, userID(c))
	if err != nil {
		return failTrigger(c, err)
	}
	out := schema.ChatsAutomationList{Automations: make([]schema.ChatsAutomation, 0, len(list))}
	// The triggers whose workflow is off: such an automation does nothing,
	// whatever its trigger says.
	off := map[string]bool{}
	if wh := h.svc.Workflows(); wh != nil {
		out.ApprovalsOff = wh.ApprovalsOff()
		wfs, err := wh.ListWorkflows(ctx, userID(c))
		if err != nil {
			return failWorkflow(c, err)
		}
		for _, wf := range wfs {
			if wf.Start.TriggerID != "" && !wf.Enabled {
				off[wf.Start.TriggerID] = true
			}
		}
	}
	for _, t := range list {
		if off[t.ID] {
			t.Enabled = false
		}
		out.Automations = append(out.Automations, automationOut(triggerOut(ctx, host, t, true), t))
	}
	return c.JSON(http.StatusOK, out)
}

func sampleOut(c *triggers.Capture) schema.ChatsTriggerSample {
	switch {
	case c == nil:
		return schema.ChatsTriggerSample{State: "none"}
	case c.At.IsZero():
		return schema.ChatsTriggerSample{State: "waiting", Until: utcPtr(c.Until)}
	}
	data, err := json.Marshal(fields.Object(c.ContentType, []byte(c.Body)))
	if err != nil {
		data = nil
	}
	return schema.ChatsTriggerSample{State: "received", At: utcPtr(c.At), Until: utcPtr(c.Until), Data: data}
}

// StartTriggerSample waits for a test request.
// @Summary Wait for a test request on a webhook.
// @Description The next authenticated call to the hook of the trigger within 10 minutes is kept as a sample and starts no run. The trigger must be on, as for any call.
// @Tags chats
// @Param id path string true "the trigger's id"
// @Success 200 {object} schema.ChatsTriggerSample "Waiting"
// @Failure 400 {object} schema.ErrorResponse "Not a webhook"
// @Failure 404 {object} schema.ErrorResponse "No such trigger"
// @Router /api/chats/triggers/{id}/sample [post]
func (h *Handlers) StartTriggerSample(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	t, err := host.StartCapture(c.Request().Context(), userID(c), c.Param("id"))
	if err != nil {
		return failTrigger(c, err)
	}
	return c.JSON(http.StatusOK, sampleOut(t.Capture))
}

// GetTriggerSample reads the test request.
// @Summary Read the test request of a webhook.
// @Tags chats
// @Param id path string true "the trigger's id"
// @Success 200 {object} schema.ChatsTriggerSample "none, waiting or received with the data"
// @Failure 404 {object} schema.ErrorResponse "No such trigger"
// @Router /api/chats/triggers/{id}/sample [get]
func (h *Handlers) GetTriggerSample(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	got, err := host.Capture(c.Request().Context(), userID(c), c.Param("id"))
	if err != nil {
		return failTrigger(c, err)
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, sampleOut(got))
}

// StopTriggerSample forgets the test request.
// @Summary Stop waiting for a test request and forget it.
// @Tags chats
// @Param id path string true "the trigger's id"
// @Success 204 "Forgotten"
// @Failure 404 {object} schema.ErrorResponse "No such trigger"
// @Router /api/chats/triggers/{id}/sample [delete]
func (h *Handlers) StopTriggerSample(c echo.Context) error {
	host, ok := h.triggerHost(c)
	if !ok {
		return nil
	}
	if err := host.StopCapture(c.Request().Context(), userID(c), c.Param("id")); err != nil {
		return failTrigger(c, err)
	}
	return c.NoContent(http.StatusNoContent)
}
