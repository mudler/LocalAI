package p2psharing

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/mudler/LocalAI/core/services/p2pagent"
)

// ToolInfo is a tool an agent can use, as the owner sees it when choosing
// what a remote caller may use.
type ToolInfo struct {
	// ID is "addon:<id>", "mcp:<name>" or "skill:<name>".
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// AgentInfo is what the owner's instance knows about a saved agent.
type AgentInfo struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	Tools       []ToolInfo `json:"tools"`
}

// AgentHost is the instance side of the agent kind: the saved agents of an
// account. The chat itself runs through Server.Runner.
type AgentHost interface {
	Agent(ctx context.Context, owner, id string) (AgentInfo, error)
}

// AgentParams are the settings of an agent share (Share.Params).
type AgentParams struct {
	// Tools are the tools of the agent that a remote caller may use, as the
	// owner chose them: a tool share. None by default: a remote caller runs
	// no tool that the owner did not name.
	Tools []string `json:"tools,omitempty"`
}

// ParseAgentParams reads Share.Params of an agent share.
func ParseAgentParams(raw json.RawMessage) (AgentParams, error) {
	var p AgentParams
	if len(raw) == 0 {
		return p, nil
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, invalid("the agent settings are not valid JSON")
	}
	return p, nil
}

// AgentKind shares a saved agent: a remote caller chats with it, and the chat
// runs on the owner's instance as the owner of the agent, with the tools that
// the share names. No API key crosses the wire.
type AgentKind struct {
	Host AgentHost
	// Srv serves the chat protocol of package p2pagent; its Runner executes
	// the turn. The legacy stream /localai/agentchat/1 uses the same Srv.
	Srv *p2pagent.Server
}

// Kind implements ShareKind.
func (AgentKind) Kind() Kind { return KindAgent }

// Validate implements ShareKind.
func (k AgentKind) Validate(ctx context.Context, s *Share) error {
	if s.Access == "" {
		s.Access = AccessInvoke
	}
	if s.Access != AccessInvoke {
		return invalid("an agent is shared with access invoke")
	}
	if k.Host == nil {
		return fmt.Errorf("%w: agents are off on this instance", ErrUnsupported)
	}
	ag, err := k.Host.Agent(ctx, s.Owner, s.Ref)
	if err != nil {
		return invalid("no such agent")
	}
	p, err := ParseAgentParams(s.Params)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, t := range ag.Tools {
		have[t.ID] = true
	}
	for _, t := range p.Tools {
		if !have[t] {
			return invalid("the agent has no tool %q", t)
		}
	}
	p.Tools = slices.Compact(slices.Sorted(slices.Values(p.Tools)))
	s.Params, _ = json.Marshal(p)
	if s.Name == "" {
		s.Name = ag.Name
	}
	return nil
}

// Visible implements ShareKind.
func (k AgentKind) Visible(ctx context.Context, s Share) bool {
	if k.Host == nil {
		return false
	}
	_, err := k.Host.Agent(ctx, s.Owner, s.Ref)
	return err == nil
}

// Describe implements ShareKind. The tools are the tool catalog of the share:
// what a caller can have the agent do.
func (k AgentKind) Describe(ctx context.Context, s Share) Description {
	d := Description{Title: s.Name, Ops: []OpSpec{{Name: "chat", Access: AccessInvoke}}}
	if k.Host == nil {
		return d
	}
	ag, err := k.Host.Agent(ctx, s.Owner, s.Ref)
	if err != nil {
		return d
	}
	d.Summary = ag.Description
	p, _ := ParseAgentParams(s.Params)
	tools := []ToolInfo{}
	for _, t := range ag.Tools {
		if slices.Contains(p.Tools, t.ID) {
			tools = append(tools, t)
		}
	}
	d.Meta = map[string]any{"tools": tools}
	return d
}

// Serve implements ShareKind: one chat on the call's stream, in the protocol
// of package p2pagent.
func (k AgentKind) Serve(ctx context.Context, c *Call) error {
	if k.Srv == nil {
		return fmt.Errorf("%w: agent chat is off", ErrUnsupported)
	}
	k.Srv.ServeConn(ctx, c.Conn, c.Peer)
	return nil
}

// Revoke implements ShareKind.
func (k AgentKind) Revoke(_ context.Context, s Share) {
	if k.Srv != nil {
		k.Srv.Revoke(s.ID)
	}
}
