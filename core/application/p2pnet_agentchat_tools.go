package application

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/services/p2pagent"
	"github.com/mudler/LocalAI/core/services/studio"
)

// runSharedAgentTools runs a turn of a shared agent with the tools the share
// exposes. The turn runs as a chat of the agent's owner on this instance
// (package studio, RunSharedTurn): the tools execute here, with the owner's
// connections, and nothing of them crosses the wire but their names and the
// text. The answer streams back as chat completion chunks; a tool call is a
// chunk with a localai_tool field.
func (a *Application) runSharedAgentTools(ctx context.Context, sh p2pagent.Share, body []byte, w p2pagent.ResponseWriter) error {
	svc := a.StudioService()
	text, status, msg := sharedTurnText(body)
	if status != 0 {
		w.Fail(status, msg)
		return nil
	}
	w.WriteHeader(http.StatusOK)
	chunk := func(v map[string]any) {
		line, _ := json.Marshal(v)
		_, _ = w.Write(append(append([]byte("data: "), line...), '\n', '\n'))
	}
	delta := func(d map[string]any, extra map[string]any) {
		v := map[string]any{"object": "chat.completion.chunk", "choices": []any{map[string]any{"index": 0, "delta": d}}}
		for k, e := range extra {
			v[k] = e
		}
		chunk(v)
	}
	err := svc.RunSharedTurn(ctx, studio.SharedTurn{
		Owner: sh.OwnerID, AgentID: sh.AgentID, ShareID: sh.ID, Title: "Shared: " + sh.Name, Text: text, Tools: sh.Tools,
	}, func(ev studio.SharedEvent) {
		switch ev.Kind {
		case "text":
			delta(map[string]any{"content": ev.Text}, nil)
		case "tool_start", "tool_end":
			delta(map[string]any{}, map[string]any{"localai_tool": map[string]any{"phase": ev.Kind, "name": ev.Tool, "summary": ev.Summary, "ok": ev.OK}})
		case "error":
			delta(map[string]any{"content": "\n[" + ev.Text + "]"}, nil)
		}
	})
	if err != nil && !errors.Is(err, studio.ErrSharedConsent) && !errors.Is(err, context.Canceled) {
		xlog.Warn("P2P: shared agent turn failed", "share", sh.ID, "error", err)
	}
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
	return nil
}

// sharedTurnText turns the messages of a chat completion request into the
// one message of a shared turn: the last user message, with the earlier
// conversation in front of it. The system messages and the tools of the
// caller are dropped, as for a plain model call.
func sharedTurnText(body []byte) (string, int, string) {
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return "", http.StatusBadRequest, "the request is not a JSON object"
	}
	content := func(raw json.RawMessage) string {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &parts) != nil {
			return ""
		}
		var b strings.Builder
		for _, p := range parts {
			if p.Type == "text" {
				b.WriteString(p.Text)
			}
		}
		return b.String()
	}
	type turn struct{ role, text string }
	var all []turn
	for _, m := range req.Messages {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		if t := strings.TrimSpace(content(m.Content)); t != "" {
			all = append(all, turn{m.Role, t})
		}
	}
	// The last user message is the new one; what came before is context.
	last, cut := "", -1
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].role == "user" {
			last, cut = all[i].text, i
			break
		}
	}
	var turns []string
	for _, t := range all[:max(cut, 0)] {
		turns = append(turns, t.role+": "+t.text)
	}
	if last == "" {
		return "", http.StatusBadRequest, "the request has no user message"
	}
	if len(turns) == 0 {
		return last, 0, ""
	}
	return "Earlier in this conversation:\n" + strings.Join(turns, "\n") + "\n\nNew message: " + last, 0, ""
}
