package studio

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/labstack/echo/v4"
	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/http/sse"
	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/pages"
)

// The agent and chat calls of the page SDK: the message goes to a chat of the
// page in the account the call runs as, and the answer is streamed back. The
// chat is a normal chat of that account: the turn has the tools and skills of
// the agent, or of the person for a chat, and the usual confirmations. This
// file adds only the grant's limits and the stream.

// aiConversation sends the call's message to the page chat of the grant and
// streams the answer.
func (h *Handlers) aiConversation(c echo.Context, t aiTarget, run aiRun, raw json.RawMessage) (int64, *aiError) {
	var in schema.PagesAIMessage
	if err := json.Unmarshal(raw, &in); err != nil {
		return 0, aiErr(http.StatusBadRequest, aiInvalid, `request must be {"message": "..."}`)
	}
	text := strings.TrimSpace(in.Message)
	if text == "" || utf8.RuneCountInString(text) > maxPageMessage {
		return 0, aiErr(http.StatusBadRequest, aiInvalid, fmt.Sprintf("request.message is required, at most %d characters", maxPageMessage))
	}
	ctx := c.Request().Context()
	model := ""
	if run.grant.Kind == pages.GrantChat && run.call == nil && in.Model != "" {
		// Only a call that runs as the caller may choose the model of its chat.
		if h.models != nil {
			if err := h.models.Check(ctx, run.user, in.Model); err != nil {
				return 0, aiErr(http.StatusForbidden, aiNoAccess, "that model is not available to you")
			}
		}
		model = in.Model
	}
	agentID := ""
	if run.grant.Kind == pages.GrantAgent {
		agentID = run.grant.ID
	}
	// One chat per page (by its node ID, so a renamed page keeps its chat),
	// kind and agent, in the account the call runs as.
	origin := "sdk/" + strconv.FormatInt(t.page.PageID, 10) + "/" + run.grant.Kind + "/" + run.grant.ID
	w := c.Response()
	started := false
	start := func() {
		if !started {
			started = true
			sse.SetHeaders(w.Header())
			w.WriteHeader(http.StatusOK)
			w.Flush()
		}
	}
	end, err := h.svc.RunPageConversation(ctx, studiosvc.PageRun{
		User: run.principal, Viewer: run.viewer, OriginID: origin, Title: "Page: " + t.page.Title, AgentID: agentID, Model: model,
		Text:  "From the page \"" + t.page.Title + "\":\n\n" + text,
		Limit: run.limit, Budget: run.budget(),
	}, func(ev studiosvc.PageRunEvent) {
		start()
		if ev.Tool != "" {
			_ = sse.WriteData(w, schema.PagesAIEvent{Type: "tool", Name: ev.Tool})
			return
		}
		_ = sse.WriteData(w, schema.PagesAIEvent{Type: "text", Text: ev.Text})
	})
	if end.Aborted {
		return end.Tokens, nil
	}
	var e *aiError
	switch {
	case err != nil:
		e = aiRunError(err)
	case end.Failed != "":
		e = aiErr(http.StatusServiceUnavailable, aiUnavailable, "the answer failed: "+end.Failed)
	}
	if e != nil {
		if !started {
			return end.Tokens, e
		}
		_ = sse.WriteData(w, aiErrorBody(e))
		return end.Tokens, nil
	}
	start()
	_ = sse.WriteData(w, schema.PagesAIEvent{Type: "done"})
	_ = sse.WriteRaw(w, "[DONE]")
	return end.Tokens, nil
}

// aiRunError maps an error of a page chat run.
func aiRunError(err error) *aiError {
	switch {
	case errors.Is(err, studiosvc.ErrNoModel):
		return aiErr(http.StatusServiceUnavailable, aiUnavailable, "there is no model for the page's chat: the agent has no model of its own, or there is no chat to take one from")
	case errors.Is(err, studiosvc.ErrIncognito):
		return aiErr(http.StatusForbidden, aiNoAccess, "a page's chat keeps what is said in it, so it is not available in incognito")
	case errors.Is(err, studiosvc.ErrAgentsOff), errors.Is(err, studiosvc.ErrSavedAgentsOff), errors.Is(err, studiosvc.ErrSavedAgentsForbidden):
		return aiErr(http.StatusForbidden, aiNoAccess, "saved agents are not available to the account this call runs as")
	case errors.Is(err, studiosvc.ErrPageRunBusy):
		return aiErr(http.StatusServiceUnavailable, aiUnavailable, "the page's chat is busy; try again")
	case errors.Is(err, studiosvc.ErrPageRunTimeout):
		return aiErr(http.StatusServiceUnavailable, aiUnavailable, "the answer took too long and was stopped")
	case errors.Is(err, studiosvc.ErrPageRunBudget):
		return aiErr(http.StatusTooManyRequests, aiBudgetExceeded, "the answer used the tokens that were left of the daily budget and was stopped")
	case errors.Is(err, agents.ErrNotFound), errors.Is(err, studiosvc.ErrAgentNotOwner):
		return aiErr(http.StatusForbidden, aiNoAccess, "the agent is not available to the account this call runs as")
	case errors.Is(err, studiosvc.ErrAgentPaused):
		return aiErr(http.StatusServiceUnavailable, aiUnavailable, "the agent is paused")
	}
	xlog.Warn("pages: a page SDK chat call failed", "error", err)
	return aiErr(http.StatusServiceUnavailable, aiUnavailable, "the chat cannot answer now")
}
