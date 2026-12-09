// SPDX-License-Identifier: MIT
package hostopsdemo_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/addons/internal/hostopsdemo"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fakeHost answers the delegated operations as the host would for one
// delegation, and records the calls.
type fakeHost struct {
	mu     sync.Mutex
	calls  []string
	ops    map[string]string
	refuse string
	acks   [][]string
	polls  int
	run    contract.AgentRunRequest
	agents []contract.DelegationAgentRef
	// older leaves out what a host before the conversation and tool call
	// operations does not send; noHandle is the reason of an empty handle.
	older    bool
	purposes bool
	notify   contract.NotifyRequest
	noHandle string
	post     contract.ConversationPostRequest
	call     contract.ToolCallRequest
	told     []contract.InboxPostRequest
}

func (h *fakeHost) Do(_ context.Context, opID, op string, args, out any) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, op)
	if h.ops == nil {
		h.ops = map[string]string{}
	}
	h.ops[op] = opID
	if op == h.refuse {
		return &contract.HostError{Code: contract.HostScope, Message: "not allowed"}
	}
	var res any
	switch op {
	case contract.ConversationGetOp:
		res = contract.ConversationView{Delegation: "dlg_aaaaaaaaaaaaaaaaaaaa", Conversation: "cnv_aaaaaaaaaaaaaaaaaaaa"}
		if h.noHandle != "" {
			res = contract.ConversationView{Delegation: "dlg_aaaaaaaaaaaaaaaaaaaa", Reason: h.noHandle}
		}
	case contract.ConversationPostOp:
		b, _ := json.Marshal(args)
		_ = json.Unmarshal(b, &h.post)
		if err := h.post.Validate(); err != nil {
			return &contract.HostError{Code: contract.HostBadRequest, Message: err.Error()}
		}
		res = contract.ConversationPostResult{Delegation: h.post.Delegation, Notification: "n2"}
	case contract.ToolCallOp:
		b, _ := json.Marshal(args)
		_ = json.Unmarshal(b, &h.call)
		if err := h.call.Validate(); err != nil {
			return &contract.HostError{Code: contract.HostBadRequest, Message: err.Error()}
		}
		res = contract.ToolCallResult{Delegation: h.call.Delegation, Name: h.call.Name, OK: true, Output: "two orders"}
	case contract.InboxPostOp:
		var req contract.InboxPostRequest
		b, _ := json.Marshal(args)
		_ = json.Unmarshal(b, &req)
		if err := req.Validate(); err != nil {
			return &contract.HostError{Code: contract.HostBadRequest, Message: err.Error()}
		}
		h.told = append(h.told, req)
		res = contract.InboxPostResult{Delegation: req.Delegation, Outcome: contract.InboxCreated}
	case contract.DelegationGetOp:
		var on *bool
		if !h.older {
			on = new(true)
		}
		v := contract.DelegationView{ToolCalls: on, Conversations: on, Inbox: on, Delegation: "dlg_aaaaaaaaaaaaaaaaaaaa", Binding: &contract.DelegationBinding{Kind: "chatapp", Name: "Phone"}, Model: "m1", Agents: h.agents}
		if h.purposes {
			v.Connections = []contract.DelegationConnection{{Kind: "chatapp", Name: "Phone", Purposes: []string{"questions"}}}
		}
		res = v
	case contract.ConnectorNotifyOp:
		b, _ := json.Marshal(args)
		_ = json.Unmarshal(b, &h.notify)
		if err := h.notify.Validate(); err != nil {
			return &contract.HostError{Code: contract.HostBadRequest, Message: err.Error()}
		}
		res = contract.NotifyResult{Delegation: "dlg_aaaaaaaaaaaaaaaaaaaa", Notification: "n1"}
	case contract.ConnectorActionsOp:
		var req contract.ActionsRequest
		b, _ := json.Marshal(args)
		_ = json.Unmarshal(b, &req)
		h.acks = append(h.acks, req.Ack)
		res = contract.ActionsResult{Actions: []contract.ActionEvent{{Notification: "n1", Action: "hold", Via: "button"}}}
	case contract.ModelChatOp:
		var req contract.ChatRequest
		b, _ := json.Marshal(args)
		_ = json.Unmarshal(b, &req)
		if err := req.Validate(); err != nil {
			return &contract.HostError{Code: contract.HostBadRequest, Message: err.Error()}
		}
		res = contract.ChatResult{Model: "m1", Message: json.RawMessage(`{"role":"assistant","content":"{\"decision\":\"hold\"}"}`), FinishReason: "stop"}
	case contract.AgentRunOp:
		b, _ := json.Marshal(args)
		_ = json.Unmarshal(b, &h.run)
		if err := h.run.Validate(); err != nil {
			return &contract.HostError{Code: contract.HostBadRequest, Message: err.Error()}
		}
		res = contract.AgentRunResult{Delegation: h.run.Delegation, Run: "r1", Agent: "Researcher", Status: contract.AgentRunRunning}
	case contract.AgentResultOp:
		var req contract.AgentResultRequest
		b, _ := json.Marshal(args)
		_ = json.Unmarshal(b, &req)
		if err := req.Validate(); err != nil || req.Run != "r1" {
			return &contract.HostError{Code: contract.HostBadRequest, Message: "run"}
		}
		h.polls++
		res = contract.AgentRunResult{Delegation: req.Delegation, Run: "r1", Agent: "Researcher", Status: contract.AgentRunRunning}
		if h.polls >= 2 {
			res = contract.AgentRunResult{Delegation: req.Delegation, Run: "r1", Agent: "Researcher", Status: contract.AgentRunDone, Reply: "4 items"}
		}
	}
	b, _ := json.Marshal(res)
	return json.Unmarshal(b, out)
}

