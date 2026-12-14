// SPDX-License-Identifier: MIT

// Package hostopsdemo is the reference add-on of the delegated host
// operations. It shows the whole cycle of an add-on that acts for a person
// when nobody is using it:
//
//  1. In a live request of the person (the tool "link"), it asks the host
//     which delegation the person made for it (delegation.get) and keeps the
//     ID. It never learns who the person is.
//  2. Later, with no request in progress (the tool "start" only wakes it),
//     it sends the person a message with two actions on the connection they
//     chose (connector.notify), waits for the answer (connector.actions),
//     and asks the model they chose to turn the answer into a small JSON
//     record with a tool definition and a JSON schema (model.chat).
//  3. The tool "run" starts a saved agent the person chose (agent.run), with
//     the add-on's input as data, and follows it to its end (agent.result).
//     The agent runs with the tools the person allowed. With several agents
//     it names one of those that delegation.get listed.
//  4. The tool "watch", which a model calls in a conversation, asks for a
//     handle of that conversation (conversation.get) and later, with no
//     request in progress, writes there (conversation.post).
//  5. The tool "peek" reads with one tool the person ticked, with no model
//     (tool.call).
//  6. The tool "tell" keeps one notification about an order in the person's
//     LocalAI inbox, updates it by its key and withdraws it (inbox.post).
//  7. The action "attach", which a model calls in a chat or in a run, takes a
//     file of that chat (workspace.export.chat) and sends it to the person
//     with a message (connector.notify with Files). The read "file" gives it
//     back to the page of the same person as a private file.
//  8. The tool "status" reports each step and every refusal of the host.
//
// Steps 4 to 7 are optional: the add-on first looks at what delegation.get
// says, so it still works on a host that has none of them.
//
// Its manifest also declares capabilities.delegation (feature level 27): text
// and an act grant it suggests for an agent that works for it, two agent roles
// ("worker" and "checker") and two purposes of its messages ("questions" and
// "results"). On a host that routes by them (DelegationView.SupportsPurposes)
// its question goes out as a "questions" message, to every connection the
// person chose for questions, and "run" may name a role in place of an agent.
//
// It also declares two tools for models, a read tool "orders" and an action
// "mark". An agent that the person gave this add-on, with those tools ticked,
// calls them in its unattended runs; "mark" and "attach" also need the
// act.addons grant of the agent.
package hostopsdemo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/hostclient"
	"github.com/mudler/LocalAI/pkg/addons/sdk/idle"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

// Host is the host operation channel.
type Host = hostclient.Doer

var _ Host = (*hostclient.Client)(nil)

// Status is what the tool "status" answers.
type Status struct {
	Delegation   string                      `json:"delegation"`
	Binding      *contract.DelegationBinding `json:"binding,omitempty"`
	Model        string                      `json:"model,omitempty"`
	Notification string                      `json:"notification,omitempty"`
	Buttons      bool                        `json:"buttons,omitempty"`
	Answer       *contract.ActionEvent       `json:"answer,omitempty"`
	Chat         *contract.ChatResult        `json:"chat,omitempty"`
	Agent        *contract.DelegationAgent   `json:"agent,omitempty"`
	// Agents are the delegated agents, nil on a host that does not list them.
	Agents []contract.DelegationAgentRef `json:"agents,omitempty"`
	// Purposes says that the host routes messages by purpose and runs an
	// agent by role.
	Purposes bool                     `json:"purposes,omitempty"`
	Run      *contract.AgentRunResult `json:"run,omitempty"`
	// Refusals are the host errors of the background cycle, as "op: code".
	Refusals []string `json:"refusals,omitempty"`
	Done     bool     `json:"done"`
	// Conversation is what conversation.get answered, Posted what
	// conversation.post did, and Peek what tool.call returned.
	Conversation *contract.ConversationView       `json:"conversation,omitempty"`
	Posted       *contract.ConversationPostResult `json:"posted,omitempty"`
	Peek         *contract.ToolCallResult         `json:"peek,omitempty"`
	// Told is what inbox.post did.
	Told *contract.InboxPostResult `json:"told,omitempty"`
	// Marked are the orders that the action "mark" handled.
	Marked []string `json:"marked,omitempty"`
}

// Runtime serves the tools.
type Runtime struct {
	idle.Runtime
	host Host
	wait time.Duration
	// data is the data directory of the add-on.
	data string

	mu      sync.Mutex
	st      Status
	running bool
	marked  []string
	// after is how long "watch" waits before it reports.
	after time.Duration
}

// New returns a runtime over host.
func New(host Host) *Runtime {
	return &Runtime{host: host, wait: 30 * time.Second, after: 2 * time.Second}
}

