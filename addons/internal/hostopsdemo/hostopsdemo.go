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
//  3. The tool "run" starts the saved agent the person chose (agent.run),
//     with the add-on's input as data, and follows it to its end
//     (agent.result). The agent runs with the tools the person allowed.
//  4. The tool "status" reports each step and every refusal of the host.
package hostopsdemo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/hostclient"
	"github.com/mudler/LocalAI/pkg/addons/sdk/idle"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

// Host is the host operation channel.
type Host interface {
	Do(ctx context.Context, operationID, op string, args, out any) error
}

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
	Run          *contract.AgentRunResult    `json:"run,omitempty"`
	// Refusals are the host errors of the background cycle, as "op: code".
	Refusals []string `json:"refusals,omitempty"`
	Done     bool     `json:"done"`
}

// Runtime serves the three tools.
type Runtime struct {
	idle.Runtime
	host Host
	wait time.Duration

	mu      sync.Mutex
	st      Status
	running bool
}

// New returns a runtime over host.
func New(host Host) *Runtime { return &Runtime{host: host, wait: 30 * time.Second} }

// Run is the whole behaviour of the executable.
func Run(args []string) int {
	return protocol.Run(args, func(s protocol.Startup) contract.Runtime { return New(hostclient.New(s)) })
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
	}
	if json.Unmarshal(e.Request.Arguments, &args) != nil {
		return contract.Result{}, protocol.ErrBadRequest
	}
	switch args.Tool {
	case "link":
		var v contract.DelegationView
		if err := r.host.Do(ctx, e.Request.OperationID, contract.DelegationGetOp, nil, &v); err != nil {
			return contract.Result{}, err
		}
		r.mu.Lock()
		r.st = Status{Delegation: v.Delegation, Binding: v.Binding, Model: v.Model, Agent: v.Agent}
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
			go r.cycle(r.st.Delegation)
		}
		r.mu.Unlock()
		return result(map[string]bool{"started": true})
	case "run":
		r.mu.Lock()
		if !r.running {
			r.running = true
			r.st.Done, r.st.Refusals, r.st.Run = false, nil, nil
			go r.agentRun(r.st.Delegation, args.Input, args.Post)
		}
		r.mu.Unlock()
		return result(map[string]bool{"started": true})
	case "status":
		r.mu.Lock()
		defer r.mu.Unlock()
		return result(r.st)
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
func (r *Runtime) cycle(delegation string) {
	defer r.finish()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	var sent contract.NotifyResult
	err := r.host.Do(ctx, backgroundID(), contract.ConnectorNotifyOp, contract.NotifyRequest{
		Delegation: delegation,
		Text:       "The nightly report is ready. Publish it?",
		Actions:    []contract.MessageAction{{ID: "publish", Label: "Publish"}, {ID: "hold", Label: "Hold"}},
	}, &sent)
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

// agentRun runs the person's agent with no request of the person in progress
// and follows the run to its end. The input is data for the agent; the host
// tells the agent so.
func (r *Runtime) agentRun(delegation, input string, post bool) {
	defer r.finish()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	if input == "" {
		input = "Items: 3 new orders, 1 refund."
	}
	var run contract.AgentRunResult
	err := r.host.Do(ctx, backgroundID(), contract.AgentRunOp, contract.AgentRunRequest{
		Delegation:  delegation,
		Input:       input,
		Data:        json.RawMessage(`{"source":"reference add-on"}`),
		Post:        post,
		WaitSeconds: 5,
	}, &run)
	if err != nil {
		r.refused(contract.AgentRunOp, err)
		return
	}
	for run.Status == contract.AgentRunRunning {
		r.mu.Lock()
		got := run
		r.st.Run = &got
		r.mu.Unlock()
		if err := r.host.Do(ctx, backgroundID(), contract.AgentResultOp, contract.AgentResultRequest{
			Delegation: delegation, Run: run.Run, WaitSeconds: contract.MaxAgentWait,
		}, &run); err != nil {
			r.refused(contract.AgentResultOp, err)
			return
		}
	}
	r.mu.Lock()
	r.st.Run = &run
	r.mu.Unlock()
}
