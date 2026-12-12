// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// limitBackend records the limit that the context of each call carries, which
// is what the runtime client writes in the request.
type limitBackend struct {
	*actFake
	mu2    sync.Mutex
	limits map[string]*contract.AgentLimit
	seen   map[string]bool
}

func (b *limitBackend) note(op string, ctx context.Context) {
	b.mu2.Lock()
	defer b.mu2.Unlock()
	b.limits[op], b.seen[op] = nil, false
	if l, ok := contract.AgentLimitFrom(ctx); ok {
		b.limits[op], b.seen[op] = l, true
	}
}

func (b *limitBackend) Act(ctx context.Context, a contract.Actor, r contract.Request) (contract.Result, error) {
	b.note("act", ctx)
	return b.actFake.Act(ctx, a, r)
}

func (b *limitBackend) Dispatch(ctx context.Context, a contract.Actor, r contract.Request) (contract.Result, error) {
	b.note("read", ctx)
	return b.actFake.Dispatch(ctx, a, r)
}

func scopedNotesApp(scoped bool) apps.App {
	a := sandboxApp()
	a.ID, a.Name = "notes", "notes"
	if scoped {
		a.Resources = &contract.ResourceTools{Noun: "notebook", AgentScoped: true}
	}
	return a
}

var _ = Describe("The agent limit in the context of a call", func() {
	ctx := context.Background()
	build := func(scoped bool) (*limitBackend, *tools.ToolAdapter) {
		f := &actFake{fake: &fake{list: apps.List{Apps: []apps.App{scopedNotesApp(scoped)}}}, result: contract.Result{Payload: json.RawMessage(`{"ok":true}`)}}
		b := &limitBackend{actFake: f, limits: map[string]*contract.AgentLimit{}, seen: map[string]bool{}}
		return b, tools.NewChatToolAdapter(b)
	}
	act, read := tools.ToolName("notes", "bash"), tools.ToolName("notes", "status")
	listed := tools.ResourceLimit{"notes": {"r1": "write"}}
	limited := func(layers ...tools.ResourceLimit) context.Context {
		return tools.WithResourceLimits(ctx, tools.ResourceLimits{Layers: layers})
	}
	want := &contract.AgentLimit{Resources: []contract.AgentLimitEntry{{ResourceID: "r1", Mode: "write"}}}

	It("reaches an action tool although its resource is the chat", func() {
		b, a := build(true)
		_, err := a.ExecuteChat(limited(listed), member, tools.NewChatCall("bob", "conv1"), act, args(`{"command":"x"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(b.limits["act"]).To(Equal(want))
		Expect(b.acts[0].Request.ResourceID).NotTo(Equal("r1"))
	})
	It("reaches a read tool", func() {
		b, a := build(true)
		_, err := a.ExecuteChat(limited(listed), member, tools.NewChatCall("bob", "conv1"), read, args(`{}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(b.limits["read"]).To(Equal(want))
	})
	It("is a limit to nothing for an agent that lists nothing of an add-on that does not default to all", func() {
		b, a := build(true)
		_, err := a.ExecuteChat(limited(tools.ResourceLimit{}), member, tools.NewChatCall("bob", "conv1"), act, args(`{"command":"x"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(b.limits["act"]).NotTo(BeNil())
		Expect(b.limits["act"].Resources).To(BeEmpty())
	})
	It("is nil for a chat with no agent and for an open layer", func() {
		b, a := build(true)
		_, err := a.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), act, args(`{"command":"x"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(b.limits["act"]).To(BeNil())
		_, err = a.ExecuteChat(limited(tools.ResourceLimit{"notes": {tools.AllResources: "write"}}), member, tools.NewChatCall("bob", "conv1"), act, args(`{"command":"x"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(b.limits["act"]).To(BeNil())
	})
	It("sets nothing for an add-on that did not opt in", func() {
		b, a := build(false)
		_, err := a.ExecuteChat(limited(listed), member, tools.NewChatCall("bob", "conv1"), act, args(`{"command":"x"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(b.seen["act"]).To(BeFalse())
	})
	It("keeps a model-written argument named agentLimit out of the limit", func() {
		b, a := build(true)
		_, err := a.ExecuteChat(limited(listed), member, tools.NewChatCall("bob", "conv1"), act, args(`{"command":"x","agentLimit":{"resources":[{"resourceId":"r9","mode":"write"}]}}`))
		Expect(err).To(HaveOccurred(), "the schema has no such property")
		Expect(b.acts).To(BeEmpty())
	})
	It("refuses the call, and does not reach the add-on, when the limit has too many entries", func() {
		b, a := build(true)
		layer := tools.ResourceLimit{"notes": {}}
		for i := 0; i <= contract.MaxAgentLimitEntries; i++ {
			layer["notes"][fmt.Sprintf("r%03d", i)] = "read"
		}
		for name, in := range map[string]string{act: `{"command":"x"}`, read: `{}`} {
			res, err := a.ExecuteChat(limited(layer), member, tools.NewChatCall("bob", "conv1"), name, args(in))
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Kind).To(Equal(tools.ResultError))
			Expect(res.Code).To(Equal(tools.CodeAgentLimitInvalid))
		}
		Expect(b.acts).To(BeEmpty())
		Expect(b.seen).To(BeEmpty(), "a call that went out without the limit would be unlimited")
	})
})
