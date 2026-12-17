// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/carrier"
	"github.com/mudler/LocalAI/core/services/messaging"
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
	"golang.org/x/sync/singleflight"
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
	hostOpAgentLimit   = "agent.limit"
	hostOpConvPlace    = "conversation.place"
	hostOpConvPost     = "conversation.post"
	hostOpToolCall     = "tool.call"
	hostOpModelChat    = "model.chat"
	hostOpKindRefusal  = "refusal"
	hostOpKindNotFound = "not_found"
	hostOpKindGone     = "agent_gone"
	hostOpKindPaused   = "agent_paused"
	hostOpKindNoRun    = "run_not_found"
	hostOpKindNoTool   = "tool_not_allowed"
	hostOpKindWrites   = "tool_writes"
	hostOpKindBad      = "bad_request"
	hostOpKindChat     = "chat_refusal"
	hostOpKindUnknown  = "outcome_unknown"
	hostOpKindInternal = "internal"
)

type hostOpRequest struct {
	Op    string `json:"op"`
	Owner string `json:"owner"`
	// Privacy is the level of the call that the owner serves. The frontend
	// holds it for the whole operation, as a combined process does.
	Privacy privacy.Level   `json:"privacy,omitempty"`
	Body    json.RawMessage `json:"body,omitempty"`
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
	AddonID    string `json:"addon_id,omitempty"`
}

type hostOpPost struct {
	In hostops.ConversationMessage `json:"in"`
}

type hostOpLimit struct {
	Limit *contract.AgentLimit `json:"limit,omitempty"`
}

type hostOpName struct {
	Name  string `json:"name"`
	Found bool   `json:"found"`
	// RunsAtOnce is the limit of runs at once set on the agent, zero for none.
	RunsAtOnce int `json:"runs_at_once,omitempty"`
}

type hostOpCount struct {
	N int `json:"n"`
}

type hostOpQueued struct {
	Queued bool `json:"queued"`
	// Files is what became of each file of the post, as the frontend that
	// sends them says.
	Files []contract.MessageFileResult `json:"files,omitempty"`
}

// errNoFrontend is what an add-on hears when no frontend takes the call.
const errNoFrontend = "this add-on owner has no chat engine and no frontend answered; agent runs, conversations and model calls need a frontend that is running and has joined the same cluster"

// errOutcomeUnknown is what an add-on hears when a call that changes something
// was sent to a frontend and no answer came: it may have run.
const errOutcomeUnknown = "a frontend took the call but did not answer in time, so it may have run; check agent.result or the person's conversation before you try again"

// errForwardRefused is the answer of a frontend to a call that names a
// delegation that is not the person's, or an agent that it does not name. The
// owner never sends one; a request that does is not served.
const errForwardRefused = "this frontend does not know a delegation of the person for this add-on and agent"

// addonRemoteOps is the owner's end of the forward: the agent runner, the
// conversations, the model call and the tool call of a process that runs
// none of them.
type addonRemoteOps struct {
	bus messaging.QueueRequester
}

var (
	_ hostops.AgentRunner      = addonRemoteOps{}
	_ hostops.AgentLimiter     = addonRemoteOps{}
	_ hostops.AgentScoper      = addonRemoteOps{}
	_ hostops.ConversationHost = addonRemoteOps{}
)