func read(r *hostopsdemo.Runtime, tool string, args map[string]any) map[string]any {
	if args == nil {
		args = map[string]any{}
	}
	args["tool"] = tool
	raw, _ := json.Marshal(args)
	res, err := r.Read(context.Background(), contract.Envelope{Request: contract.Request{OperationID: "live-1", Arguments: raw}})
	Expect(err).NotTo(HaveOccurred())
	var out map[string]any
	Expect(json.Unmarshal(res.Payload, &out)).To(Succeed())
	return out
}

func done(r *hostopsdemo.Runtime) map[string]any {
	var st map[string]any
	Eventually(func() bool { st = read(r, "status", nil); return st["done"] == true }, 5*time.Second, 10*time.Millisecond).Should(BeTrue())
	return st
}

var _ = Describe("the reference add-on of the delegated host operations", func() {
	It("links in a live request, then runs the cycle with background operation IDs", func() {
		h := &fakeHost{}
		r := hostopsdemo.New(h)
		v := read(r, "link", nil)
		Expect(v["delegation"]).To(Equal("dlg_aaaaaaaaaaaaaaaaaaaa"))
		Expect(h.ops[contract.DelegationGetOp]).To(Equal("live-1"))

		read(r, "start", nil)
		st := done(r)
		Expect(st["refusals"]).To(BeNil())
		Expect(st["chat"]).NotTo(BeNil())
		Expect(h.calls).To(Equal([]string{contract.DelegationGetOp, contract.ConnectorNotifyOp, contract.ConnectorActionsOp, contract.ModelChatOp, contract.ConnectorActionsOp}))
		// The answer is acknowledged only after the work it asked for.
		Expect(h.acks).To(Equal([][]string{nil, {"n1"}}))
		for _, op := range []string{contract.ConnectorNotifyOp, contract.ConnectorActionsOp, contract.ModelChatOp} {
			Expect(strings.HasPrefix(h.ops[op], "bg")).To(BeTrue(), op)
		}
	})

	It("reports a refusal of the host and stops", func() {
		h := &fakeHost{refuse: contract.ConnectorNotifyOp}
		r := hostopsdemo.New(h)
		read(r, "start", map[string]any{"delegation": "dlg_bbbbbbbbbbbbbbbbbbbb"})
		st := done(r)
		Expect(st["refusals"]).To(Equal([]any{"connector.notify: " + contract.HostScope}))
		Expect(h.calls).To(Equal([]string{contract.ConnectorNotifyOp}))
	})

	It("runs the person's agent in the background and follows it to its end", func() {
		h := &fakeHost{}
		r := hostopsdemo.New(h)
		read(r, "link", nil)
		read(r, "run", map[string]any{"input": "two orders", "post": true})
		st := done(r)
		Expect(st["refusals"]).To(BeNil())
		run := st["run"].(map[string]any)
		Expect(run["status"]).To(Equal(contract.AgentRunDone))
		Expect(run["reply"]).To(Equal("4 items"))
		Expect(h.calls).To(Equal([]string{contract.DelegationGetOp, contract.AgentRunOp, contract.AgentResultOp, contract.AgentResultOp}))
		Expect(h.run.Delegation).To(Equal("dlg_aaaaaaaaaaaaaaaaaaaa"))
		Expect(h.run.Input).To(Equal("two orders"))
		Expect(h.run.Post).To(BeTrue())
		Expect(strings.HasPrefix(h.ops[contract.AgentRunOp], "bg")).To(BeTrue())
	})

	DescribeTable("names an agent only when the host listed several",
		func(agents []contract.DelegationAgentRef, args map[string]any, want string) {
			h := &fakeHost{agents: agents}
			r := hostopsdemo.New(h)
			read(r, "link", nil)
			read(r, "run", args)
			done(r)
			Expect(h.run.AgentID).To(Equal(want))
		},
		Entry("an older host lists none", nil, nil, ""),
		Entry("one agent", []contract.DelegationAgentRef{{ID: "a1", Name: "A"}}, nil, ""),
		Entry("several agents", []contract.DelegationAgentRef{{ID: "a1", Name: "A"}, {ID: "a2", Name: "B"}}, nil, "a1"),
		Entry("the one asked for", []contract.DelegationAgentRef{{ID: "a1", Name: "A"}, {ID: "a2", Name: "B"}}, map[string]any{"agentId": "a2"}, "a2"),
	)

	It("asks a question by its purpose and runs an agent by its role on a host that routes them", func() {
		h := &fakeHost{purposes: true, agents: []contract.DelegationAgentRef{{ID: "a1", Name: "A", Roles: []string{"checker"}}, {ID: "a2", Name: "B", Roles: []string{"worker"}}}}
		r := hostopsdemo.New(h)
		Expect(read(r, "link", nil)["connections"]).NotTo(BeNil())
		Expect(read(r, "status", nil)["purposes"]).To(Equal(true))
		read(r, "start", nil)
		done(r)
		Expect(h.notify.Purpose).To(Equal("questions"))
		read(r, "run", map[string]any{"agentRole": "worker"})
		done(r)
		Expect(h.run.AgentRole).To(Equal("worker"))
		Expect(h.run.AgentID).To(BeEmpty(), "the host picks the agent of the role")
	})

	It("sends no purpose and no role to a host that does not route them", func() {
		h := &fakeHost{agents: []contract.DelegationAgentRef{{ID: "a1", Name: "A"}, {ID: "a2", Name: "B"}}}
		r := hostopsdemo.New(h)
		read(r, "link", nil)
		read(r, "start", nil)
		done(r)
		Expect(h.notify.Purpose).To(BeEmpty())
		read(r, "run", map[string]any{"agentRole": "worker"})
		done(r)
		Expect(h.run.AgentRole).To(BeEmpty())
		Expect(h.run.AgentID).To(Equal("a1"))
	})

	It("reports a refused agent run", func() {
		h := &fakeHost{refuse: contract.AgentRunOp}
		r := hostopsdemo.New(h)
		read(r, "run", nil)
		st := done(r)
		Expect(st["refusals"]).To(Equal([]any{"agent.run: " + contract.HostScope}))
	})

	It("asks for the conversation inside the call and writes there later", func() {
		h := &fakeHost{}
		r := hostopsdemo.New(h)
		Expect(read(r, "watch", map[string]any{"order": "A-2"})["report"]).To(ContainSubstring("I will write here"))
		Eventually(func() any { return read(r, "status", nil)["posted"] }, 10*time.Second).ShouldNot(BeNil())
		Expect(h.post.Conversation).To(Equal("cnv_aaaaaaaaaaaaaaaaaaaa"))
		Expect(h.post.Text).To(Equal("Order A-2 has shipped."))
		Expect(strings.HasPrefix(h.ops[contract.ConversationGetOp], "bg")).To(BeFalse(), "inside the call")
		Expect(strings.HasPrefix(h.ops[contract.ConversationPostOp], "bg")).To(BeTrue(), "with no request")
	})

	DescribeTable("does not post where it cannot",
		func(h *fakeHost, calls []string) {
			r := hostopsdemo.New(h)
			read(r, "watch", nil)
			Consistently(func() any { return read(r, "status", nil)["posted"] }, 3*time.Second, 200*time.Millisecond).Should(BeNil())
			Expect(h.calls).To(Equal(calls))
		},
		Entry("an older host", &fakeHost{older: true}, []string{contract.DelegationGetOp}),
		Entry("a shared conversation", &fakeHost{noHandle: contract.ConversationShared}, []string{contract.DelegationGetOp, contract.ConversationGetOp}),
	)

	It("reads with a ticked tool of the agent that has it", func() {
		h := &fakeHost{agents: []contract.DelegationAgentRef{
			{ID: "a1", Name: "A", Tools: []contract.DelegationTool{{Name: "find"}}},
			{ID: "a2", Name: "B", Tools: []contract.DelegationTool{{Name: "find", ReadOnly: true}}},
		}}
		r := hostopsdemo.New(h)
		Expect(read(r, "peek", map[string]any{"name": "find", "arguments": map[string]any{"q": "x"}})["output"]).To(Equal("two orders"))
		Expect(h.call.AgentID).To(Equal("a2"))
		Expect(h.call.Arguments).To(MatchJSON(`{"q":"x"}`))
	})

	It("calls no tool on an older host, and reports a refused call", func() {
		old := &fakeHost{older: true}
		Expect(read(hostopsdemo.New(old), "peek", map[string]any{"name": "find"})["supported"]).To(BeFalse())
		Expect(old.calls).To(Equal([]string{contract.DelegationGetOp}))

		r := hostopsdemo.New(&fakeHost{refuse: contract.ToolCallOp})
		_, err := r.Read(context.Background(), contract.Envelope{Request: contract.Request{OperationID: "op", Arguments: json.RawMessage(`{"tool":"peek","name":"find"}`)}})
		Expect(err).To(HaveOccurred())
		Expect(read(r, "status", nil)["refusals"]).To(Equal([]any{"tool.call: " + contract.HostScope}))
	})

	It("keeps one notification about an order, by its key", func() {
		h := &fakeHost{}
		r := hostopsdemo.New(h)
		Expect(read(r, "tell", map[string]any{"order": "A-2"})["outcome"]).To(Equal(contract.InboxCreated))
		read(r, "tell", map[string]any{"order": "A-2", "failed": true})
		read(r, "tell", map[string]any{"order": "A-2", "withdraw": true})
		Expect(h.told).To(HaveLen(3))
		for _, req := range h.told {
			Expect(req.Key).To(Equal("order-A-2"))
		}
		Expect(h.told[1].Status).To(Equal(contract.InboxStatusFailed))
		Expect(h.told[2].Withdraw).To(BeTrue())

		old := &fakeHost{older: true}
		Expect(read(hostopsdemo.New(old), "tell", nil)["allowed"]).To(BeFalse())
		Expect(old.calls).To(Equal([]string{contract.DelegationGetOp}))
	})

	It("serves its tools for models: it lists the orders and marks one", func() {
		r := hostopsdemo.New(&fakeHost{})
		Expect(read(r, "orders", nil)["orders"]).To(Equal([]any{"A-1", "A-2"}))
		_, err := r.Act(context.Background(), contract.Envelope{Request: contract.Request{Arguments: json.RawMessage(`{"tool":"mark","order":"A-1"}`)}})
		Expect(err).NotTo(HaveOccurred())
		Expect(read(r, "status", nil)["marked"]).To(Equal([]any{"A-1"}))
		_, err = r.Act(context.Background(), contract.Envelope{Request: contract.Request{Arguments: json.RawMessage(`{"tool":"orders","order":"A-1"}`)}})
		Expect(err).To(HaveOccurred())
	})

	It("ships a manifest the host accepts", func() {
		raw, err := os.ReadFile("manifest.json")
		Expect(err).NotTo(HaveOccurred())
		var m contract.Manifest
		Expect(json.Unmarshal(raw, &m)).To(Succeed())
		Expect(contract.ValidateManifest(m, contract.HostCompatibility{Host: contract.HostVersion, API: contract.HostAPIVersion, Protocol: contract.HostProtocolVersion, SDK: contract.HostSDKVersion, DataFormat: contract.HostDataFormatVersion, FeatureLevel: contract.HostFeatureLevel, OS: "linux", Arch: "amd64"})).To(Succeed())
	})

	It("answers an unknown tool as not found", func() {
		r := hostopsdemo.New(&fakeHost{})
		_, err := r.Read(context.Background(), contract.Envelope{Request: contract.Request{Arguments: json.RawMessage(`{"tool":"other"}`)}})
		Expect(err).To(HaveOccurred())
	})
})
