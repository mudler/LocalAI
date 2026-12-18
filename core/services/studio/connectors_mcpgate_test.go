package studio_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/config"
	mcpendpoint "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/adminskills"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/builtinskills"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/tests/studiobot"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The two kinds of MCP tool of the specs: one of a connector of the user (the
// fake connector "Docs") and one of a server of the model. The server's tool
// only reads, to show that there is no read-only exception.
const (
	mcpConnTool   = "doc_search"
	mcpServerTool = "lookup_customer"
)

// mcpDeps gives a service the connectors of fc and one MCP server of the model
// that fm runs.
func mcpDeps(fc *fakeMCPConnectors, fm *fakeMCP) func(*studio.Deps) {
	return func(d *studio.Deps) {
		d.Connectors = fc
		d.MCPServers = func(context.Context, string, string) []studio.ModelMCPServer {
			return []studio.ModelMCPServer{{Name: "crm", Auto: true}}
		}
		d.MCP = func(context.Context, string, string, []string, bool) (mcpendpoint.ToolExecutor, []string) {
			return fm, nil
		}
	}
}

func newFakeServerMCP() *fakeMCP {
	return &fakeMCP{fns: []functions.Function{{Name: mcpServerTool, Description: "reads a customer", Parameters: map[string]any{"type": "object"}}}}
}

// makeImage is one of the LocalAI client tools, and hearing reads what the
// sender sends, which is why the rule does not reach it.
const (
	makeImage = "generate_image"
	hearing   = "transcribe_audio"
)

// asAskingSender gives the next turn of a messaging chat a sender who may ask
// for changes, without whom the chat has no LocalAI tool.
func asAskingSender(svc *studio.Service, chat string) {
	svc.HoldSenderForTest(chat, connectors.Binding{ID: "x", Kind: "chatty", AgentID: "x", Enabled: true, Caps: []string{contract.CapToolsWrite}, Allow: []string{"11"}}, "11", true, time.Now())
}

// An MCP tool in a chat that a messaging app starts is an action, like the
// action tool of an add-on: the person who wrote must be one who may ask for
// changes. So is every tool of the LocalAI client group.
var _ = Describe("MCP and LocalAI tools in a messaging chat", func() {
	ctx := context.Background()
	const (
		chatID = "C1"
		thread = "T1"
	)
	var (
		fake  *postAddon
		fc    *fakeMCPConnectors
		fm    *fakeMCP
		lc    *fakeClientTools
		r     *connRig
		slack connectors.Binding
		steps []studiotest.ToolStep
		sh    *shared
	)
	setup := func(more ...func(*studio.Deps)) {
		fake, fc, fm, lc = &postAddon{}, newFakeMCPConnectors(), newFakeServerMCP(), newFakeClientTools()
		steps = []studiotest.ToolStep{{Say: "ok"}}
		sh = newShared()
		Expect(sh.files.SyncBuiltin(ctx, adminskills.With(builtinskills.FS()))).To(Succeed())
		media, _ := newMediaService()
		sh.deps = func(d *studio.Deps) {
			mcpDeps(fc, fm)(d)
			d.ClientTools, d.Media = lc, media
			for _, f := range more {
				f(d)
			}
		}
		tr := studiobot.NewTransport(studiobot.Addon{ID: "chat-addon", Kind: contract.ConnectorKind{ID: "chatty", Title: "Chatty", Delivery: contract.DeliveryPull}, Runtime: fake})
		r = newConnRigOpts(sh, connStore(), tr, func(workspace.Actor, string) []studiotest.ToolStep { return steps }, nil,
			func(o *studio.ConnectorOptions) { o.OutboxPoll = 10 * time.Millisecond })
		r.untrusted = true
		r.svc.SetCapabilityGate(r.conns.CapabilityGate())
		saved, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Support", Model: "m", MCPServers: []string{"connector:c1", "crm"}})
		Expect(err).NotTo(HaveOccurred())
		r.agent = saved
		slack = r.bind(studio.ConnectorInput{Kind: "chatty", Token: "tok", Allow: []string{"11", "12"}})
	}
	edit := func(f func(*connectors.Binding)) {
		b, err := r.store.GetBinding(ctx, slack.ID)
		Expect(err).NotTo(HaveOccurred())
		f(&b)
		Expect(r.store.PutBinding(ctx, b)).To(Succeed())
	}
	tick := func() { edit(func(b *connectors.Binding) { b.Caps = []string{contract.CapToolsWrite} }) }
	pairSender := func(id string) {
		edit(func(b *connectors.Binding) {
			b.Paired = append(b.Paired, connectors.PairedSender{SenderID: id, At: r.sh.clock.Now()})
		})
	}
	saveCaps := func(caps ...string) {
		_, err := r.conns.UpdateConnector(ctx, alice, slack.ID, studio.ConnectorInput{Name: "Chatty", AgentID: r.agent.ID, Allow: []string{"11", "12"}, Enabled: true, Caps: append([]string{}, caps...)})
		Expect(err).NotTo(HaveOccurred())
	}
	// ask is one message from a sender. It returns the chat, the tools of the
	// turn and the message the model got, with the note about held back tools.
	ask := func(sender string) (chat string, tools []string, got string) {
		before := len(fake.texts(chatID, thread))
		Expect(r.conns.Ingest(ctx, "chat-addon", contract.ConnectorInbound{BindingID: slack.ID, ConnectorMessage: contract.ConnectorMessage{
			Chat: chatID, Thread: thread, Mention: true, MessageID: "m" + sender, SenderID: sender, SenderName: "S", Text: "look it up"}})).To(Succeed())
		waitFor("the answer", func() bool { return len(fake.texts(chatID, thread)) > before })
		var raw []string
		waitFor("the message to reach the model", func() bool {
			l, err := r.svc.List(ctx, alice, 10)
			Expect(err).NotTo(HaveOccurred())
			if len(l) == 0 {
				return false
			}
			chat = l[0].ID
			raw = r.h.SentRaw(chat)
			return len(raw) > 0
		})
		return chat, r.h.ToolNames(chat), raw[len(raw)-1]
	}
	calls := func() (int, int) {
		fc.mu.Lock()
		defer fc.mu.Unlock()
		fm.mu.Lock()
		defer fm.mu.Unlock()
		return len(fc.calls), len(fm.calls)
	}
	callAll := []studiotest.ToolStep{{Tool: mcpConnTool, Args: `{}`}, {Tool: mcpServerTool, Args: `{}`}, {Tool: makeImage, Args: `{"prompt":"x"}`}, {Say: "ok"}}

	DescribeTable("offers them only to a sender who may ask for changes",
		func(arrange func(), sender string, offered bool) {
			setup()
			arrange()
			steps = callAll
			chat, tools, got := ask(sender)
			c, s := calls()
			Expect(tools).To(ContainElement(hearing), "the media tools are for every sender")
			if offered {
				Expect(tools).To(ContainElements(mcpConnTool, mcpServerTool))
				Expect(tools).To(ContainElements(clientNames()))
				Expect(r.h.TurnPrompt(chat)).To(ContainSubstring(indexLine(studio.ClientSkill)))
				// Other things can be held back from this sender; none of these is.
				Expect(got).NotTo(ContainSubstring(mcpConnTool))
				Expect(got).NotTo(ContainSubstring(makeImage))
				Expect([]int{c, s, lc.callCount()}).To(Equal([]int{1, 1, 1}))
				return
			}
			Expect(tools).NotTo(ContainElement(mcpConnTool), "tools = %v", tools)
			Expect(tools).NotTo(ContainElement(mcpServerTool), "tools = %v", tools)
			for _, name := range clientNames() {
				Expect(tools).NotTo(ContainElement(name), "tools = %v", tools)
			}
			Expect(r.h.TurnPrompt(chat)).NotTo(ContainSubstring(indexLine(studio.ClientSkill)))
			Expect(got).To(ContainSubstring(studiotest.DeniedNoteStart))
			Expect(got).To(ContainSubstring(mcpConnTool))
			Expect(got).To(ContainSubstring(mcpServerTool))
			Expect(got).To(ContainSubstring(makeImage))
			Expect([]int{c, s, lc.callCount()}).To(Equal([]int{0, 0, 0}))
		},
		Entry("listed sender, tools.write ticked: offered", func() { tick() }, "12", true),
		Entry("channel set to let everyone ask for actions, tools.write ticked: offered", func() {
			tick()
			edit(func(b *connectors.Binding) {
				b.Allow, b.AllowTrust = []string{chatID}, map[string]string{chatID: connectors.TrustAct}
			})
		}, "99", true),
		Entry("paired sender, tools.write ticked: offered", func() { tick(); pairSender("11") }, "11", true),
		Entry("paired sender, nothing ticked, as for add-on writes: offered", func() { pairSender("11") }, "11", true),
		Entry("paired sender, the owner took the tick away: withheld", func() {
			pairSender("11")
			saveCaps(contract.CapToolsWrite)
			saveCaps()
		}, "11", false),
		Entry("channel set to answer only, tools.write ticked: withheld", func() {
			tick()
			edit(func(b *connectors.Binding) { b.Allow = []string{chatID} })
		}, "99", false),
		Entry("the bot accepts anyone, tools.write ticked: withheld", func() {
			tick()
			edit(func(b *connectors.Binding) { b.AcceptAny, b.Allow = true, nil })
		}, "99", false),
		Entry("listed sender, tools.write not ticked: withheld", func() {}, "12", false),
	)

	It("keeps the tick of a bot whose add-ons have nothing to change", func() {
		setup()
		tick()
		sh.addons.tools[alice] = append(sh.addons.tools[alice], studio.AddonTool{Name: "addon__tables__rows-insert", AddonID: "tables", Tool: "rows-insert", Action: true, ResourceScoped: true})
		ag := r.agent
		ag.Addons, ag.MCPServers = []string{"tables"}, nil
		_, err := r.svc.SaveAgent(ctx, alice, ag)
		Expect(err).NotTo(HaveOccurred())
		steps = []studiotest.ToolStep{{Tool: makeImage, Args: `{"prompt":"x"}`}, {Say: "ok"}}
		_, tools, _ := ask("12")
		Expect(tools).To(ContainElement(makeImage))
		Expect(lc.callCount()).To(Equal(1))
	})

	It("names the tools it holds back and why, within the note", func() {
		setup()
		_, _, got := ask("12")
		Expect(got).To(ContainSubstring("The owner has not allowed this bot to change things or make images or video or speech"))
		Expect(got).To(ContainSubstring("(held back, MCP tools: " + mcpServerTool + ", " + mcpConnTool + "; LocalAI tools: " + makeImage))
	})

	// Another sender can join a running turn: the grant narrows after the
	// tools were offered.
	It("checks again at the call, and records the refusal", func() {
		var narrow func(chat string)
		setup(func(d *studio.Deps) {
			d.HostTools = func(_ context.Context, a workspace.Actor) ([]session.Tool, error) {
				return []session.Tool{{Name: "narrow", Schema: json.RawMessage(`{"type":"object"}`),
					Run: func(context.Context, json.RawMessage) (string, error) {
						narrow(a.ChatID)
						return "ok", nil
					}}}, nil
			}
		})
		tick()
		narrow = func(chat string) {
			b, err := r.store.GetBinding(ctx, slack.ID)
			Expect(err).NotTo(HaveOccurred())
			b.Caps = nil
			r.svc.HoldSenderForTest(chat, b, "12", false, r.sh.clock.Now())
		}
		steps = append([]studiotest.ToolStep{{Tool: "narrow", Args: `{}`}, {Tool: "voice_profile", Args: `{"action":"create","name":"N","audio":"a.wav","transcript":"t"}`}}, callAll...)
		_, tools, _ := ask("12")
		Expect(tools).To(ContainElements(mcpConnTool, mcpServerTool, makeImage, "voice_profile"))
		for _, name := range []string{mcpConnTool, mcpServerTool, makeImage, "voice_profile"} {
			res := r.h.ResultsFor(name)
			Expect(res).To(HaveLen(1))
			Expect(res[0].Err).To(MatchError(ContainSubstring("not permitted")), name)
		}
		c, s := calls()
		Expect([]int{c, s, lc.callCount()}).To(Equal([]int{0, 0, 0}))
		v, err := r.conns.Access(ctx, alice, slack.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(slices.ContainsFunc(v.Recent, func(e studio.AccessEvent) bool {
			return e.Capability == contract.CapToolsWrite && !e.Allowed
		})).To(BeTrue(), "%+v", v.Recent)
	})

	// A turn that the server starts with no record of who asked for it has no
	// sender and so no grant.
	It("holds them back from a turn that no sender started", func() {
		setup()
		tick()
		chat, tools, _ := ask("12")
		Expect(tools).To(ContainElements(mcpConnTool, mcpServerTool, makeImage))
		waitFor("the grant of the sender to end", func() bool {
			ok, _ := r.svc.TurnAllowForTest(chat, contract.CapToolsWrite)
			return !ok
		})
		idle(r.svc, alice, chat)
		steps = callAll
		Expect(r.svc.WakeForTest(ctx, alice, chat, "wake")).To(Succeed())
		waitFor("the calls of the turn", func() bool { return len(r.h.ResultsFor(makeImage)) == 1 })
		for _, name := range []string{mcpConnTool, mcpServerTool, makeImage} {
			Expect(r.h.ResultsFor(name)[0].Err).To(HaveOccurred(), name)
		}
		c, s := calls()
		Expect([]int{c, s, lc.callCount()}).To(Equal([]int{0, 0, 0}))
	})

	It("says on the access view what a turn would do", func() {
		setup()
		v, err := r.conns.Access(ctx, alice, slack.ID)
		Expect(err).NotTo(HaveOccurred())
		d := decisionFor(v, "paired", contract.CapToolsWrite)
		Expect(d.Allowed).To(BeTrue(), "%+v", d)
		Expect(d.Via).To(Equal(studio.ViaAgentConnection))
		for _, who := range []string{"listed", "anyone"} {
			Expect(decisionFor(v, who, contract.CapToolsWrite).Allowed).To(BeFalse(), who)
		}
		saveCaps(contract.CapToolsWrite)
		saveCaps()
		v, err = r.conns.Access(ctx, alice, slack.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(decisionFor(v, "paired", contract.CapToolsWrite).Allowed).To(BeFalse())
	})

	It("leaves them in a web chat with the same agent", func() {
		setup()
		steps = callAll
		rec, err := r.svc.Create(ctx, alice, studio.CreateInput{Model: "m", AgentID: r.agent.ID})
		Expect(err).NotTo(HaveOccurred())
		sent(r.svc, alice, rec.ID, "go")
		idle(r.svc, alice, rec.ID)
		Expect(r.h.ToolNames(rec.ID)).To(ContainElements(mcpConnTool, mcpServerTool, makeImage))
		c, s := calls()
		Expect([]int{c, s, lc.callCount()}).To(Equal([]int{1, 1, 1}))
	})

	DescribeTable("applies the same rule behind the tool search",
		func(arrange func(), sender string, may bool) {
			setup(withSearch(config.ToolSearchOn, 0))
			arrange()
			steps = []studiotest.ToolStep{
				{Tool: "tool_search", Args: `{"query":"doc search"}`},
				{Tool: "tool_search", Args: `{"query":"generate_image"}`},
				{Tool: "tool_call", Args: `{"name":"doc_search","arguments":{}}`},
				{Tool: "tool_call", Args: `{"name":"generate_image","arguments":{"prompt":"x"}}`},
				{Say: "ok"},
			}
			_, tools, _ := ask(sender)
			Expect(tools).NotTo(ContainElement(mcpConnTool), "deferred tools are not sent in full")
			Expect(tools).NotTo(ContainElement(makeImage), "deferred tools are not sent in full")
			found := ""
			for _, res := range r.h.ResultsFor("tool_search") {
				found += res.Out
			}
			c, _ := calls()
			if may {
				Expect(found).To(ContainSubstring(mcpConnTool))
				Expect(found).To(ContainSubstring(makeImage))
				Expect([]int{c, lc.callCount()}).To(Equal([]int{1, 1}))
				return
			}
			Expect(found).NotTo(ContainSubstring(mcpConnTool))
			Expect(found).NotTo(ContainSubstring(makeImage))
			Expect([]int{c, lc.callCount()}).To(Equal([]int{0, 0}))
		},
		Entry("a sender who may ask for changes", func() { tick() }, "12", true),
		Entry("a listed sender without the tick", func() {}, "12", false),
		Entry("a channel set to answer only", func() {
			tick()
			edit(func(b *connectors.Binding) { b.Allow = []string{chatID} })
		}, "99", false),
		Entry("a bot that accepts anyone", func() {
			tick()
			edit(func(b *connectors.Binding) { b.AcceptAny, b.Allow = true, nil })
		}, "99", false),
	)
})

// A sub-agent of a messaging chat acts for the sender of its parent.
var _ = Describe("MCP tools in a sub-agent of a messaging chat", func() {
	ctx := context.Background()
	now := time.Now()
	full := connectors.Binding{
		ID: "b1", Kind: "telegram", AgentID: "front", Caps: []string{contract.CapToolsWrite},
		Paired: []connectors.PairedSender{{SenderID: "PAIRED", At: now.Add(-time.Hour)}},
	}
	none := full
	none.Caps = nil

	var (
		sh *loopShared
		fc *fakeMCPConnectors
		fm *fakeMCP
		r  *loopRig
	)
	script := func(_ workspace.Actor, text string) []studiotest.ToolStep {
		switch {
		case strings.HasSuffix(text, "go"):
			return []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"task":"child task","wait":true}`}, {Say: "done"}}
		case strings.HasSuffix(text, "child task"), strings.HasSuffix(text, "again"):
			return []studiotest.ToolStep{{Tool: mcpConnTool, Args: `{}`}, {Tool: mcpServerTool, Args: `{}`}, {Say: "child done"}}
		}
		return []studiotest.ToolStep{{Say: "ok"}}
	}
	calls := func() int {
		fc.mu.Lock()
		defer fc.mu.Unlock()
		fm.mu.Lock()
		defer fm.mu.Unlock()
		return len(fc.calls) + len(fm.calls)
	}
	// run sends the message that spawns, for a sender of the binding, and
	// returns the parent and the chat of the sub-agent.
	run := func(b connectors.Binding, sender string) (string, string) {
		rec, err := r.svc.CreateAs(ctx, alice, studio.CreateInput{Model: "m", AgentID: "front"}, studio.Origin{Kind: session.OriginConnector, ID: "b1"})
		Expect(err).NotTo(HaveOccurred())
		r.svc.HoldSenderForTest(rec.ID, b, sender, false, now)
		sent(r.svc, alice, rec.ID, "go")
		idle(r.svc, alice, rec.ID)
		kids, err := sh.chats.ListChildren(ctx, alice, rec.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(kids).To(HaveLen(1), "spawn: %+v", r.h.ResultsFor("spawn_agent"))
		return rec.ID, kids[0].ID
	}
	again := func(child string) {
		Expect(r.svc.WakeForTest(ctx, alice, child, "again")).To(Succeed())
		idle(r.svc, alice, child)
	}

	BeforeEach(func() {
		sh = newLoopShared()
		store, err := agents.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		Expect(store.Put(ctx, agents.Agent{ID: "front", Name: "front", Model: "m", Principal: alice, MCPServers: []string{"connector:c1", "crm"}})).To(Succeed())
		fc, fm = newFakeMCPConnectors(), newFakeServerMCP()
		r = sh.rig(script, studio.LoopOptions{}, func(d *studio.Deps) {
			d.Agents = store
			mcpDeps(fc, fm)(d)
		})
	})

	It("holds back what the sender does not hold", func() {
		_, child := run(none, "STRANGER")
		Expect(r.h.ToolNames(child)).NotTo(ContainElement(mcpConnTool))
		Expect(r.h.ToolNames(child)).NotTo(ContainElement(mcpServerTool))
		Expect(calls()).To(BeZero())
	})

	It("gives what the sender does hold, and follows a later sender who holds less", func() {
		parent, child := run(full, "PAIRED")
		Expect(r.h.ToolNames(child)).To(ContainElements(mcpConnTool, mcpServerTool))
		Expect(calls()).To(Equal(2))
		r.svc.HoldSenderForTest(parent, none, "STRANGER", false, now)
		again(child)
		Expect(calls()).To(Equal(2), "only the turn of the first sender called")
	})

	It("holds nothing after the sender's turn when no record says who asked", func() {
		parent, child := run(full, "PAIRED")
		r.svc.ReleaseSenderForTest(parent)
		again(child)
		Expect(calls()).To(Equal(2), "only the turn of the sender called")
	})
})

// A wait checks its source on its own. In a messaging chat it may call an MCP
// tool only while the connection lets the people who set it up use the tool.
// This rig has no connections to ask, so such a wait is refused when it is
// armed.
var _ = Describe("a wait on an MCP tool", func() {
	ctx := context.Background()

	DescribeTable("is armed only where it can be checked",
		func(tool, origin string, armed bool) {
			fc, fm := newFakeMCPConnectors(), newFakeServerMCP()
			sh := newLoopShared()
			rig := sh.rig(func(_ workspace.Actor, text string) []studiotest.ToolStep {
				if strings.HasSuffix(text, "start") {
					return []studiotest.ToolStep{{Tool: "wait_for", Args: `{"tool":"` + tool + `","arguments":{},"every":"1m","timeout":"10m","then":"tell","reason":"news"}`}, {Say: "ok"}}
				}
				return []studiotest.ToolStep{{Say: "ok"}}
			}, studio.LoopOptions{}, mcpDeps(fc, fm), func(d *studio.Deps) {
				as, err := agents.NewJSON("")
				Expect(err).NotTo(HaveOccurred())
				d.Agents = as
			})
			saved, err := rig.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Bot", Model: "m", MCPServers: []string{"connector:c1", "crm"}})
			Expect(err).NotTo(HaveOccurred())
			from := studio.Origin{}
			if origin != "" {
				from = studio.Origin{Kind: origin, ID: "x"}
			}
			rec, err := rig.svc.CreateAs(ctx, alice, studio.CreateInput{Model: "m", AgentID: saved.ID}, from)
			Expect(err).NotTo(HaveOccurred())
			b := connectors.Binding{ID: "x", Kind: "telegram", AgentID: saved.ID, Allow: []string{"11"}, Caps: []string{contract.CapToolsWrite, contract.CapLoopsWait}}
			rig.svc.HoldSenderForTest(rec.ID, b, "11", true, time.Now())
			sent(rig.svc, alice, rec.ID, "start")
			idle(rig.svc, alice, rec.ID)
			res := rig.h.ResultsFor("wait_for")
			Expect(res).To(HaveLen(1))
			list, err := sh.loops.ListChat(ctx, rig.svc.Principal(alice), rec.ID)
			Expect(err).NotTo(HaveOccurred())
			if armed {
				Expect(said(res[0])).NotTo(ContainSubstring("ERROR"))
				Expect(list).To(HaveLen(1))
				return
			}
			Expect(said(res[0])).To(ContainSubstring("it is an MCP tool"))
			Expect(list).To(BeEmpty())
		},
		Entry("a tool of a server of the model, in a messaging chat", mcpServerTool, session.OriginConnector, false),
		Entry("a tool of a connector, in a messaging chat", mcpConnTool, session.OriginConnector, false),
		Entry("a tool of a server of the model, in a web chat", mcpServerTool, "", true),
		Entry("a tool of a connector, in a web chat", mcpConnTool, "", true),
	)
})