// Run is the whole behaviour of the executable.
func Run(args []string) int {
	return protocol.Run(args, func(s protocol.Startup) contract.Runtime { return New(hostclient.New(s)).WithData(s.DataDir) })
}

// backgroundID is a fresh operation ID: a call that answers no request.
func backgroundID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "bg" + hex.EncodeToString(b)
}

func (r *Runtime) Read(ctx context.Context, e contract.Envelope) (contract.Result, error) {
	var args struct {
		Tool       string `json:"tool"`
		Delegation string `json:"delegation"`
		Input      string `json:"input"`
		Post       bool   `json:"post"`
		AgentID    string `json:"agentId"`
		AgentRole  string `json:"agentRole"`
		Order      string `json:"order"`
		// Name and Arguments are the tool that "peek" calls.
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		// Failed and Withdraw change what "tell" says about the order.
		Failed   bool `json:"failed"`
		Withdraw bool `json:"withdraw"`
	}
	if json.Unmarshal(e.Request.Arguments, &args) != nil {
		return contract.Result{}, protocol.ErrBadRequest
	}
	switch args.Tool {
	case "link":
		v, err := hostclient.Delegation(ctx, r.host, e.Request.OperationID)
		if err != nil {
			return contract.Result{}, err
		}
		r.mu.Lock()
		r.st = Status{Delegation: v.Delegation, Binding: v.Binding, Model: v.Model, Agent: v.Agent, Agents: v.Agents, Purposes: v.SupportsPurposes()}
		r.mu.Unlock()
		return result(v)
	case "start":
		r.mu.Lock()
		if args.Delegation != "" {
			// Only to show the host's refusal of an ID the add-on made up or
			// took from somewhere else.
			r.st.Delegation = args.Delegation
		}
		if !r.running {
			r.running = true
			r.st.Done, r.st.Refusals, r.st.Answer, r.st.Chat, r.st.Notification = false, nil, nil, nil, ""
			go r.cycle(r.st.Delegation, r.st.Purposes)
		}
		r.mu.Unlock()
		return result(map[string]bool{"started": true})
	case "run":
		r.mu.Lock()
		if !r.running {
			r.running = true
			r.st.Done, r.st.Refusals, r.st.Run = false, nil, nil
			// With several agents the host needs to be told which; a host
			// that lists none is told nothing.
			agentID, role := args.AgentID, ""
			if args.AgentRole != "" && r.st.Purposes {
				// The host picks the agent the person gave the role.
				agentID, role = "", args.AgentRole
			} else if agentID == "" && len(r.st.Agents) > 1 {
				agentID = r.st.Agents[0].ID
			}
			go r.agentRun(r.st.Delegation, agentID, role, args.Input, args.Post)
		}
		r.mu.Unlock()
		return result(map[string]bool{"started": true})
	case "watch":
		return r.watch(ctx, e.Request.OperationID, args.Order)
	case "peek":
		return r.peek(ctx, e.Request.OperationID, args.Name, args.Arguments)
	case "tell":
		return r.tell(ctx, e.Request.OperationID, args.Order, args.Failed, args.Withdraw)
	case "status":
		r.mu.Lock()
		defer r.mu.Unlock()
		st := r.st
		st.Marked = r.marked
		return result(st)
	case "orders":
		return result(map[string][]string{"orders": {"A-1", "A-2"}})
	case "file":
		return r.file(e)
	}
	return contract.Result{}, protocol.ErrNotFound
}

// Act serves the action tools. The host calls it only for a caller it let act.
func (r *Runtime) Act(ctx context.Context, e contract.Envelope) (contract.Result, error) {
	var args struct {
		Tool  string `json:"tool"`
		Order string `json:"order"`
		Path  string `json:"path"`
	}
	if json.Unmarshal(e.Request.Arguments, &args) != nil {
		return contract.Result{}, protocol.ErrBadRequest
	}
	switch {
	case args.Tool == "attach" && args.Path != "":
		return r.attach(ctx, e, args.Path)
	case args.Tool == "mark" && args.Order != "":
		r.mu.Lock()
		defer r.mu.Unlock()
		r.marked = append(r.marked, args.Order)
		return result(map[string]string{"marked": args.Order})
	case args.Tool == "mark" || args.Tool == "attach":
		return contract.Result{}, protocol.ErrBadRequest
	}
	return contract.Result{}, protocol.ErrNotFound
}

func result(v any) (contract.Result, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return contract.Result{}, err
	}
	return contract.Result{Payload: b}, nil
}

