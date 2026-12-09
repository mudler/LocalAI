// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/carrier"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
)

// A dedicated add-on owner (--addons-role=owner) runs no chats and no models.
// The host operations that need them (agent.run and agent.result, tool.call,
// the conversation operations and model.chat) are still answered by the
// owner, which checks the delegation, the consent and the limits from the
// shared records. The work itself goes to one live frontend over the peer
// link, as the person whose delegation it is. The frontend runs the same code
// that a combined process runs for them, so the checks of the chats service
// (the account, the feature, the agent, the run policy of the delegation)
// apply there as well.

// Budgets of a forwarded call without a deadline of its own. A model call has
// the budget of model.chat; a tool the budget of tool.call.
const (
	hostOpShortTimeout = 30 * time.Second
	hostOpToolTimeout  = 2 * time.Minute
	hostOpChatTimeout  = 6 * time.Minute
)

// Operations of the forward, one for each interface method that the owner
// does not run itself.
const (
	hostOpAgentStart   = "agent.start"
	hostOpAgentState   = "agent.state"
	hostOpAgentGoing   = "agent.going"
	hostOpAgentName    = "agent.name"
	hostOpAgentTools   = "agent.tools"
	hostOpConvPlace    = "conversation.place"
	hostOpConvPost     = "conversation.post"
	hostOpToolCall     = "tool.call"
	hostOpModelChat    = "model.chat"
	hostOpKindRefusal  = "refusal"
	hostOpKindNotFound = "not_found"
	hostOpKindGone     = "agent_gone"
	hostOpKindNoRun    = "run_not_found"
	hostOpKindNoTool   = "tool_not_allowed"
	hostOpKindWrites   = "tool_writes"
	hostOpKindBad      = "bad_request"
	hostOpKindChat     = "chat_refusal"
	hostOpKindInternal = "internal"
)

type hostOpRequest struct {
	Op    string          `json:"op"`
	Owner string          `json:"owner"`
	Body  json.RawMessage `json:"body,omitempty"`
}

type hostOpReply struct {
	Body json.RawMessage `json:"body,omitempty"`
	Err  *hostOpError    `json:"err,omitempty"`
}

// hostOpError is a refusal that the add-on may read, or a failure whose detail
// stays in the log of the frontend.
type hostOpError struct {
	Kind    string `json:"kind"`
	Message string `json:"message,omitempty"`
	Status  int    `json:"status,omitempty"`
	Loading bool   `json:"loading,omitempty"`
}

