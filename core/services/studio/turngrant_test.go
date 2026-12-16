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
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// What the sender of a messaging chat may do belongs to the turn of their
// message: it ends with the turn, and nothing else runs with it.
var _ = Describe("the grant of a turn of a messaging chat", func() {
	ctx := context.Background()

	var (
		svc  *studio.Service
		h    *studiotest.ToolHarness
		fm   *fakeMCP
		chat string
	)
	setup := func(script func(text string) []studiotest.ToolStep) {
		GinkgoHelper()
		fm = newFakeServerMCP()
		svc, h = newToolService(func(_ workspace.Actor, text string) []studiotest.ToolStep { return script(text) },
			mcpDeps(newFakeMCPConnectors(), fm), func(d *studio.Deps) {
				as, err := agents.NewJSON("")
				Expect(err).NotTo(HaveOccurred())
				d.Agents, d.ClientTools = as, newFakeClientTools()
			})
		saved, err := svc.SaveAgent(ctx, alice, agents.Agent{Name: "Bot", Model: "m", MCPServers: []string{"crm"}})
		Expect(err).NotTo(HaveOccurred())
		rec, err := svc.CreateAs(ctx, alice, studio.CreateInput{Model: "m", AgentID: saved.ID}, studio.Origin{Kind: session.OriginConnector, ID: "x"})
		Expect(err).NotTo(HaveOccurred())
		chat = rec.ID
	}
	// from is the start that a frontend sends to a chat worker for a message of
	// a sender who may ask for changes.
	from := func(sender, text string) workerctl.ChatStartReply {
		GinkgoHelper()
		reply := svc.ServeStart(ctx, workerctl.ChatStartRequest{Principal: svc.Principal(alice), ChatID: chat, Text: text,
			Grant: &workerctl.ChatGrant{Binding: "x", Kind: "chatty", Senders: []string{sender}, Caps: []string{contract.CapToolsWrite}, Sender: studio.SenderListed}})
		Expect(reply.Error).To(BeEmpty())
		return reply
	}
	held := func() bool {
		ok, _ := svc.TurnAllowForTest(chat, contract.CapToolsWrite)
		return ok
	}
	calls := func() int {
		fm.mu.Lock()
		defer fm.mu.Unlock()
		return len(fm.calls)
	}
	waiting := func(part string) bool {
		list, err := svc.Pending(ctx, alice, chat)
		if err != nil {
			return false
		}
		for _, p := range list {
			if strings.Contains(p.Text, part) {
				return true
			}
		}
		return false
	}
	await := func(part string) {
		for range 2000 {
			if waiting(part) {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	// results are the outcomes of the calls of the MCP tool in the chat, in
	// order, as the model saw them.
	results := func() []string {
		var out []string
		for _, r := range h.ResultsFor(mcpServerTool) {
			if r.Chat == chat {
				out = append(out, said(r))
			}
		}
		return out
	}
	finished := func(n int) {
		GinkgoHelper()
		until("the calls of the tool", func() bool { return len(results()) == n })
		idle(svc, alice, chat)
	}

	call := []studiotest.ToolStep{{Tool: mcpServerTool, Args: `{}`}, {Say: "done"}}
	spawn := []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"task":"slow","wait":false}`}, {Say: "started"}}

	DescribeTable("decides on a chat worker whether a turn has the LocalAI tools",
		func(caps []string, has bool) {
			setup(func(string) []studiotest.ToolStep { return []studiotest.ToolStep{{Say: "done"}} })
			reply := svc.ServeStart(ctx, workerctl.ChatStartRequest{Principal: svc.Principal(alice), ChatID: chat, Text: "go",
				Grant: &workerctl.ChatGrant{Binding: "x", Kind: "chatty", Senders: []string{"1"}, Caps: caps, Sender: studio.SenderListed}})
			Expect(reply.Error).To(BeEmpty())
			until("the turn", func() bool { return len(h.ToolNames(chat)) > 0 })
			idle(svc, alice, chat)
			if has {
				Expect(h.ToolNames(chat)).To(ContainElements(clientNames()))
				return
			}
			for _, name := range clientNames() {
				Expect(h.ToolNames(chat)).NotTo(ContainElement(name))
			}
		},
		Entry("a sender who may ask for changes", []string{contract.CapToolsWrite}, true),
		Entry("a sender who may only be answered", []string(nil), false),
	)

	It("ends with the turn, so the report of a sub-agent runs with no rights", func() {
		release := make(chan struct{})
		setup(func(text string) []studiotest.ToolStep {
			switch {
			case strings.HasSuffix(text, "start"):
				return spawn
			case text == "slow":
				<-release
			case strings.HasPrefix(text, "[Sub-agent finished"):
				return call
			}
			return []studiotest.ToolStep{{Say: "ok"}}
		})
		from("11", "start")
		idle(svc, alice, chat)
		Expect(held()).To(BeFalse())
		close(release)
		finished(1)
		Expect(results()[0]).To(ContainSubstring("ERROR"))
		Expect(calls()).To(BeZero())
	})

	It("keeps the report of a sub-agent out of the turn of another sender", func() {
		release := make(chan struct{})
		setup(func(text string) []studiotest.ToolStep {
			switch {
			case strings.HasSuffix(text, "start"):
				return spawn
			case text == "slow":
				<-release
			case strings.HasSuffix(text, "other"):
				close(release)
				await("[Sub-agent finished")
				return call
			case strings.HasPrefix(text, "[Sub-agent finished"):
				return call
			}
			return []studiotest.ToolStep{{Say: "ok"}}
		})
		from("11", "start")
		idle(svc, alice, chat)
		from("22", "other")
		finished(2)
		Expect(results()[0]).NotTo(ContainSubstring("ERROR"), "the sender of the turn keeps their rights")
		Expect(results()[1]).To(ContainSubstring("ERROR"), "the report runs on its own")
		Expect(calls()).To(Equal(1))
	})

	It("keeps a message of a sender out of a turn that no sender started", func() {
		release := make(chan struct{})
		setup(func(text string) []studiotest.ToolStep {
			switch {
			case strings.HasSuffix(text, "start"):
				return spawn
			case text == "slow":
				<-release
			case strings.HasPrefix(text, "[Sub-agent finished"):
				await("mine")
				return call
			case strings.HasSuffix(text, "mine"):
				return call
			}
			return []studiotest.ToolStep{{Say: "ok"}}
		})
		from("11", "start")
		idle(svc, alice, chat)
		close(release)
		until("the report turn", func() bool { return turn(svc, alice, chat).Running })
		reply := from("22", "mine")
		Expect(reply.Started).To(BeFalse())
		finished(2)
		Expect(results()[0]).To(ContainSubstring("ERROR"), "the report turn gains nothing")
		Expect(results()[1]).NotTo(ContainSubstring("ERROR"), "the sender has their own turn")
		Expect(calls()).To(Equal(1))
	})

	It("gives a background sub-agent nothing back when another sender writes", func() {
		release, ran := make(chan struct{}), make(chan struct{})
		setup(func(text string) []studiotest.ToolStep {
			switch {
			case strings.HasSuffix(text, "start"):
				return spawn
			case text == "slow":
				<-release
				return call
			case strings.HasSuffix(text, "other"):
				close(release)
				<-ran
			}
			return []studiotest.ToolStep{{Say: "ok"}}
		})
		from("11", "start")
		idle(svc, alice, chat)
		from("22", "other")
		until("the sub-agent's call", func() bool { return len(h.ResultsFor(mcpServerTool)) == 1 })
		close(ran)
		idle(svc, alice, chat)
		Expect(said(h.ResultsFor(mcpServerTool)[0])).To(ContainSubstring("ERROR"))
		Expect(calls()).To(BeZero())
	})

	It("stays with a turn that goes on by itself", func() {
		setup(func(text string) []studiotest.ToolStep {
			if strings.HasSuffix(text, "start") {
				return []studiotest.ToolStep{{Say: "I'll check on it in a few minutes."}}
			}
			return call
		})
		from("11", "start")
		finished(1)
		Expect(results()[0]).NotTo(ContainSubstring("ERROR"))
		Expect(calls()).To(Equal(1))
		Eventually(held).Should(BeFalse())
	})

	It("is not the right of a check of a wait, also while a sender's turn runs", func() {
		const list = "addon__tracker__list-issues"
		release := make(chan struct{})
		fa := &fakeAddons{tools: map[string][]studio.AddonTool{alice: {{
			Name: list, AddonID: "tracker", Tool: "list-issues", Description: "lists issues",
			Schema: json.RawMessage(`{"type":"object"}`), Permission: contract.CapToolsWrite,
		}}}}
		ran := func() int {
			fa.mu.Lock()
			defer fa.mu.Unlock()
			return len(fa.calls)
		}
		sh := newLoopShared()
		rig := sh.rig(func(_ workspace.Actor, text string) []studiotest.ToolStep {
			switch {
			case strings.HasSuffix(text, "start"):
				return []studiotest.ToolStep{{Tool: "wait_for", Args: `{"tool":"` + list + `","arguments":{},"every":"1m","timeout":"10m","then":"tell","reason":"issues"}`}, {Say: "waiting"}}
			case strings.HasSuffix(text, "other"):
				<-release
			}
			return []studiotest.ToolStep{{Say: "ok"}}
		}, studio.LoopOptions{}, func(d *studio.Deps) {
			as, err := agents.NewJSON("")
			Expect(err).NotTo(HaveOccurred())
			d.Agents, d.AddonTools = as, fa
		})
		saved, err := rig.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Bot", Model: "m", Addons: []string{"tracker"}})
		Expect(err).NotTo(HaveOccurred())
		rec, err := rig.svc.CreateAs(ctx, alice, studio.CreateInput{Model: "m", AgentID: saved.ID}, studio.Origin{Kind: session.OriginConnector, ID: "x"})
		Expect(err).NotTo(HaveOccurred())
		b := connectors.Binding{ID: "x", Kind: "telegram", AgentID: saved.ID, Allow: []string{"11", "22"}, Caps: []string{contract.CapToolsWrite, contract.CapLoopsWait}}
		rig.svc.HoldSenderForTest(rec.ID, b, "11", true, time.Now())
		sent(rig.svc, alice, rec.ID, "start")
		idle(rig.svc, alice, rec.ID)
		armed, err := sh.loops.ListChat(ctx, rig.svc.Principal(alice), rec.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(armed).To(HaveLen(1))

		rig.svc.HoldSenderForTest(rec.ID, b, "22", true, time.Now())
		sent(rig.svc, alice, rec.ID, "other")
		sh.clock.Advance(61 * time.Second)
		rig.pass()
		Consistently(ran, 300*time.Millisecond).Should(BeZero())
		close(release)
		idle(rig.svc, alice, rec.ID)
	})
})