func (r *Runtime) refused(op string, err error) {
	code := err.Error()
	if he := (*contract.HostError)(nil); errors.As(err, &he) {
		code = he.Code
	}
	r.mu.Lock()
	r.st.Refusals = append(r.st.Refusals, op+": "+code)
	r.mu.Unlock()
}

func (r *Runtime) finish() {
	r.mu.Lock()
	r.st.Done, r.running = true, false
	r.mu.Unlock()
}

// cycle runs with no request of the person in progress.
func (r *Runtime) cycle(delegation string, purposes bool) {
	defer r.finish()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	req := contract.NotifyRequest{
		Delegation: delegation,
		Text:       "The nightly report is ready. Publish it?",
		Actions:    []contract.MessageAction{{ID: "publish", Label: "Publish"}, {ID: "hold", Label: "Hold"}},
	}
	if purposes {
		// A question for the person: the host sends it to the connections
		// they chose for questions, or to their inbox.
		req.Purpose = "questions"
	}
	sent, err := hostclient.Notify(ctx, r.host, backgroundID(), req)
	if err != nil {
		r.refused(contract.ConnectorNotifyOp, err)
		return
	}
	r.mu.Lock()
	r.st.Notification, r.st.Buttons = sent.Notification, sent.Buttons
	r.mu.Unlock()

	var answer *contract.ActionEvent
	for until := time.Now().Add(r.wait); answer == nil && time.Now().Before(until); {
		var got contract.ActionsResult
		if err := r.host.Do(ctx, backgroundID(), contract.ConnectorActionsOp, contract.ActionsRequest{WaitSeconds: 2}, &got); err != nil {
			r.refused(contract.ConnectorActionsOp, err)
			return
		}
		for i := range got.Actions {
			if got.Actions[i].Notification == sent.Notification {
				answer = &got.Actions[i]
			}
		}
	}
	if answer == nil {
		r.refused(contract.ConnectorActionsOp, errors.New("no answer"))
		return
	}
	r.mu.Lock()
	r.st.Answer = answer
	r.mu.Unlock()

	tool := json.RawMessage(`{"type":"function","function":{"name":"record_decision","description":"Record the decision","parameters":{"type":"object","properties":{"decision":{"type":"string"}},"required":["decision"]}}}`)
	schema := json.RawMessage(`{"type":"json_schema","json_schema":{"name":"decision","schema":{"type":"object","properties":{"decision":{"type":"string","enum":["publish","hold"]}},"required":["decision"]}}}`)
	user, _ := json.Marshal(map[string]string{"role": "user", "content": "The person answered " + answer.Action + ". Record the decision."})
	var chat contract.ChatResult
	err = r.host.Do(ctx, backgroundID(), contract.ModelChatOp, contract.ChatRequest{
		Delegation:     delegation,
		Messages:       []json.RawMessage{json.RawMessage(`{"role":"system","content":"You record decisions."}`), user},
		Tools:          []json.RawMessage{tool},
		ResponseFormat: schema,
		MaxTokens:      200,
	}, &chat)
	if err != nil {
		r.refused(contract.ModelChatOp, err)
		return
	}
	r.mu.Lock()
	r.st.Chat = &chat
	r.mu.Unlock()

	// The answer is handled: acknowledge it, or the next read returns it
	// again. An add-on that stops before this gets the answer again, so the
	// work it does for an answer must be safe to repeat.
	if err := r.host.Do(ctx, backgroundID(), contract.ConnectorActionsOp, contract.ActionsRequest{Ack: []string{answer.Notification}}, &contract.ActionsResult{}); err != nil {
		r.refused(contract.ConnectorActionsOp, err)
	}
}

// agentRun runs one of the person's agents with no request of the person in progress
// and follows the run to its end. The input is data for the agent; the host
// tells the agent so.
func (r *Runtime) agentRun(delegation, agentID, role, input string, post bool) {
	defer r.finish()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	if input == "" {
		input = "Items: 3 new orders, 1 refund."
	}
	run, err := hostclient.RunAgent(ctx, r.host, backgroundID(), contract.AgentRunRequest{
		Delegation:  delegation,
		AgentID:     agentID,
		AgentRole:   role,
		Input:       input,
		Data:        json.RawMessage(`{"source":"reference add-on"}`),
		Post:        post,
		WaitSeconds: 5,
	})
	if err != nil {
		r.refused(contract.AgentRunOp, err)
		return
	}
	for run.Status == contract.AgentRunRunning {
		r.mu.Lock()
		got := run
		r.st.Run = &got
		r.mu.Unlock()
		if run, err = hostclient.AgentResult(ctx, r.host, backgroundID(), contract.AgentResultRequest{
			Delegation: delegation, Run: run.Run, WaitSeconds: contract.MaxAgentWait,
		}); err != nil {
			r.refused(contract.AgentResultOp, err)
			return
		}
	}
	r.mu.Lock()
	r.st.Run = &run
	r.mu.Unlock()
}