type hostOpIDs struct {
	Delegation string `json:"delegation,omitempty"`
	AgentID    string `json:"agent_id,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	ChatID     string `json:"chat_id,omitempty"`
}

type hostOpPost struct {
	In hostops.ConversationMessage `json:"in"`
}

type hostOpName struct {
	Name  string `json:"name"`
	Found bool   `json:"found"`
}

type hostOpCount struct {
	N int `json:"n"`
}

type hostOpQueued struct {
	Queued bool `json:"queued"`
}

// errNoFrontend is what an add-on hears when no frontend takes the call.
const errNoFrontend = "this add-on owner has no chat engine and no frontend answered; agent runs, conversations and model calls need a frontend that is running and has joined the same cluster"

// addonRemoteOps is the owner's end of the forward: the agent runner, the
// conversations, the model call and the tool call of a process that runs
// none of them.
type addonRemoteOps struct {
	bus messaging.QueueRequester
}

var (
	_ hostops.AgentRunner      = addonRemoteOps{}
	_ hostops.ConversationHost = addonRemoteOps{}
)

// call sends one operation to a frontend and decodes the answer into out. The
// deadline of ctx bounds the wait; without one the budget of the operation
// does.
func (r addonRemoteOps) call(ctx context.Context, op, owner string, budget time.Duration, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	data, err := json.Marshal(hostOpRequest{Op: op, Owner: owner, Body: body})
	if err != nil {
		return err
	}
	timeout := budget
	if dl, ok := ctx.Deadline(); ok {
		if left := time.Until(dl); left < timeout {
			timeout = left
		}
	}
	if timeout <= 0 {
		return ctx.Err()
	}
	raw, err := r.bus.RequestQueue(messaging.SubjectAddonHostOp, data, timeout, nil)
	if err != nil {
		if messaging.IsNoResponders(err) || errors.Is(err, messaging.ErrNotDelivered) {
			xlog.Warn("Add-on owner: no frontend took a forwarded host operation", "op", op, "error", err)
			return hostops.Refusal(errNoFrontend)
		}
		return fmt.Errorf("forwarding %s to a frontend: %w", op, err)
	}
	var reply hostOpReply
	if err := json.Unmarshal(raw, &reply); err != nil {
		return fmt.Errorf("reading the answer of a frontend to %s: %w", op, err)
	}
	if reply.Err != nil {
		return decodeHostOpError(*reply.Err)
	}
	if out == nil || len(reply.Body) == 0 {
		return nil
	}
	return json.Unmarshal(reply.Body, out)
}

func (r addonRemoteOps) Start(ctx context.Context, owner string, in hostops.AgentRunStart) (string, error) {
	var id string
	err := r.call(ctx, hostOpAgentStart, owner, hostOpShortTimeout, in, &id)
	return id, err
}

func (r addonRemoteOps) State(ctx context.Context, owner, delegation, run string) (hostops.AgentRunState, error) {
	var st hostops.AgentRunState
	err := r.call(ctx, hostOpAgentState, owner, hostOpShortTimeout, hostOpIDs{Delegation: delegation, RunID: run}, &st)
	return st, err
}

func (r addonRemoteOps) Tools(ctx context.Context, owner, delegation, agentID string) ([]contract.DelegationTool, error) {
	var out []contract.DelegationTool
	err := r.call(ctx, hostOpAgentTools, owner, hostOpShortTimeout, hostOpIDs{Delegation: delegation, AgentID: agentID}, &out)
	return out, err
}

func (r addonRemoteOps) AgentName(ctx context.Context, owner, agentID string) (string, bool) {
	var n hostOpName
	if err := r.call(ctx, hostOpAgentName, owner, hostOpShortTimeout, hostOpIDs{AgentID: agentID}, &n); err != nil {
		return "", false
	}
	return n.Name, n.Found
}

func (r addonRemoteOps) Going(ctx context.Context, owner, delegation string) (int, error) {
	var c hostOpCount
	err := r.call(ctx, hostOpAgentGoing, owner, hostOpShortTimeout, hostOpIDs{Delegation: delegation}, &c)
	return c.N, err
}

func (r addonRemoteOps) Place(ctx context.Context, owner, chatID string) (hostops.ConversationPlace, error) {
	var p hostops.ConversationPlace
	err := r.call(ctx, hostOpConvPlace, owner, hostOpShortTimeout, hostOpIDs{ChatID: chatID}, &p)
	return p, err
}

func (r addonRemoteOps) Post(ctx context.Context, owner string, in hostops.ConversationMessage) (bool, error) {
	var q hostOpQueued
	err := r.call(ctx, hostOpConvPost, owner, hostOpShortTimeout, hostOpPost{In: in}, &q)
	return q.Queued, err
}

// CallTool is DelegatedHost.CallTool.
func (r addonRemoteOps) CallTool(ctx context.Context, owner string, in hostops.ToolCall) (hostops.ToolOutcome, error) {
	var out hostops.ToolOutcome
	err := r.call(ctx, hostOpToolCall, owner, hostOpToolTimeout, in, &out)
	return out, err
}

// Chat is DelegatedHost.Chat. The body is the request of the chat route, and
// the answer its response.
func (r addonRemoteOps) Chat(ctx context.Context, owner string, body []byte) ([]byte, error) {
	var out []byte
	err := r.call(ctx, hostOpModelChat, owner, hostOpChatTimeout, json.RawMessage(body), &out)
	return out, err
}

// decodeHostOpError turns the error of the frontend back into the error that
// the same operation gives in a combined process.
func decodeHostOpError(e hostOpError) error {
	switch e.Kind {
	case hostOpKindRefusal:
		return hostops.Refusal(e.Message)
	case hostOpKindNotFound:
		return hostops.ErrNotFound
	case hostOpKindGone:
		return hostops.ErrAgentGone
	case hostOpKindNoRun:
		return hostops.ErrRunNotFound
	case hostOpKindNoTool:
		return hostops.ErrToolNotAllowed
	case hostOpKindWrites:
		return hostops.ErrToolWrites
	case hostOpKindBad:
		return fmt.Errorf("%w: %s", hostops.ErrBadRequest, e.Message)
	case hostOpKindChat:
		return hostops.ChatRefusal(e.Status, e.Message, e.Loading)
	}
	// Not a refusal: an outage, as a failure in a combined process is.
	return errors.New("a frontend could not complete the call; see its log")
}

// encodeHostOpError is the other way. A refusal travels with its words, which
// the host wrote for the add-on; any other error stays in the log.
func encodeHostOpError(op string, err error) *hostOpError {
	var chat *studio.AddonChatRefusal
	switch {
	case err == nil:
		return nil
	case errors.As(err, &chat):
		return &hostOpError{Kind: hostOpKindChat, Status: chat.Status, Message: chat.Message, Loading: chat.Loading}
	case errors.Is(err, hostops.ErrNotFound):
		return &hostOpError{Kind: hostOpKindNotFound}
	case errors.Is(err, hostops.ErrAgentGone):
		return &hostOpError{Kind: hostOpKindGone}
	case errors.Is(err, hostops.ErrRunNotFound):
		return &hostOpError{Kind: hostOpKindNoRun}
	case errors.Is(err, hostops.ErrToolNotAllowed):
		return &hostOpError{Kind: hostOpKindNoTool}
	case errors.Is(err, hostops.ErrToolWrites):
		return &hostOpError{Kind: hostOpKindWrites}
	case errors.Is(err, hostops.ErrBadRequest):
		return &hostOpError{Kind: hostOpKindBad, Message: strings.TrimPrefix(err.Error(), hostops.ErrBadRequest.Error()+": ")}
	case errors.Is(err, hostops.ErrConflict):
		return &hostOpError{Kind: hostOpKindRefusal, Message: err.Error()}
	}
	xlog.Warn("Add-on host operation forwarded from the owner failed", "op", op, "error", err)
	return &hostOpError{Kind: hostOpKindInternal}
}

// serveAddonHostOps answers the host operations that the add-on owner
// forwards. Only a process that runs chats serves them: a chat worker and a
// dedicated owner do not.
func (a *Application) serveAddonHostOp(ctx context.Context, data []byte) hostOpReply {
	var req hostOpRequest
	if err := json.Unmarshal(data, &req); err != nil {
		return hostOpReply{Err: &hostOpError{Kind: hostOpKindBad, Message: "the request is not valid"}}
	}
	if req.Owner == "" {
		return hostOpReply{Err: &hostOpError{Kind: hostOpKindBad, Message: "the request names no owner"}}
	}
	var (
		out any
		err error
	)
	runner, convs := addonAgentRunner{a: a}, addonConversations{a: a}
	var ids hostOpIDs
	switch req.Op {
	case hostOpAgentStart:
		var in hostops.AgentRunStart
		if err = json.Unmarshal(req.Body, &in); err == nil {
			out, err = runner.Start(ctx, req.Owner, in)
		}
	case hostOpAgentState:
		if err = json.Unmarshal(req.Body, &ids); err == nil {
			out, err = runner.State(ctx, req.Owner, ids.Delegation, ids.RunID)
		}
	case hostOpAgentTools:
		if err = json.Unmarshal(req.Body, &ids); err == nil {
			out, err = runner.Tools(ctx, req.Owner, ids.Delegation, ids.AgentID)
		}
	case hostOpAgentName:
		if err = json.Unmarshal(req.Body, &ids); err == nil {
			name, found := runner.AgentName(ctx, req.Owner, ids.AgentID)
			out = hostOpName{Name: name, Found: found}
		}
	case hostOpAgentGoing:
		if err = json.Unmarshal(req.Body, &ids); err == nil {
			var n int
			n, err = runner.Going(ctx, req.Owner, ids.Delegation)
			out = hostOpCount{N: n}
		}
	case hostOpConvPlace:
		if err = json.Unmarshal(req.Body, &ids); err == nil {
			out, err = convs.Place(ctx, req.Owner, ids.ChatID)
		}
	case hostOpConvPost:
		var in hostOpPost
		if err = json.Unmarshal(req.Body, &in); err == nil {
			var queued bool
			queued, err = convs.Post(ctx, req.Owner, in.In)
			out = hostOpQueued{Queued: queued}
		}
	case hostOpToolCall:
		var in hostops.ToolCall
		if err = json.Unmarshal(req.Body, &in); err == nil {
			out, err = a.callAddonTool(ctx, req.Owner, in)
		}
	case hostOpModelChat:
		svc := a.studioService
		if svc == nil {
			err = hostops.Refusal("the chats are off on this server")
			break
		}
		out, err = svc.AddonChat(ctx, req.Owner, req.Body)
	default:
		return hostOpReply{Err: &hostOpError{Kind: hostOpKindBad, Message: "this frontend does not know the operation"}}
	}
	if err != nil {
		var bad *json.SyntaxError
		var typ *json.UnmarshalTypeError
		if errors.As(err, &bad) || errors.As(err, &typ) {
			return hostOpReply{Err: &hostOpError{Kind: hostOpKindBad, Message: "the request is not valid"}}
		}
		return hostOpReply{Err: encodeHostOpError(req.Op, err)}
	}
	body, err := json.Marshal(out)
	if err != nil {
		return hostOpReply{Err: encodeHostOpError(req.Op, err)}
	}
	return hostOpReply{Body: body}
}

// ServeAddonHostOps takes the host operations that the dedicated add-on owner
// forwards, on a process that runs chats. It does nothing on the owner itself,
// on a chat worker (which has no router for the model call) or without
// distributed mode.
func (a *Application) ServeAddonHostOps() error {
	if a.ownsAddonsOnly() || a.applicationConfig.Distributed.ChatWorker || a.studioService == nil {
		return nil
	}
	d := a.Distributed()
	if d == nil || d.Replies == nil {
		return nil
	}
	sub, err := d.Replies.SubscribeReply(messaging.SubjectAddonHostOp, func(data []byte, reply func([]byte)) {
		ctx, cancel := context.WithTimeout(context.Background(), hostOpChatTimeout)
		defer cancel()
		out, err := json.Marshal(a.serveAddonHostOp(ctx, data))
		if err != nil {
			out, _ = json.Marshal(hostOpReply{Err: &hostOpError{Kind: hostOpKindInternal}})
		}
		reply(out)
	})
	if err != nil {
		return fmt.Errorf("serving add-on host operations: %w", err)
	}
	a.addonHostOpSub = sub
	return nil
}

func (a *Application) stopAddonHostOps() {
	if a.addonHostOpSub != nil {
		if err := a.addonHostOpSub.Unsubscribe(); err != nil {
			xlog.Warn("Could not stop taking add-on host operations", "error", err)
		}
		a.addonHostOpSub = nil
	}
}

// addonHostOpInstances lists the replicas that may take a forwarded host
// operation: the live replicas other than the caller, without the chat
// workers. A replica that serves nothing for the subject (the owner, a
// process with chats off) answers that nothing ran, and the next is tried.
func addonHostOpInstances(reg *nodes.NodeRegistry, live func(context.Context) ([]string, error), self string) carrier.QueueMembers {
	workers := chatWorkerInstances(reg, live)
	return func(ctx context.Context) ([]string, error) {
		alive, err := live(ctx)
		if err != nil {
			return nil, fmt.Errorf("listing the live replicas: %w", err)
		}
		skip, err := workers(ctx)
		if err != nil {
			return nil, err
		}
		return slices.DeleteFunc(alive, func(id string) bool { return id == self || slices.Contains(skip, id) }), nil
	}
}
