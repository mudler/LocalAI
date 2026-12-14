package studio_test

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// A sub-agent of a messaging chat acts for the same sender as its parent, so
// what the sender may not do in the chat, they may not do through a sub-agent.
var _ = Describe("the sender's limits in a sub-agent of a connector chat", func() {
	const (
		write = "addon__tracker__create-issue"
		saved = `{"task":"child task","agent":"worker","wait":true}`
		plain = `{"task":"child task","wait":true}`
	)
	ctx := context.Background()
	now := time.Now()
	full := connectors.Binding{
		ID: "b1", Kind: "telegram", AgentID: "front",
		Caps:   []string{contract.CapToolsWrite, contract.CapLoopsWait, contract.CapLoopsStart},
		Paired: []connectors.PairedSender{{SenderID: "PAIRED", At: now.Add(-time.Hour)}},
	}
	none := full
	none.Caps = nil

	var (
		sh    *loopShared
		store agents.Store
		fa    *fakeAddons
		spawn string
	)
	script := func(_ workspace.Actor, text string) []studiotest.ToolStep {
		// A note for the model may come in front of the message.
		switch {
		case strings.HasSuffix(text, "go"):
			return []studiotest.ToolStep{{Tool: "spawn_agent", Args: spawn}, {Say: "done"}}
		case strings.HasSuffix(text, "child task"), strings.HasSuffix(text, "again"):
			return []studiotest.ToolStep{{Tool: write, Args: `{}`}, {Say: "child done"}}
		}
		return []studiotest.ToolStep{{Say: "ok"}}
	}
	rig := func() *loopRig {
		return sh.rig(script, studio.LoopOptions{}, func(d *studio.Deps) { d.Agents, d.AddonTools = store, fa })
	}

	BeforeEach(func() {
		sh = newLoopShared()
		var err error
		store, err = agents.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		fa = &fakeAddons{tools: map[string][]studio.AddonTool{alice: {{
			Name: write, AddonID: "tracker", Tool: "create-issue", Description: "opens an issue",
			Schema: json.RawMessage(`{"type":"object"}`), Permission: contract.CapToolsWrite,
		}}}}
		for _, ag := range []agents.Agent{
			{ID: "front", Name: "front", Model: "m", Addons: []string{"tracker"}, Builtins: []string{builtins.GrantSavedAgents}, BuiltinsOn: []string{builtins.GroupSavedAgents}},
			{ID: "worker", Name: "worker", Model: "m", Addons: []string{"tracker"}},
		} {
			ag.Principal = alice
			Expect(store.Put(ctx, ag)).To(Succeed())
		}
	})

	connectorChat := func(r *loopRig) string {
		rec, err := r.svc.CreateAs(ctx, alice, studio.CreateInput{Model: "m", AgentID: "front"}, studio.Origin{Kind: session.OriginConnector, ID: "b1"})
		Expect(err).NotTo(HaveOccurred())
		return rec.ID
	}
	// run sends the message that spawns and returns the sub-agent's chat.
	run := func(r *loopRig, parent, args string) string {
		spawn = args
		sent(r.svc, alice, parent, "go")
		idle(r.svc, alice, parent)
		kids, err := sh.chats.ListChildren(ctx, alice, parent)
		Expect(err).NotTo(HaveOccurred())
		Expect(kids).To(HaveLen(1), "spawn: %+v", r.h.ResultsFor("spawn_agent"))
		return kids[0].ID
	}
	again := func(r *loopRig, child string) []string {
		Expect(r.svc.WakeForTest(ctx, alice, child, "again")).To(Succeed())
		idle(r.svc, alice, child)
		return r.h.ToolNames(child)
	}
	writes := func() int {
		fa.mu.Lock()
		defer fa.mu.Unlock()
		n := 0
		for _, c := range fa.calls {
			if strings.Contains(c, write) {
				n++
			}
		}
		return n
	}
	loopTools := []string{"start_loop", "wait_for"}

	// A saved agent started from a messaging chat is a handover job, which
	// only the owner's own accounts may start (handover_test.go has what a
	// job's worker holds).
	DescribeTable("starts no saved agent for a sender who is not marked as the owner",
		func(b connectors.Binding, sender string) {
			r := rig()
			parent := connectorChat(r)
			r.svc.HoldSenderForTest(parent, b, sender, false, now)
			spawn = saved
			sent(r.svc, alice, parent, "go")
			idle(r.svc, alice, parent)
			res := r.h.ResultsFor("spawn_agent")
			Expect(res).To(HaveLen(1))
			Expect(res[0].Err).To(MatchError(studio.ErrHandoverNotYours))
			Expect(sh.chats.ListChildren(ctx, alice, parent)).To(BeEmpty())
			Expect(writes()).To(BeZero())
		},
		Entry("a stranger", none, "STRANGER"),
		Entry("a paired sender with every permission", full, "PAIRED"),
	)

	Describe("started as a plain sub-agent", func() {
		It("holds back what the sender does not hold", func() {
			r := rig()
			parent := connectorChat(r)
			r.svc.HoldSenderForTest(parent, none, "STRANGER", false, now)
			child := run(r, parent, plain)
			Expect(r.h.ToolNames(parent)).NotTo(ContainElement(write))
			Expect(r.h.ToolNames(child)).NotTo(ContainElement(write))
			for _, n := range loopTools {
				Expect(r.h.ToolNames(child)).NotTo(ContainElement(n))
			}
			Expect(writes()).To(BeZero())
		})

		It("gives what the sender does hold", func() {
			r := rig()
			parent := connectorChat(r)
			r.svc.HoldSenderForTest(parent, full, "PAIRED", false, now)
			child := run(r, parent, plain)
			Expect(r.h.ToolNames(child)).To(ContainElements(append([]string{write}, loopTools...)))
			Expect(writes()).To(Equal(1))
		})

		It("holds nothing once the sender's turn is over", func() {
			r := rig()
			parent := connectorChat(r)
			r.svc.HoldSenderForTest(parent, full, "PAIRED", false, now)
			child := run(r, parent, plain)
			r.svc.ReleaseSenderForTest(parent)
			names := again(r, child)
			for _, n := range loopTools {
				Expect(names).NotTo(ContainElement(n))
			}
			Expect(writes()).To(Equal(1), "only the turn of the sender wrote")
		})

		It("holds nothing after a restart or on another frontend", func() {
			r := rig()
			parent := connectorChat(r)
			r.svc.HoldSenderForTest(parent, full, "PAIRED", false, now)
			child := run(r, parent, plain)

			other := rig()
			names := again(other, child)
			for _, n := range loopTools {
				Expect(names).NotTo(ContainElement(n))
			}
			Expect(writes()).To(Equal(1))

			// The loop tools are the sub-agent's own: a sender of the
			// parent chat on this process does not give them back.
			other.svc.HoldSenderForTest(parent, full, "PAIRED", false, now)
			names = again(other, child)
			for _, n := range loopTools {
				Expect(names).NotTo(ContainElement(n))
			}
		})

		It("follows a later sender of the chat who holds less", func() {
			r := rig()
			parent := connectorChat(r)
			r.svc.HoldSenderForTest(parent, full, "PAIRED", false, now)
			child := run(r, parent, plain)
			r.svc.HoldSenderForTest(parent, none, "STRANGER", false, now)
			names := again(r, child)
			for _, n := range loopTools {
				Expect(names).NotTo(ContainElement(n))
			}
			Expect(writes()).To(Equal(1))
		})

		It("gains nothing from a later sender who holds more", func() {
			r := rig()
			parent := connectorChat(r)
			r.svc.HoldSenderForTest(parent, none, "STRANGER", false, now)
			child := run(r, parent, plain)
			r.svc.HoldSenderForTest(parent, full, "PAIRED", false, now)
			names := again(r, child)
			for _, n := range loopTools {
				Expect(names).NotTo(ContainElement(n))
			}
			Expect(writes()).To(BeZero())
		})
	})

	for _, kind := range []struct{ name, args string }{{"a saved agent", saved}, {"a plain sub-agent", plain}} {
		It("leaves "+kind.name+" of the owner's own chat as before", func() {
			r := rig()
			rec, err := r.svc.Create(ctx, alice, studio.CreateInput{Model: "m", AgentID: "front"})
			Expect(err).NotTo(HaveOccurred())
			child := run(r, rec.ID, kind.args)
			Expect(r.h.ToolNames(child)).To(ContainElements(append([]string{write}, loopTools...)))
			Expect(writes()).To(Equal(1))
		})
	}
})
