// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
)

// tool.call: an add-on runs one reading tool of a delegated agent, with no
// model. This file checks the delegation, the person's consent and the limits;
// the host (DelegatedHost.CallTool) checks the tool itself, as it does for an
// agent run, and runs it.

// Bounds of tool.call. The two limits of a delegation are the runtime settings
// chats_addon_tool_calls_per_hour and chats_addon_tool_calls_at_once
// (DelegatedHost.ToolLimits); these are the values without one, equal to the
// defaults of core/config.
const (
	ToolCallsPerHour = 600
	ToolCallsAtOnce  = 4
	toolCallTimeout  = 2 * time.Minute
)

// toolCallWait is how long a call waits for the tool, inside toolCallTimeout
// so the add-on hears why. Tests shorten it.
var toolCallWait = toolCallTimeout - 5*time.Second

var errToolSlow = errors.New("the tool did not answer in time")

// runTool runs one admitted call and waits at most toolCallWait for it.
// Building the tools of an agent can connect to an MCP server, which does not
// stop with the context of the call, so the call keeps its place among those
// at once (done) until the work really ends.
func (h *DelegatedHost) runTool(ctx context.Context, owner string, in ToolCall, done func()) (ToolOutcome, error) {
	type result struct {
		out ToolOutcome
		err error
	}
	ctx, cancel := context.WithTimeout(ctx, toolCallWait)
	got := make(chan result, 1)
	go func() {
		defer done()
		// This goroutine is not the one of the HTTP request, so nothing
		// else recovers it: a panic of a tool would end the server.
		var r result
		defer func() {
			if p := recover(); p != nil {
				xlog.Error("a tool that an add-on called panicked", "addon", in.AddonID, "tool", in.Tool, "panic", p)
				r = result{err: errors.New("the tool panicked")}
			}
			got <- r
		}()
		r.out, r.err = h.CallTool(ctx, owner, in)
	}()
	defer cancel()
	select {
	case r := <-got:
		return r.out, r.err
	case <-ctx.Done():
		return ToolOutcome{}, errToolSlow
	}
}

// Refusals of DelegatedHost.CallTool.
var (
	// ErrToolNotAllowed means the person did not tick a tool of that name, or
	// the tool is gone or changed since.
	ErrToolNotAllowed = errors.New("the tool is not allowed")
	// ErrToolWrites means the tool is not known to only read.
	ErrToolWrites = errors.New("the tool is not known to only read")
)

// ToolCall is one call to make.
type ToolCall struct {
	Delegation, AddonID, AgentID, Tool string
	Arguments                          json.RawMessage
}

// ToolOutcome is what the tool answered. OK is false when it failed.
type ToolOutcome struct {
	OK     bool
	Output string
}

type toolCalls struct {
	started map[string][]time.Time // delegation -> calls in the last hour
	running map[string]int         // delegation -> calls in progress
}

func (h *DelegatedHost) toolLimits() (perHour, atOnce int) {
	if h.ToolLimits != nil {
		perHour, atOnce = h.ToolLimits()
	}
	if perHour <= 0 {
		perHour = ToolCallsPerHour
	}
	if atOnce <= 0 {
		atOnce = ToolCallsAtOnce
	}
	return perHour, atOnce
}

// admitTool counts one call against the limits. The returned func ends it.
func (h *DelegatedHost) admitTool(id string, now time.Time) (func(), error) {
	perHour, atOnce := h.toolLimits()
	h.mu.Lock()
	defer h.mu.Unlock()
	kept := h.tools.started[id][:0]
	for _, t := range h.tools.started[id] {
		if now.Sub(t) < time.Hour {
			kept = append(kept, t)
		}
	}
	h.tools.started[id] = kept
	if len(kept) >= perHour {
		return nil, &refusal{fmt.Sprintf("at most %d tool calls an hour", perHour)}
	}
	if h.tools.running[id] >= atOnce {
		return nil, &refusal{fmt.Sprintf("at most %d tool calls at once; wait for one to end", atOnce)}
	}
	h.tools.started[id] = append(kept, now)
	h.tools.running[id]++
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.tools.running[id]--; h.tools.running[id] <= 0 {
			delete(h.tools.running, id)
		}
	}, nil
}

func (h *DelegatedHost) toolCall(ctx context.Context, c Call) (json.RawMessage, error) {
	if err := h.agentsOn(); err != nil {
		return nil, err
	}
	if h.CallTool == nil {
		return nil, &refusal{"this server runs no agents"}
	}
	var req contract.ToolCallRequest
	if err := decodeStrict(c.Arguments, &req); err != nil {
		return nil, err
	}
	if err := req.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrBadRequest, err.Error())
	}
	d, err := h.resolve(ctx, c, req.Delegation)
	if err != nil {
		return nil, err
	}
	if err := h.owner(ctx, d, featureAgents); err != nil {
		return nil, err
	}
	if !d.ToolCallsAllowed() {
		return nil, fmt.Errorf("%w: the person did not allow this add-on to call tools", errNotAllowed)
	}
	agentID, err := h.pickAgent(ctx, d, req.AgentID)
	if err != nil {
		return nil, err
	}
	done, err := h.admitTool(d.ID, h.now())
	if err != nil {
		return nil, err
	}
	start := h.now()
	// A call made while serving an incognito chat keeps that level, so the
	// tool stores only what the level allows.
	out, err := h.runTool(privacy.WithLevel(ctx, c.Privacy), d.UserID, ToolCall{Delegation: d.ID, AddonID: c.AddonID, AgentID: agentID, Tool: req.Name, Arguments: req.Arguments}, done)
	outcome := "ok"
	switch {
	case errors.Is(err, ErrToolNotAllowed):
		outcome, err = "not_allowed", fmt.Errorf("%w: the person did not allow this tool for the agent, or it changed since", errNotAllowed)
	case errors.Is(err, ErrToolWrites):
		// Said as a conflict, so the add-on hears why: the person ticked the
		// tool, so this tells it nothing about a tool it may not know.
		outcome, err = "writes", &refusal{"this tool is not known to only read; use agent.run"}
	case errors.Is(err, errToolSlow):
		outcome, err = "timeout", &refusal{"the tool did not answer in time"}
	case err != nil:
		outcome, err = "error", agentErr(err)
	case !out.OK:
		outcome = "failed"
	}
	// Every call leaves a line, also a refused one. The arguments and the
	// result stay out of the log.
	xlog.Info("add-on tool call", "addon", c.AddonID, "agent", agentID, "tool", req.Name, "outcome", outcome, "ms", h.now().Sub(start).Milliseconds())
	if err != nil {
		return nil, err
	}
	res := contract.ToolCallResult{Delegation: d.ID, Name: req.Name, OK: out.OK, Output: out.Output}
	if len(res.Output) > contract.MaxToolResultBytes {
		cut := contract.MaxToolResultBytes
		for cut > 0 && !utf8.RuneStart(res.Output[cut]) {
			cut--
		}
		res.Output, res.Truncated = res.Output[:cut], true
	}
	return json.Marshal(res)
}
