package studio_test

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/studiobot"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The permission view of a bot says who can use the tools that change things.
// It must be true: for each kind of sender, what the view says about a tool is
// what a turn of that sender is offered. The diary keeps the owner's own data,
// which opens its writes to everyone the bot lets in once tools.write is
// ticked; the tables add-on does not.
var _ = Describe("the permission view and the tools of a turn", func() {
	ctx := context.Background()
	const (
		chatID = "C1"
		thread = "T1"
		diary  = "addon__diary__entry-add"
		tables = "addon__tables__row-add"
	)
	var (
		fake *postAddon
		r    *connRig
		bot  connectors.Binding
	)
	setupAgent := func(addons, servers []string) {
		fake = &postAddon{}
		sh := newShared()
		sh.deps = mcpDeps(newFakeMCPConnectors(), newFakeServerMCP())
		schema := json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)
		sh.addons.tools[alice] = append(sh.addons.tools[alice],
			studio.AddonTool{Name: diary, AddonID: "diary", Tool: "entry-add", Description: "adds an entry", Schema: schema, OwnerData: true, Action: true, Permission: contract.CapToolsWrite},
			studio.AddonTool{Name: tables, AddonID: "tables", Tool: "row-add", Description: "adds a row", Schema: schema, Action: true, Permission: contract.CapToolsWrite})
		tr := studiobot.NewTransport(studiobot.Addon{ID: "chat-addon", Kind: contract.ConnectorKind{ID: "chatty", Title: "Chatty", Delivery: contract.DeliveryPull,
			Roles: []contract.ConnectorRole{{ID: "member", Title: "Member"}}}, Runtime: fake})
		r = newConnRigOpts(sh, connStore(), tr, func(workspace.Actor, string) []studiotest.ToolStep { return []studiotest.ToolStep{{Say: "ok"}} }, nil,
			func(o *studio.ConnectorOptions) { o.OutboxPoll = 10 * time.Millisecond })
		r.untrusted = true
		r.svc.SetCapabilityGate(r.conns.CapabilityGate())
		saved, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Planner", Model: "m", Addons: addons, MCPServers: servers})
		Expect(err).NotTo(HaveOccurred())
		r.agent = saved
		bot = r.bind(studio.ConnectorInput{Kind: "chatty", Token: "tok", Allow: []string{"11", "12"}})
	}
	setup := func(addons ...string) {
		setupAgent(append([]string{"diary", "tables"}, addons...), []string{"crm"})
	}
	edit := func(f func(*connectors.Binding)) {
		b, err := r.store.GetBinding(ctx, bot.ID)
		Expect(err).NotTo(HaveOccurred())
		f(&b)
		Expect(r.store.PutBinding(ctx, b)).To(Succeed())
	}
	ask := func(sender string, roles []string) []string {
		before := len(fake.texts(chatID, thread))
		Expect(r.conns.Ingest(ctx, "chat-addon", contract.ConnectorInbound{BindingID: bot.ID, ConnectorMessage: contract.ConnectorMessage{
			Chat: chatID, Thread: thread, Mention: true, MessageID: "m" + sender, SenderID: sender, SenderName: "S", Roles: roles, Text: "add it"}})).To(Succeed())
		waitFor("the answer", func() bool { return len(fake.texts(chatID, thread)) > before })
		var chat string
		waitFor("the message to reach the model", func() bool {
			l, err := r.svc.List(ctx, alice, 10)
			Expect(err).NotTo(HaveOccurred())
			if len(l) == 0 {
				return false
			}
			chat = l[0].ID
			return len(r.h.SentRaw(chat)) > 0
		})
		return r.h.ToolNames(chat)
	}

	type who struct {
		subject, sender string
		roles           []string
		arrange         func(*connectors.Binding)
	}
	channel := func(trust string) func(*connectors.Binding) {
		return func(b *connectors.Binding) {
			b.Allow = []string{chatID}
			if trust != "" {
				b.AllowTrust = map[string]string{chatID: trust}
			}
		}
	}
	paired := who{subject: "paired", sender: "11", arrange: func(b *connectors.Binding) {
		b.Paired = append(b.Paired, connectors.PairedSender{SenderID: "11", At: r.sh.clock.Now()})
	}}
	listed := who{subject: "listed", sender: "12"}
	answerOnly := who{subject: "anyone", sender: "99", arrange: channel("")}
	channelActs := who{subject: "channel_acts", sender: "99", arrange: channel(connectors.TrustAct)}
	anyone := who{subject: "anyone", sender: "99", arrange: func(b *connectors.Binding) { b.AcceptAny, b.Allow = true, nil }}
	member := who{subject: "role:member", sender: "99", roles: []string{"member"}, arrange: channel("")}

	// The decision the view gives for a sender: what the hold of an add-on says.
	holdOf := func(v studio.AccessView, addon string) studio.AddonToolHold {
		i := slices.IndexFunc(v.AddonTools, func(h studio.AddonToolHold) bool { return h.Addon == addon && h.Capability == contract.CapToolsWrite })
		Expect(i).To(BeNumerically(">=", 0), "no hold of %s: %+v", addon, v.AddonTools)
		return v.AddonTools[i]
	}
	general := func(v studio.AccessView, subject string) studio.Decision {
		for _, s := range v.Subjects {
			if s.ID != subject {
				continue
			}
			for _, d := range s.Decisions {
				if d.Capability == contract.CapToolsWrite {
					return d
				}
			}
		}
		Fail("no decision for " + subject)
		return studio.Decision{}
	}

	DescribeTable("says for each sender what the turn offers",
		func(w who, ticked, diaryOpen, tablesOpen, mcpOpen bool) {
			setup()
			edit(func(b *connectors.Binding) {
				if ticked {
					b.Caps = []string{contract.CapToolsWrite}
				}
				if w.arrange != nil {
					w.arrange(b)
				}
			})
			v, err := r.conns.Access(ctx, alice, bot.ID)
			Expect(err).NotTo(HaveOccurred())
			tools := ask(w.sender, w.roles)

			Expect(slices.Contains(tools, diary)).To(Equal(diaryOpen), "turn, tools = %v", tools)
			Expect(slices.Contains(tools, tables)).To(Equal(tablesOpen), "turn, tools = %v", tools)
			Expect(slices.Contains(tools, mcpServerTool)).To(Equal(mcpOpen), "turn, tools = %v", tools)

			Expect(holdOf(v, "diary").OwnData).To(BeTrue())
			Expect(holdOf(v, "tables").OwnData).To(BeFalse())
			Expect(holdOf(v, "diary").Decisions[w.subject].Allowed).To(Equal(diaryOpen), "view: %+v", holdOf(v, "diary").Decisions[w.subject])
			Expect(holdOf(v, "tables").Decisions[w.subject].Allowed).To(Equal(tablesOpen), "view: %+v", holdOf(v, "tables").Decisions[w.subject])
			// The general line of the permission is the one of the MCP tools.
			Expect(general(v, w.subject).Allowed).To(Equal(mcpOpen))

			// The preview of the same state says the same.
			p, err := r.conns.AccessPreview(ctx, alice, bot.ID, studio.AccessDraft{})
			Expect(err).NotTo(HaveOccurred())
			Expect(holdOf(p, "diary").Decisions[w.subject]).To(Equal(holdOf(v, "diary").Decisions[w.subject]))
			Expect(holdOf(p, "tables").Decisions[w.subject]).To(Equal(holdOf(v, "tables").Decisions[w.subject]))
		},
		Entry("paired, ticked", paired, true, true, true, true),
		Entry("listed, ticked", listed, true, true, true, true),
		Entry("channel set to let everyone act, ticked", channelActs, true, true, true, true),
		Entry("channel set to answer only, ticked", answerOnly, true, true, false, false),
		Entry("bot that accepts anyone, ticked", anyone, true, true, false, false),
		Entry("role with no grant, ticked", member, true, true, false, false),
		Entry("paired, not ticked", paired, false, true, false, true),
		Entry("listed, not ticked", listed, false, false, false, false),
		Entry("channel set to let everyone act, not ticked", channelActs, false, false, false, false),
		Entry("channel set to answer only, not ticked", answerOnly, false, false, false, false),
		Entry("bot that accepts anyone, not ticked", anyone, false, false, false, false),
		Entry("role with no grant, not ticked", member, false, false, false, false),
	)

	It("says why a sender who is only let in may change the owner's own data", func() {
		setup()
		edit(func(b *connectors.Binding) { b.AcceptAny, b.Allow = true, nil })
		draft := studio.AccessDraft{Caps: []string{contract.CapToolsWrite}}
		v, err := r.conns.AccessPreview(ctx, alice, bot.ID, draft)
		Expect(err).NotTo(HaveOccurred())
		d := holdOf(v, "diary").Decisions["anyone"]
		Expect(d.Allowed).To(BeTrue(), "%+v", d)
		Expect(d.Via).To(Equal(studio.ViaOwnData))
		Expect(holdOf(v, "tables").Decisions["anyone"].Code).To(Equal(studio.CodeChannelNotTrusted))
		Expect(v.AddonToolsUnknown).To(BeFalse())

		// Without the tick the draft opens nothing.
		v, err = r.conns.AccessPreview(ctx, alice, bot.ID, studio.AccessDraft{Caps: []string{}})
		Expect(err).NotTo(HaveOccurred())
		Expect(holdOf(v, "diary").Decisions["anyone"].Allowed).To(BeFalse())
	})

	// The permission covers the MCP tools and the add-on tools that change
	// things. When all of them run for a sender, its line says so, although
	// that sender does not hold the permission as such.
	DescribeTable("says yes to the permission when everything it covers runs",
		func(w who, ticked bool, addons []string, allowed bool, via string) {
			setupAgent(addons, nil)
			edit(func(b *connectors.Binding) {
				if ticked {
					b.Caps = []string{contract.CapToolsWrite}
				}
				if w.arrange != nil {
					w.arrange(b)
				}
			})
			v, err := r.conns.Access(ctx, alice, bot.ID)
			Expect(err).NotTo(HaveOccurred())
			d := general(v, w.subject)
			Expect(d.Allowed).To(Equal(allowed), "%+v", d)
			if allowed {
				Expect(d.Via).To(Equal(via))
			}
			Expect(slices.Contains(ask(w.sender, w.roles), diary)).To(BeTrue())
		},
		Entry("only own data, a channel that only answers", answerOnly, true, []string{"diary"}, true, studio.ViaOwnData),
		Entry("only own data, a bot that accepts anyone", anyone, true, []string{"diary"}, true, studio.ViaOwnData),
		Entry("only own data, a paired sender without the tick", paired, false, []string{"diary"}, true, studio.ViaAgentConnection),
		Entry("own data and another add-on", answerOnly, true, []string{"diary", "tables"}, false, ""),
		Entry("own data and an add-on that cannot be read", answerOnly, true, []string{"diary", "stopped"}, false, ""),
	)

	// An add-on of the agent that gives no tool now cannot be judged: the view
	// says that it does not know, and does not call the bot closed.
	It("says when it cannot read the tools of an add-on of the agent", func() {
		setup("stopped")
		v, err := r.conns.Access(ctx, alice, bot.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(v.AddonToolsUnknown).To(BeTrue())
	})
})