// call sends one operation to a frontend and decodes the answer into out. The
// deadline of ctx bounds the wait; without one the budget of the operation
// does.
//
// A call that changes something (mutating) is never sent twice: once the
// request was written, a failure of the wait leaves the outcome unknown and
// says so. A call that only reads fails with the error of the wait.
func (r addonRemoteOps) call(ctx context.Context, op, owner string, budget time.Duration, mutating bool, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	data, err := json.Marshal(hostOpRequest{Op: op, Owner: owner, Privacy: privacy.FromContext(ctx), Body: body})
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
		xlog.Warn("Add-on owner: a forwarded host operation got no answer", "op", op, "error", err)
		if mutating {
			return hostops.UnknownOutcome(errOutcomeUnknown)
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
	err := r.call(ctx, hostOpAgentStart, owner, hostOpShortTimeout, true, in, &id)
	return id, err
}

func (r addonRemoteOps) State(ctx context.Context, owner, delegation, run string) (hostops.AgentRunState, error) {
	var st hostops.AgentRunState
	err := r.call(ctx, hostOpAgentState, owner, hostOpShortTimeout, false, hostOpIDs{Delegation: delegation, RunID: run}, &st)
	return st, err
}

func (r addonRemoteOps) Tools(ctx context.Context, owner, delegation, agentID string) ([]contract.DelegationTool, error) {
	var out []contract.DelegationTool
	err := r.call(ctx, hostOpAgentTools, owner, hostOpShortTimeout, false, hostOpIDs{Delegation: delegation, AgentID: agentID}, &out)
	return out, err
}

func (r addonRemoteOps) AgentName(ctx context.Context, owner, agentID string) (string, bool, error) {
	var n hostOpName
	if err := r.call(ctx, hostOpAgentName, owner, hostOpShortTimeout, false, hostOpIDs{AgentID: agentID}, &n); err != nil {
		return "", false, err
	}
	return n.Name, n.Found, nil
}

// AgentRunsAtOnce is hostops.AgentLimiter: the limit of runs at once set on the
// agent, read by the frontend with its name.
func (r addonRemoteOps) AgentRunsAtOnce(ctx context.Context, owner, agentID string) (int, error) {
	var n hostOpName
	if err := r.call(ctx, hostOpAgentName, owner, hostOpShortTimeout, false, hostOpIDs{AgentID: agentID}, &n); err != nil {
		return 0, err
	}
	return n.RunsAtOnce, nil
}

// AgentLimit is hostops.AgentScoper: the frontend reads the saved agent.
func (r addonRemoteOps) AgentLimit(ctx context.Context, owner, agentID, addonID string) (*contract.AgentLimit, error) {
	var out hostOpLimit
	if err := r.call(ctx, hostOpAgentLimit, owner, hostOpShortTimeout, false, hostOpIDs{AgentID: agentID, AddonID: addonID}, &out); err != nil {
		return nil, err
	}
	if !contract.ValidAgentLimit(out.Limit) {
		return nil, contract.ErrAgentLimitInvalid
	}
	return out.Limit, nil
}

func (r addonRemoteOps) Going(ctx context.Context, owner, delegation string) (int, error) {
	var c hostOpCount
	err := r.call(ctx, hostOpAgentGoing, owner, hostOpShortTimeout, false, hostOpIDs{Delegation: delegation}, &c)
	return c.N, err
}

func (r addonRemoteOps) Place(ctx context.Context, owner, chatID string) (hostops.ConversationPlace, error) {
	var p hostops.ConversationPlace
	err := r.call(ctx, hostOpConvPlace, owner, hostOpShortTimeout, false, hostOpIDs{ChatID: chatID}, &p)
	return p, err
}

func (r addonRemoteOps) Post(ctx context.Context, owner string, in hostops.ConversationMessage) (bool, []contract.MessageFileResult, error) {
	var q hostOpQueued
	budget := hostOpShortTimeout
	if len(in.Files) > 0 {
		// The frontend reads each copy before it answers.
		budget = hostOpToolTimeout
	}
	err := r.call(ctx, hostOpConvPost, owner, budget, true, hostOpPost{In: in}, &q)
	return q.Queued, q.Files, err
}

// CallTool is DelegatedHost.CallTool.
func (r addonRemoteOps) CallTool(ctx context.Context, owner string, in hostops.ToolCall) (hostops.ToolOutcome, error) {
	var out hostops.ToolOutcome
	err := r.call(ctx, hostOpToolCall, owner, hostOpToolTimeout, false, in, &out)
	return out, err
}

// Chat is DelegatedHost.Chat. The body is the request of the chat route, and
// the answer its response.
func (r addonRemoteOps) Chat(ctx context.Context, owner string, body []byte) ([]byte, error) {
	var out json.RawMessage
	err := r.call(ctx, hostOpModelChat, owner, hostOpChatTimeout, false, json.RawMessage(body), &out)
	return out, err
}

// decodeHostOpError turns the error of the frontend back into the error that
// the same operation gives in a combined process.
func decodeHostOpError(e hostOpError) error {
	switch e.Kind {
	case hostOpKindUnknown:
		return hostops.UnknownOutcome(e.Message)
	case hostOpKindRefusal:
		return hostops.Refusal(e.Message)
	case hostOpKindNotFound:
		return hostops.ErrNotFound
	case hostOpKindGone:
		return hostops.ErrAgentGone
	case hostOpKindPaused:
		return hostops.ErrAgentPaused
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
	case errors.Is(err, hostops.ErrAgentPaused):
		return &hostOpError{Kind: hostOpKindPaused}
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
	case errors.Is(err, hostops.ErrOutcomeUnknown):
		return &hostOpError{Kind: hostOpKindUnknown, Message: strings.TrimSuffix(err.Error(), " ("+hostops.ErrOutcomeUnknown.Error()+")")}
	case errors.Is(err, hostops.ErrConflict):
		return &hostOpError{Kind: hostOpKindRefusal, Message: err.Error()}
	}
	xlog.Warn("Add-on host operation forwarded from the owner failed", "op", op, "error", err)
	return &hostOpError{Kind: hostOpKindInternal}
}

// startMemo remembers the runs that a forwarded start made, for a while, so
// that the same request of an add-on (its ID and operation ID) starts one run
// when it arrives twice at this frontend, also while the first is running. It
// is per frontend: a repeat that another frontend takes is not caught, and the
// owner says "outcome unknown" so that the add-on reads before it retries.
type startMemo struct {
	mu   sync.Mutex
	done map[string]memoRun
	once singleflight.Group
}

type memoRun struct {
	run string
	at  time.Time
}

const (
	startMemoTTL = 10 * time.Minute
	startMemoMax = 1024
)

func (m *startMemo) do(key string, now time.Time, start func() (string, error)) (string, error) {
	if key == "" {
		return start()
	}
	m.mu.Lock()
	for k, e := range m.done {
		if now.Sub(e.at) > startMemoTTL {
			delete(m.done, k)
		}
	}
	if e, ok := m.done[key]; ok {
		m.mu.Unlock()
		return e.run, nil
	}
	m.mu.Unlock()
	v, err, _ := m.once.Do(key, func() (any, error) {
		run, err := start()
		if err != nil {
			return "", err
		}
		m.mu.Lock()
		if m.done == nil {
			m.done = map[string]memoRun{}
		}
		if len(m.done) < startMemoMax {
			m.done[key] = memoRun{run: run, at: now}
		}
		m.mu.Unlock()
		return run, nil
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

// forwardedDelegation reads the delegation that a forwarded call names again,
// from the shared record, and checks that it is the person's and the add-on's.
// The owner checked it already; this frontend does not take that on trust.
func (a *Application) forwardedDelegation(ctx context.Context, owner, id, addonID string) (delegations.Delegation, error) {
	store, err := a.AddonDelegationsStore()
	if err != nil {
		return delegations.Delegation{}, err
	}
	d, ok, err := store.ByID(ctx, id)
	if err != nil {
		return delegations.Delegation{}, err
	}
	if !ok || id == "" || d.UserID != owner || (addonID != "" && d.AddonID != addonID) {
		return delegations.Delegation{}, hostops.Refusal(errForwardRefused)
	}
	return d, nil
}

// startRunHere starts a forwarded run: the delegation and the agent are
// checked again, the runs at once of the delegation are counted from the
// shared record under a lock of this frontend, and the same request starts one
// run. The runs an hour are counted on the owner, as for a combined process.
func (a *Application) startRunHere(ctx context.Context, owner string, in hostops.AgentRunStart) (string, error) {
	d, err := a.forwardedDelegation(ctx, owner, in.Delegation, in.AddonID)
	if err != nil {
		return "", err
	}
	if _, ok := d.AgentByID(in.AgentID); !ok {
		return "", hostops.Refusal(errForwardRefused)
	}
	key := ""
	if in.Key != "" {
		key = owner + "|" + in.Delegation + "|" + in.Key
	}
	return a.addonStarts.do(key, time.Now(), func() (string, error) {
		mu, _ := a.addonStartLocks.LoadOrStore(in.Delegation, &sync.Mutex{})
		lock := mu.(*sync.Mutex)
		lock.Lock()
		defer lock.Unlock()
		runner := addonAgentRunner{a: a}
		going, err := runner.Going(ctx, owner, in.Delegation)
		if err != nil {
			return "", hostops.Refusal("the runs of this add-on cannot be counted now; try again later")
		}
		if _, atOnce := a.addonRunLimits(); atOnce > 0 && going >= atOnce {
			return "", hostops.Refusal(fmt.Sprintf("at most %d agent runs at once; wait for one to end", atOnce))
		}
		return runner.Start(ctx, owner, in)
	})
}

// forwardedContext is the context a forwarded operation runs in: the level of
// the privacy of the call that the owner serves holds for all of it.
func forwardedContext(ctx context.Context, req hostOpRequest) context.Context {
	return privacy.WithLevel(ctx, req.Privacy)
}

// serveAddonHostOp answers one host operation that the add-on owner forwards.
// The person is the owner field, which the owner read from the delegation; the
// frontend reads the delegation again for every operation that names one.
func (a *Application) serveAddonHostOp(ctx context.Context, data []byte) hostOpReply {
	var req hostOpRequest
	if err := json.Unmarshal(data, &req); err != nil {
		return hostOpReply{Err: &hostOpError{Kind: hostOpKindBad, Message: "the request is not valid"}}
	}
	if req.Owner == "" {
		return hostOpReply{Err: &hostOpError{Kind: hostOpKindBad, Message: "the request names no owner"}}
	}
	ctx = forwardedContext(ctx, req)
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
			out, err = a.startRunHere(ctx, req.Owner, in)
		}
	case hostOpAgentState:
		if err = json.Unmarshal(req.Body, &ids); err == nil {
			if _, err = a.forwardedDelegation(ctx, req.Owner, ids.Delegation, ""); err == nil {
				out, err = runner.State(ctx, req.Owner, ids.Delegation, ids.RunID)
			}
		}
	case hostOpAgentTools:
		if err = json.Unmarshal(req.Body, &ids); err == nil {
			if _, err = a.forwardedDelegation(ctx, req.Owner, ids.Delegation, ""); err == nil {
				out, err = runner.Tools(ctx, req.Owner, ids.Delegation, ids.AgentID)
			}
		}
	case hostOpAgentName:
		if err = json.Unmarshal(req.Body, &ids); err == nil {
			name, found, nerr := runner.AgentName(ctx, req.Owner, ids.AgentID)
			n := hostOpName{Name: name, Found: found}
			if found && nerr == nil {
				n.RunsAtOnce, _ = runner.AgentRunsAtOnce(ctx, req.Owner, ids.AgentID)
			}
			out, err = n, nerr
		}
	case hostOpAgentLimit:
		if err = json.Unmarshal(req.Body, &ids); err == nil {
			var lim *contract.AgentLimit
			lim, err = runner.AgentLimit(ctx, req.Owner, ids.AgentID, ids.AddonID)
			out = hostOpLimit{Limit: lim}
		}
	case hostOpAgentGoing:
		if err = json.Unmarshal(req.Body, &ids); err == nil {
			if _, err = a.forwardedDelegation(ctx, req.Owner, ids.Delegation, ""); err == nil {
				var n int
				n, err = runner.Going(ctx, req.Owner, ids.Delegation)
				out = hostOpCount{N: n}
			}
		}
	case hostOpConvPlace:
		if err = json.Unmarshal(req.Body, &ids); err == nil {
			out, err = convs.Place(ctx, req.Owner, ids.ChatID)
		}
	case hostOpConvPost:
		var in hostOpPost
		if err = json.Unmarshal(req.Body, &in); err == nil {
			err = a.forwardedConversationsAllowed(ctx, req.Owner, in.In.AddonID)
		}
		if err == nil {
			var q hostOpQueued
			q.Queued, q.Files, err = convs.Post(ctx, req.Owner, in.In)
			out = q
		}
	case hostOpToolCall:
		var in hostops.ToolCall
		if err = json.Unmarshal(req.Body, &in); err == nil {
			var d delegations.Delegation
			d, err = a.forwardedDelegation(ctx, req.Owner, in.Delegation, in.AddonID)
			if err == nil {
				if _, ok := d.AgentByID(in.AgentID); !ok || !d.ToolCallsAllowed() {
					err = hostops.Refusal(errForwardRefused)
				}
			}
		}
		if err == nil {
			out, err = a.callAddonTool(ctx, req.Owner, in)
		}
	case hostOpModelChat:
		// The body names no delegation: the chat route checks the person's
		// account, feature, model list and quota, as for a combined process.
		svc := a.studioService
		if svc == nil {
			err = hostops.Refusal("the chats are off on this server")
			break
		}
		var raw []byte
		raw, err = svc.AddonChat(ctx, req.Owner, req.Body)
		out = json.RawMessage(raw)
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
	if len(body) > messaging.MaxBroadcastBytes-4096 {
		return hostOpReply{Err: &hostOpError{Kind: hostOpKindRefusal, Message: "the answer is too large to hand over from a frontend"}}
	}
	return hostOpReply{Body: body}
}

// forwardedConversationsAllowed checks that the person's delegation to the
// add-on lets it post into conversations.
func (a *Application) forwardedConversationsAllowed(ctx context.Context, owner, addonID string) error {
	store, err := a.AddonDelegationsStore()
	if err != nil {
		return err
	}
	d, ok, err := store.Get(ctx, owner, addonID)
	if err != nil {
		return err
	}
	if !ok || !d.ConversationsAllowed() {
		return hostops.Refusal(errForwardRefused)
	}
	return nil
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
