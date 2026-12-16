package studio_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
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
		fake        *postAddon
		r           *connRig
		bot         connectors.Binding
		clientTools bool
	)
	BeforeEach(func() { clientTools = false })
	setupAgent := func(addons, servers []string) {
		fake = &postAddon{}
		sh := newShared()
		base := mcpDeps(newFakeMCPConnectors(), newFakeServerMCP())
		sh.deps = func(d *studio.Deps) {
			base(d)
			if clientTools {
				d.ClientTools = newFakeClientTools()
			}
		}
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

	// The LocalAI tools follow the permission as the MCP tools do, so its line
	// tells the truth about a bot that has them and no MCP server.
	DescribeTable("says for each sender whether the turn has the LocalAI tools",
		func(w who, ticked bool, addons []string, offered bool) {
			clientTools = true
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
			tools := ask(w.sender, w.roles)
			Expect(slices.Contains(tools, "generate_image")).To(Equal(offered), "turn, tools = %v", tools)
			Expect(general(v, w.subject).Allowed).To(Equal(offered), "view: %+v", general(v, w.subject))
		},
		Entry("paired, not ticked", paired, false, []string{"diary", "tables"}, true),
		Entry("listed, ticked", listed, true, []string{"diary"}, true),
		Entry("channel set to let everyone act, ticked", channelActs, true, []string{"diary"}, true),
		Entry("listed, not ticked", listed, false, []string{"diary"}, false),
		// Every add-on tool of this bot runs for them, the LocalAI tools not.
		Entry("channel set to answer only, ticked", answerOnly, true, []string{"diary"}, false),
		Entry("bot that accepts anyone, ticked", anyone, true, []string{"diary"}, false),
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

type downMCPConnectors struct {
	*fakeMCPConnectors
	down *bool
}

func (d downMCPConnectors) List(ctx context.Context, user string) ([]mcpconns.Connector, error) {
	if *d.down {
		return nil, errors.New("store down")
	}
	return d.fakeMCPConnectors.List(ctx, user)
}

type downAgents struct {
	agents.Store
	down *bool
}

func (d downAgents) Get(ctx context.Context, p, id string) (agents.Agent, error) {
	if *d.down {
		return agents.Agent{}, errors.New("store down")
	}
	return d.Store.Get(ctx, p, id)
}

type downBindings struct {
	connectors.Store
	down *bool
}

func (d downBindings) ListBindings(ctx context.Context, owner string) ([]connectors.Binding, error) {
	if *d.down {
		return nil, errors.New("store down")
	}
	return d.Store.ListBindings(ctx, owner)
}

// What the view cannot read, and what differs between verified people, it
// does not call refused.
var _ = Describe("what the permission view does not know", func() {
	ctx := context.Background()
	const mail = "addon__mail__send"

	decision := func(v studio.AccessView, subject, capability string) studio.Decision {
		for _, s := range v.Subjects {
			if s.ID != subject {
				continue
			}
			for _, d := range s.Decisions {
				if d.Capability == capability {
					return d
				}
			}
		}
		Fail("no decision for " + subject + " and " + capability)
		return studio.Decision{}
	}

	Describe("after a failed read", func() {
		var (
			r                          *connRig
			bot                        connectors.Binding
			noAgent, noMCP, noBindings bool
		)
		setup := func(ag agents.Agent) {
			noAgent, noMCP, noBindings = false, false, false
			sh := newShared()
			base := mcpDeps(newFakeMCPConnectors(), newFakeServerMCP())
			sh.deps = func(d *studio.Deps) {
				base(d)
				d.Connectors = downMCPConnectors{newFakeMCPConnectors(), &noMCP}
				d.Agents = downAgents{d.Agents, &noAgent}
			}
			sh.addons.tools[alice] = append(sh.addons.tools[alice], studio.AddonTool{Name: mail, AddonID: "mail", Tool: "send",
				Description: "sends a mail", Schema: json.RawMessage(`{"type":"object"}`), Credentialed: true, Action: true, Permission: contract.CapToolsWrite})
			r = newConnRig(sh, downBindings{connStore(), &noBindings}, newScriptedBot(),
				func(workspace.Actor, string) []studiotest.ToolStep { return []studiotest.ToolStep{{Say: "ok"}} }, nil)
			r.svc.SetCapabilityGate(r.conns.CapabilityGate())
			ag.Name, ag.Model = "Planner", "m"
			// Set after the save, which refuses a connection that is not there.
			connections := ag.Connections
			ag.Connections = nil
			saved, err := r.svc.SaveAgent(ctx, alice, ag)
			Expect(err).NotTo(HaveOccurred())
			saved.Connections = connections
			Expect(sh.agents.Put(ctx, saved)).To(Succeed())
			r.agent = saved
			bot = withoutToolsWrite(r, r.bind(studio.ConnectorInput{Allow: []string{"11", "12"}}))
		}
		view := func() studio.AccessView {
			v, err := r.conns.Access(ctx, alice, bot.ID)
			Expect(err).NotTo(HaveOccurred())
			return v
		}

		It("does not know the permission of a verified person when the connectors cannot be read", func() {
			setup(agents.Agent{Plugins: []string{"p1"}})
			Expect(decision(view(), "paired", contract.CapToolsWrite).Unknown).To(BeFalse())
			noMCP = true
			d := decision(view(), "paired", contract.CapToolsWrite)
			Expect(d.Allowed).To(BeFalse())
			Expect(d.Unknown).To(BeTrue(), "%+v", d)
			Expect(d.Message).NotTo(BeEmpty())
			// A listed person without the tick holds nothing, whatever the
			// connectors are.
			Expect(decision(view(), "listed", contract.CapToolsWrite).Unknown).To(BeFalse())
		})

		It("does not know when the agent cannot be read", func() {
			setup(agents.Agent{MCPServers: []string{"crm"}})
			Expect(decision(view(), "paired", contract.CapToolsWrite).Allowed).To(BeTrue())
			noAgent = true
			v := view()
			Expect(decision(v, "paired", contract.CapToolsWrite).Unknown).To(BeTrue(), "%+v", decision(v, "paired", contract.CapToolsWrite))
			Expect(decision(v, "listed", contract.CapTalkbackChannels).Unknown).To(BeTrue(), "%+v", decision(v, "listed", contract.CapTalkbackChannels))
		})

		It("does not know the add-on tools of a verified person when the connections cannot be read", func() {
			setup(agents.Agent{Addons: []string{"mail"}, Connections: map[string][]string{"mail": {"c-mail"}}})
			noBindings = true
			v := view()
			i := slices.IndexFunc(v.AddonTools, func(h studio.AddonToolHold) bool { return h.Addon == "mail" })
			Expect(i).To(BeNumerically(">=", 0))
			Expect(v.AddonTools[i].Decisions["paired"].Unknown).To(BeTrue(), "%+v", v.AddonTools[i].Decisions["paired"])
			Expect(v.AddonTools[i].Decisions["listed"].Unknown).To(BeFalse())
			Expect(decision(v, "paired", contract.CapToolsWrite).Unknown).To(BeTrue())
		})
	})

	DescribeTable("with a saved agent that the bot may hand work to",
		func(servers []string, mine, group, unknown bool) {
			sh := newShared()
			sh.deps = mcpDeps(newFakeMCPConnectors(), newFakeServerMCP())
			r := newHandoverRig(sh, connStore(), newJSONHandovers(),
				func(workspace.Actor, string) []studiotest.ToolStep { return []studiotest.ToolStep{{Say: "ok"}} })
			if !group {
				off := r.agent
				off.Builtins, off.BuiltinsOn = nil, nil
				Expect(sh.agents.Put(ctx, off)).To(Succeed())
			}
			_, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Records", Model: "m", MCPServers: servers})
			Expect(err).NotTo(HaveOccurred())
			if !mine {
				_, err = r.conns.SetPairedMe(ctx, alice, r.binding.ID, "11", false)
				Expect(err).NotTo(HaveOccurred())
			}
			withoutToolsWrite(r.connRig, r.binding)
			v, err := r.conns.Access(ctx, alice, r.binding.ID)
			Expect(err).NotTo(HaveOccurred())
			d := decision(v, "paired", contract.CapToolsWrite)
			Expect(d.Allowed).To(BeFalse())
			Expect(d.Unknown).To(Equal(unknown), "%+v", d)
			Expect(decision(v, "listed", contract.CapToolsWrite).Unknown).To(BeFalse())
		},
		Entry("says it depends on the person", []string{"crm"}, true, true, true),
		Entry("says refused when that agent has no MCP tools", nil, true, true, false),
		Entry("says refused when no account is the owner's", []string{"crm"}, false, true, false),
		Entry("says refused when the agent may not call saved agents", []string{"crm"}, true, false, false),
	)

	It("does not call it refused when the saved agent has the LocalAI tools alone", func() {
		sh := newShared()
		sh.deps = func(d *studio.Deps) { d.ClientTools = newFakeClientTools() }
		r := newHandoverRig(sh, connStore(), newJSONHandovers(),
			func(workspace.Actor, string) []studiotest.ToolStep { return []studiotest.ToolStep{{Say: "ok"}} })
		own := r.agent
		own.BuiltinsOff = []string{builtins.GroupLocalAIClient}
		Expect(sh.agents.Put(ctx, own)).To(Succeed())
		withoutToolsWrite(r.connRig, r.binding)
		edit, err := r.store.GetBinding(ctx, r.binding.ID)
		Expect(err).NotTo(HaveOccurred())
		edit.WriteTickRemoved = false
		Expect(r.store.PutBinding(ctx, edit)).To(Succeed())
		v, err := r.conns.Access(ctx, alice, r.binding.ID)
		Expect(err).NotTo(HaveOccurred())
		d := decision(v, "paired", contract.CapToolsWrite)
		Expect(d.Unknown).To(BeTrue(), "%+v", d)
		Expect(decision(v, "listed", contract.CapToolsWrite).Unknown).To(BeFalse())
	})
})

func newJSONHandovers() handover.Store {
	hs, err := handover.NewJSON("")
	Expect(err).NotTo(HaveOccurred())
	return hs
}

// withoutToolsWrite clears the tick, as a bot that never had it.
func withoutToolsWrite(r *connRig, b connectors.Binding) connectors.Binding {
	ctx := context.Background()
	stored, err := r.store.GetBinding(ctx, b.ID)
	Expect(err).NotTo(HaveOccurred())
	stored.Caps = slices.DeleteFunc(slices.Clone(stored.Caps), func(c string) bool { return c == contract.CapToolsWrite })
	Expect(r.store.PutBinding(ctx, stored)).To(Succeed())
	return stored
}