// watch runs inside a tool call of a conversation: only there can the add-on
// get a handle of it.
func (r *Runtime) watch(ctx context.Context, operationID, order string) (contract.Result, error) {
	d, err := hostclient.Delegation(ctx, r.host, operationID)
	if err != nil {
		return contract.Result{}, err
	}
	if !d.SupportsConversations() {
		return result(map[string]string{"watching": order, "report": "This server cannot post back; ask again later."})
	}
	v, err := hostclient.Conversation(ctx, r.host, operationID)
	if err != nil {
		return contract.Result{}, err
	}
	r.mu.Lock()
	r.st.Delegation, r.st.Conversation, r.st.Posted, r.st.Refusals = d.Delegation, &v, nil, nil
	r.mu.Unlock()
	if v.Conversation == "" {
		return result(map[string]string{"watching": order, "report": "I cannot post in this conversation: " + v.Reason})
	}
	if order == "" {
		order = "A-1"
	}
	// Keep the handle with the work that reports later.
	time.AfterFunc(r.after, func() { r.report(v.Delegation, v.Conversation, order) })
	return result(map[string]string{"watching": order, "report": "I will write here when it ships."})
}

// report runs with no request of the person in progress.
func (r *Runtime) report(delegation, conversation, order string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	posted, err := hostclient.PostToConversation(ctx, r.host, backgroundID(), contract.ConversationPostRequest{
		Delegation: delegation, Conversation: conversation,
		Text:    "Order " + order + " has shipped.",
		Actions: []contract.MessageAction{{ID: "mark", Label: "Mark handled"}},
	})
	if err != nil {
		// A "conflict" can pass, such as while the assistant is answering;
		// a real add-on tries again later.
		r.refused(contract.ConversationPostOp, err)
		return
	}
	r.mu.Lock()
	r.st.Posted = &posted
	r.mu.Unlock()
}

// peek reads with one ticked tool of the first delegated agent that has it.
func (r *Runtime) peek(ctx context.Context, operationID, name string, arguments json.RawMessage) (contract.Result, error) {
	d, err := hostclient.Delegation(ctx, r.host, operationID)
	if err != nil {
		return contract.Result{}, err
	}
	if !d.SupportsToolCalls() {
		return result(map[string]bool{"supported": false})
	}
	var agentID string
	for _, a := range d.Agents {
		if slices.ContainsFunc(a.Tools, func(t contract.DelegationTool) bool { return t.Name == name && t.ReadOnly }) {
			agentID = a.ID
			break
		}
	}
	got, err := hostclient.CallTool(ctx, r.host, backgroundID(), contract.ToolCallRequest{
		Delegation: d.Delegation, AgentID: agentID, Name: name, Arguments: arguments,
	})
	if err != nil {
		r.refused(contract.ToolCallOp, err)
		return contract.Result{}, err
	}
	r.mu.Lock()
	r.st.Peek = &got
	r.mu.Unlock()
	return result(got)
}

// tell keeps one notification for each order: the key makes a later call update
// it, and a change of status brings it to the person's eyes again. An add-on
// with pages of its own also sets Page, such as "orders/A-1"; this one has none.
// Here it runs in a request of the person to learn the delegation; the post
// itself needs only the stored delegation ID, at any later time.
func (r *Runtime) tell(ctx context.Context, operationID, order string, failed, withdraw bool) (contract.Result, error) {
	d, err := hostclient.Delegation(ctx, r.host, operationID)
	if err != nil {
		return contract.Result{}, err
	}
	if !d.SupportsInbox() || !*d.Inbox {
		return result(map[string]bool{"allowed": false})
	}
	if order == "" {
		order = "A-1"
	}
	req := contract.InboxPostRequest{Delegation: d.Delegation, Key: "order-" + order}
	switch {
	case withdraw:
		req.Withdraw = true
	case failed:
		req.Title, req.Status = "Order "+order+" could not be shipped", contract.InboxStatusFailed
		req.Body = "The carrier refused the parcel."
	default:
		req.Title = "Order " + order + " has shipped"
	}
	told, err := hostclient.PostToInbox(ctx, r.host, backgroundID(), req)
	if err != nil {
		r.refused(contract.InboxPostOp, err)
		return contract.Result{}, err
	}
	r.mu.Lock()
	r.st.Told = &told
	r.mu.Unlock()
	return result(told)
}
