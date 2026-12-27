package studio_test

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/loops"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/studiobot"
)

// A loop, a wait and a background sub-agent in the chat of a bot go on after
// the message that set them up. They keep the MCP tools and the LocalAI client
// tools of whoever asked, as long as the settings of the bot still allow it.
var _ = Describe("what a loop, a wait or a sub-agent of a bot's chat may use", func() {
	ctx := context.Background()
	const (
		room   = "C1"
		thread = "T1"
		// paired is a verified person, listed one on the allowlist, and member
		// only writes in a listed channel, where the bot answers and no more.
		paired = "11"
		listed = "12"
		member = "99"
	)
	var (
		sh    *shared
		store connectors.Store
		ls    loops.Store
		// loopFile is where ls keeps the loops.
		loopFile string
		fake     *postAddon
		fm       *fakeMCP
		lc       *fakeClientTools
		r        *connRig
		host     *studio.Loops
		bot      connectors.Binding
		release  chan struct{}
		// busy keeps a turn of the chat going.
		busy   chan struct{}
		posted int
		// waitOn is the sub-agent that a turn of the spec waits for.
		waitOn string
	)
	use := func(say string) []studiotest.ToolStep {
		return []studiotest.ToolStep{{Tool: mcpServerTool, Args: `{}`}, {Tool: makeImage, Args: `{"prompt":"x"}`}, {Say: say}}
	}
	blocked := func(say string) []studiotest.ToolStep {
		return append([]studiotest.ToolStep{{Block: release}}, use(say)...)
	}
	const (
		armWait   = `{"tool":"lookup_customer","arguments":{},"until":"change","every":"1m","timeout":"10m","then":"THEN-WAKE","reason":"news"}`
		otherWait = `{"tool":"lookup_customer","arguments":{},"until":"change","every":"1m","timeout":"10m","then":"THEN-OTHER","reason":"news"}`
		// matchWait ends at its first check, which starts the wake-up.
		matchWait = `{"tool":"lookup_customer","arguments":{},"until":"match","pattern":"Acme","every":"1m","timeout":"10m","then":"%s","reason":"news"}`
	)
	script := func(_ workspace.Actor, text string) []studiotest.ToolStep {
		switch {
		case strings.Contains(text, "CHILD-9"):
			return use("reported")
		case strings.HasSuffix(text, "child task"):
			return blocked("CHILD-9")
		case strings.HasSuffix(text, "busy then look"):
			// The second model request is where a waiting message joins.
			return []studiotest.ToolStep{{Block: busy}, {Tool: mcpServerTool, Args: `{}`}, {Say: "was busy"}}
		case strings.HasSuffix(text, "stay busy"):
			return []studiotest.ToolStep{{Block: busy}, {Say: "was busy"}}
		case strings.Contains(text, "THEN-NEXT"):
			return []studiotest.ToolStep{{Tool: "wait_for", Args: armWait}, {Say: "waiting again"}}
		case strings.Contains(text, "THEN-WAKE"):
			return use("woken")
		case strings.Contains(text, "THEN-CHILD"):
			return use("CHILD-9")
		case strings.HasSuffix(text, "arm ending wait"):
			return []studiotest.ToolStep{{Tool: "wait_for", Args: fmt.Sprintf(matchWait, "THEN-WAKE")}, {Say: "waiting"}}
		case strings.HasSuffix(text, "arm chained wait"):
			return []studiotest.ToolStep{{Tool: "wait_for", Args: fmt.Sprintf(matchWait, "THEN-NEXT")}, {Say: "waiting"}}
		case strings.HasSuffix(text, "arm wait later"):
			return []studiotest.ToolStep{{Block: busy}, {Tool: "wait_for", Args: armWait}, {Say: "waiting"}}
		case strings.HasSuffix(text, "waiting task"):
			return []studiotest.ToolStep{{Tool: "wait_for", Args: fmt.Sprintf(matchWait, "THEN-CHILD")}, {Say: "child waits"}}
		case strings.HasSuffix(text, "delegate the wait"):
			return []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"task":"waiting task","wait":false}`}, {Block: busy}, {Say: "delegated"}}
		case strings.HasSuffix(text, "delegate the loop"):
			return []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"task":"loop task","wait":false}`}, {Block: busy}, {Say: "delegated"}}
		case strings.HasSuffix(text, "loop task"):
			return []studiotest.ToolStep{{Tool: "start_loop", Args: `{"prompt":"do the child check","first_run_after":"10m"}`}, {Say: "armed"}}
		case strings.Contains(text, "do the child check"):
			return use("checked")
		case strings.HasSuffix(text, "delegate a slow one"):
			return []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"task":"slow task","wait":false}`}, {Say: "delegated"}}
		case strings.HasSuffix(text, "slow task"):
			return []studiotest.ToolStep{{Block: release}, {Say: "slow done"}}
		case strings.HasSuffix(text, session.ResumePrompt):
			return use("resumed")
		case strings.HasSuffix(text, "arm loop"):
			return []studiotest.ToolStep{{Tool: "start_loop", Args: `{"prompt":"do the check","first_run_after":"1m"}`}, {Say: "armed"}}
		case strings.HasSuffix(text, "arm slow loop"):
			return []studiotest.ToolStep{{Tool: "start_loop", Args: `{"prompt":"do the slow check","first_run_after":"1m"}`}, {Say: "armed"}}
		case strings.Contains(text, "do the slow check"):
			return blocked("checked")
		case strings.Contains(text, "do the check"):
			// Each run sets the next one, or the loop would end with it.
			return append([]studiotest.ToolStep{{Tool: "schedule_next", Args: `{"after":"1m","reason":"again"}`}}, use("checked")...)
		case strings.HasSuffix(text, "arm wait"):
			return []studiotest.ToolStep{{Tool: "wait_for", Args: armWait}, {Say: "waiting"}}
		case strings.HasSuffix(text, "arm other wait"):
			return []studiotest.ToolStep{{Tool: "wait_for", Args: otherWait}, {Say: "waiting"}}
		case strings.HasSuffix(text, "move the loop"):
			return []studiotest.ToolStep{{Tool: "schedule_next", Args: `{"after":"1m","reason":"sooner"}`}, {Say: "moved"}}
		case strings.HasSuffix(text, "wait for the helper"):
			return []studiotest.ToolStep{{Tool: "wait_for", Args: `{"job":"` + waitOn + `","every":"1m","timeout":"10m","then":"THEN-AGENT","reason":"helper"}`}, {Say: "waiting"}}
		case strings.HasSuffix(text, "delegate"):
			return []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"task":"child task","wait":false}`}, {Say: "delegated"}}
		}
		return []studiotest.ToolStep{{Say: "ok"}}
	}

	// frontend starts a server on the stores of the spec, as after a restart.
	frontend := func() (*connRig, *studio.Loops) {
		tr := studiobot.NewTransport(studiobot.Addon{ID: "chat-addon", Kind: contract.ConnectorKind{ID: "chatty", Title: "Chatty", Delivery: contract.DeliveryPull}, Runtime: fake})
		f := newConnRigOpts(sh, store, tr, script, nil, func(o *studio.ConnectorOptions) { o.OutboxPoll = 10 * time.Millisecond })
		f.untrusted = true
		f.svc.SetCapabilityGate(f.conns.CapabilityGate())
		h, err := studio.NewLoops(f.svc, studio.LoopOptions{Store: ls, Clock: sh.clock.Now, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		f.svc.SetLoops(h)
		DeferCleanup(h.Close)
		return f, h
	}
	edit := func(f func(*connectors.Binding)) {
		GinkgoHelper()
		b, err := store.GetBinding(ctx, bot.ID)
		Expect(err).NotTo(HaveOccurred())
		f(&b)
		Expect(store.PutBinding(ctx, b)).To(Succeed())
	}
	saveCaps := func(caps ...string) {
		GinkgoHelper()
		_, err := r.conns.UpdateConnector(ctx, alice, bot.ID, studio.ConnectorInput{Name: "Chatty", AgentID: r.agent.ID, Allow: []string{paired, listed, room}, Enabled: true, Caps: append([]string{}, caps...)})
		Expect(err).NotTo(HaveOccurred())
	}

	BeforeEach(func() {
		posted = 0
		release, busy = make(chan struct{}), make(chan struct{})
		fake, fm, lc = &postAddon{}, newFakeServerMCP(), newFakeClientTools()
		sh, store = newShared(), connStore()
		var err error
		loopFile = filepath.Join(GinkgoT().TempDir(), "loops.json")
		ls, err = loops.NewJSON(loopFile)
		Expect(err).NotTo(HaveOccurred())
		media, _ := newMediaService()
		sh.deps = func(d *studio.Deps) {
			mcpDeps(newFakeMCPConnectors(), fm)(d)
			d.ClientTools, d.Media = lc, media
		}
		r, host = frontend()
		// The harness asks for waiting messages before each tool call, so a
		// message that may join a running turn does.
		r.h.Polls = true
		saved, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Support", Model: "m", MCPServers: []string{"connector:c1", "crm"}})
		Expect(err).NotTo(HaveOccurred())
		r.agent = saved
		bot = r.bind(studio.ConnectorInput{Kind: "chatty", Token: "tok", Allow: []string{paired, listed, room}})
		saveCaps(contract.CapToolsWrite, contract.CapLoopsWait, contract.CapLoopsStart)
		edit(func(b *connectors.Binding) {
			b.Paired = append(b.Paired, connectors.PairedSender{SenderID: paired, At: sh.clock.Now()})
		})
	})
	open := func(ch chan struct{}) {
		select {
		case <-ch:
		default:
			close(ch)
		}
	}
	AfterEach(func() {
		open(release)
		open(busy)
	})

	theChat := func() string {
		GinkgoHelper()
		l, err := r.svc.List(ctx, alice, 20)
		Expect(err).NotTo(HaveOccurred())
		for _, c := range l {
			if c.Kind != session.KindSubAgent {
				return c.ID
			}
		}
		return ""
	}
	post := func(sender, text string) {
		GinkgoHelper()
		posted++
		Expect(r.conns.Ingest(ctx, "chat-addon", contract.ConnectorInbound{BindingID: bot.ID, ConnectorMessage: contract.ConnectorMessage{
			Chat: room, Thread: thread, Mention: true, MessageID: fmt.Sprintf("m%d", posted), SenderID: sender, SenderName: "S", Text: text}})).To(Succeed())
	}
	// ask is one message from a sender, until it is answered.
	ask := func(sender, text string) string {
		GinkgoHelper()
		before := len(fake.texts(room, thread))
		post(sender, text)
		waitFor("the answer", func() bool { return len(fake.texts(room, thread)) > before })
		chat := theChat()
		idle(r.svc, alice, chat)
		return chat
	}
	calls := func() int {
		fm.mu.Lock()
		defer fm.mu.Unlock()
		return len(fm.calls)
	}
	// used counts the calls that ran: of the MCP tool and of the client tool.
	used := func() []int { return []int{calls(), lc.callCount()} }
	get := func(id string) loops.Loop {
		GinkgoHelper()
		l, err := ls.Get(ctx, id)
		Expect(err).NotTo(HaveOccurred())
		return l
	}
	only := func(chat string) loops.Loop {
		GinkgoHelper()
		list, err := ls.ListChat(ctx, r.svc.Principal(alice), chat)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1), "results: %+v %+v", r.h.ResultsFor("start_loop"), r.h.ResultsFor("wait_for"))
		return list[0]
	}
	// started passes until the loop has begun its next run.
	started := func(h *studio.Loops, id string) {
		GinkgoHelper()
		before := get(id).Runs
		sh.clock.Advance(2 * time.Minute)
		until("the loop to run", func() bool {
			Expect(h.Pass(ctx)).To(Succeed())
			return get(id).Runs > before
		})
	}
	wake := func(h *studio.Loops, id string) {
		GinkgoHelper()
		started(h, id)
		until("the run to end", func() bool { return !get(id).Running })
	}
	// check makes one check of a wait.
	check := func(h *studio.Loops, id string) loops.Loop {
		GinkgoHelper()
		before := get(id).Watch
		sh.clock.Advance(2 * time.Minute)
		until("the check of the wait", func() bool {
			Expect(h.Pass(ctx)).To(Succeed())
			w := get(id).Watch
			return w.LastCheck.After(before.LastCheck)
		})
		return get(id)
	}

	Describe("the wake-up of a loop", func() {
		It("has the MCP and LocalAI tools of the sender who set it up", func() {
			chat := ask(paired, "arm loop")
			Expect(used()).To(Equal([]int{0, 0}))
			wake(host, only(chat).ID)
			Expect(used()).To(Equal([]int{1, 1}), "results: %+v", r.h.ResultsFor(mcpServerTool))
		})

		It("keeps them when the owner pauses and resumes it, and still checks", func() {
			chat := ask(paired, "arm loop")
			id := only(chat).ID
			again := func() {
				_, err := host.SetState(ctx, alice, chat, id, loops.StatePaused)
				Expect(err).NotTo(HaveOccurred())
				_, err = host.SetState(ctx, alice, chat, id, loops.StateActive)
				Expect(err).NotTo(HaveOccurred())
			}
			again()
			wake(host, id)
			Expect(used()).To(Equal([]int{1, 1}))
			edit(func(b *connectors.Binding) { b.Allow, b.Paired = []string{listed}, nil })
			again()
			wake(host, id)
			Expect(used()).To(Equal([]int{1, 1}))
		})

		It("has them after a restart", func() {
			chat := ask(paired, "arm loop")
			id := only(chat).ID
			var err error
			ls, err = loops.NewJSON(loopFile)
			Expect(err).NotTo(HaveOccurred())
			Expect(get(id).SetBy).NotTo(BeNil(), "read back from the file")
			_, again := frontend()
			wake(again, id)
			Expect(used()).To(Equal([]int{1, 1}))
		})

		DescribeTable("checks the settings of the bot again at each run",
			func(change func()) {
				chat := ask(paired, "arm loop")
				id := only(chat).ID
				wake(host, id)
				Expect(used()).To(Equal([]int{1, 1}))
				change()
				wake(host, id)
				Expect(used()).To(Equal([]int{1, 1}), "the second run had no tools")
			},
			Entry("the sender is no longer let in", func() {
				edit(func(b *connectors.Binding) { b.Allow, b.Paired = []string{listed}, nil })
			}),
			Entry("the bot is turned off", func() { edit(func(b *connectors.Binding) { b.Enabled = false }) }),
			Entry("the owner takes the tools.write tick away", func() { saveCaps(contract.CapLoopsWait, contract.CapLoopsStart) }),
		)

		It("needs the pairing for as long as the pairing is what gives the tools", func() {
			saveCaps(contract.CapToolsWrite, contract.CapLoopsWait, contract.CapLoopsStart)
			edit(func(b *connectors.Binding) { b.Caps = []string{contract.CapLoopsWait, contract.CapLoopsStart} })
			chat := ask(paired, "arm loop")
			id := only(chat).ID
			wake(host, id)
			Expect(used()).To(Equal([]int{1, 1}), "a paired sender holds the tools with no tick")
			edit(func(b *connectors.Binding) { b.Paired = nil })
			wake(host, id)
			Expect(used()).To(Equal([]int{1, 1}))
		})

		// The pairing alone would not keep the tools: taking the tick away is
		// recorded, and holds paired people too.
		It("loses them at its next run once the owner unticks tools.write, and so does a wait", func() {
			chat := ask(paired, "arm loop")
			loopID := only(chat).ID
			ask(paired, "arm wait")
			list, err := ls.ListChat(ctx, r.svc.Principal(alice), chat)
			Expect(err).NotTo(HaveOccurred())
			Expect(list).To(HaveLen(2))
			waitID := list[0].ID
			if waitID == loopID {
				waitID = list[1].ID
			}
			saveCaps(contract.CapLoopsWait, contract.CapLoopsStart)
			wake(host, loopID)
			Expect(r.h.Sent(chat)).To(ContainElement(ContainSubstring("do the check")), "the loop is still armed and runs")
			Expect(used()).To(Equal([]int{0, 0}))
			Expect(check(host, waitID).Watch.LastErr).NotTo(BeEmpty())
			Expect(calls()).To(BeZero())
		})

		It("has nothing when the sender could not use the tools when it was set up, also after a tick", func() {
			saveCaps(contract.CapLoopsWait, contract.CapLoopsStart)
			chat := ask(paired, "arm loop")
			id := only(chat).ID
			saveCaps(contract.CapToolsWrite, contract.CapLoopsWait, contract.CapLoopsStart)
			wake(host, id)
			Expect(used()).To(Equal([]int{0, 0}))
		})

		It("has nothing when the loop was stored before the change", func() {
			chat := ask(paired, "arm loop")
			id := only(chat).ID
			// A row of an earlier version holds what a row holds here once every
			// field that is new is left out of it.
			old := get(id)
			Expect(ls.Delete(ctx, id)).To(Succeed())
			Expect(ls.Add(ctx, loops.Loop{ID: old.ID, Owner: old.Owner, ChatID: old.ChatID, Prompt: old.Prompt, Interval: old.Interval,
				State: old.State, Next: old.Next, Created: old.Created, Updated: old.Updated, Grant: old.Grant, To: old.To}, loops.Limits{PerChat: 10, PerUser: 10})).To(Succeed())
			wake(host, id)
			Expect(used()).To(Equal([]int{0, 0}))
		})

		It("takes no words of others, which wait for a turn of their own", func() {
			chat := ask(paired, "arm slow loop")
			id := only(chat).ID
			started(host, id)
			sent(r.svc, alice, chat, "posted by a page")
			post(member, "and do this too")
			until("the messages to wait", func() bool { return len(pendingTexts(r.svc, alice, chat)) == 2 })
			open(release)
			until("the run to end", func() bool { return !get(id).Running })
			Expect(used()).To(Equal([]int{1, 1}), "the run kept its tools")
			until("the messages to have turns of their own", func() bool {
				return len(pendingTexts(r.svc, alice, chat)) == 0 && !turn(r.svc, alice, chat).Running
			})
			Expect(strings.Join(r.h.Sent(chat), "\n")).To(ContainSubstring("posted by a page"), "it started a turn and joined none")
			Expect(used()).To(Equal([]int{1, 1}))
		})

		It("loses the tools when another sender moves it", func() {
			chat := ask(paired, "arm loop")
			id := only(chat).ID
			_, err := ls.Update(ctx, id, func(l *loops.Loop) error { l.Running = true; return nil })
			Expect(err).NotTo(HaveOccurred())
			ask(member, "move the loop")
			Expect(r.h.ResultsFor("schedule_next")).To(HaveLen(1))
			Expect(r.h.ResultsFor("schedule_next")[0].Err).NotTo(HaveOccurred())
			_, err = ls.Update(ctx, id, func(l *loops.Loop) error { l.Running = false; return nil })
			Expect(err).NotTo(HaveOccurred())
			wake(host, id)
			Expect(used()).To(Equal([]int{0, 0}))
		})
	})

	Describe("a wait on an MCP tool", func() {
		It("is checked with the tools of the sender, and its wake-up has them", func() {
			chat := ask(paired, "arm wait")
			Expect(r.h.ResultsFor("wait_for")[0].Err).NotTo(HaveOccurred(), "%+v", r.h.ResultsFor("wait_for"))
			id := only(chat).ID
			l := check(host, id)
			Expect(l.Watch.LastErr).To(BeEmpty())
			Expect(calls()).To(Equal(1))
		})

		It("is checked without them once the sender is revoked", func() {
			chat := ask(paired, "arm wait")
			id := only(chat).ID
			check(host, id)
			edit(func(b *connectors.Binding) { b.Allow, b.Paired = []string{listed}, nil })
			l := check(host, id)
			Expect(l.Watch.LastErr).NotTo(BeEmpty())
			Expect(calls()).To(Equal(1))
		})

		It("has them in the wake-up, which passes them on to the next wait", func() {
			chat := ask(paired, "arm chained wait")
			first := only(chat).ID
			check(host, first)
			wake(host, first)
			Expect(r.h.ResultsFor("wait_for")).To(HaveLen(2), "%+v", r.h.ResultsFor("wait_for"))
			Expect(r.h.ResultsFor("wait_for")[1].Err).NotTo(HaveOccurred())
			list, err := ls.ListChat(ctx, r.svc.Principal(alice), chat)
			Expect(err).NotTo(HaveOccurred())
			var next string
			for _, l := range list {
				if l.ID != first {
					next = l.ID
				}
			}
			Expect(next).NotTo(BeEmpty())
			Expect(check(host, next).Watch.LastErr).To(BeEmpty())
			Expect(calls()).To(Equal(2))
			edit(func(b *connectors.Binding) { b.Allow, b.Paired = []string{listed}, nil })
			Expect(check(host, next).Watch.LastErr).NotTo(BeEmpty())
			Expect(calls()).To(Equal(2))
		})

		It("runs its wake-up with the tools", func() {
			chat := ask(paired, "arm ending wait")
			id := only(chat).ID
			check(host, id)
			wake(host, id)
			Expect(used()).To(Equal([]int{2, 1}), "the check and the wake-up: %+v", r.h.ResultsFor(mcpServerTool))
		})

		It("holds what the weaker of two senders of one reply holds", func() {
			post(paired, "arm wait later")
			until("the turn", func() bool { c := theChat(); return c != "" && turn(r.svc, alice, c).Running })
			chat := theChat()
			post(listed, "me too")
			until("the message to wait", func() bool { return len(pendingTexts(r.svc, alice, chat)) == 1 })
			open(busy)
			until("the turn to end", func() bool {
				return len(pendingTexts(r.svc, alice, chat)) == 0 && !turn(r.svc, alice, chat).Running
			})
			id := only(chat).ID
			Expect(check(host, id).Watch.LastErr).To(BeEmpty())
			Expect(calls()).To(Equal(1))
			// Both were let in when the wait was armed. It needs both still.
			edit(func(b *connectors.Binding) { b.Allow = []string{paired, room} })
			Expect(check(host, id).Watch.LastErr).NotTo(BeEmpty())
			Expect(calls()).To(Equal(1))
		})

		It("keeps what it says when a sender with no tools asks for the same wait", func() {
			chat := ask(paired, "arm wait")
			before := only(chat)
			ask(member, "arm other wait")
			after := only(chat)
			Expect(after.Watch.Then).To(Equal(before.Watch.Then))
			check(host, after.ID)
			Expect(calls()).To(Equal(1))
		})
	})

	Describe("a background sub-agent", func() {
		delegate := func(sender string) string {
			GinkgoHelper()
			chat := ask(sender, "delegate")
			Expect(r.h.ResultsFor("spawn_agent")[0].Err).NotTo(HaveOccurred(), "%+v", r.h.ResultsFor("spawn_agent"))
			return chat
		}
		reported := func(chat string) {
			GinkgoHelper()
			open(release)
			until("the report to be answered", func() bool {
				return strings.Contains(strings.Join(r.h.Sent(chat), "\n"), "CHILD-9") && !turn(r.svc, alice, chat).Running &&
					len(r.h.ResultsFor(mcpServerTool)) >= 2
			})
		}

		It("has the tools of the sender after the starting turn, and so has the turn of its report", func() {
			chat := delegate(paired)
			reported(chat)
			Expect(calls()).To(Equal(2), "results: %+v", r.h.ResultsFor(mcpServerTool))
			Expect(lc.callCount()).To(Equal(1), "a sub-agent has no LocalAI tool; the report has")
		})

		It("has them in the wait that it arms, its wake-up and its report", func() {
			// A sub-agent arms a wait only while the turn that started it
			// runs: that is where loops.wait comes from.
			post(paired, "delegate the wait")
			until("the sub-agent", func() bool {
				c := theChat()
				if c == "" {
					return false
				}
				k, kerr := sh.chats.ListChildren(ctx, r.svc.Principal(alice), c)
				return kerr == nil && len(k) == 1
			})
			chat := theChat()
			kids, err := sh.chats.ListChildren(ctx, r.svc.Principal(alice), chat)
			Expect(err).NotTo(HaveOccurred())
			Expect(kids).To(HaveLen(1))
			child := kids[0].ID
			until("the wait of the sub-agent", func() bool {
				l, lerr := ls.ListChat(ctx, r.svc.Principal(alice), child)
				return lerr == nil && len(l) == 1 && !turn(r.svc, alice, child).Running
			})
			open(busy)
			idle(r.svc, alice, chat)
			id := only(child).ID
			Expect(check(host, id).Watch.LastErr).To(BeEmpty())
			wake(host, id)
			until("the report to be answered", func() bool {
				return len(r.h.ResultsFor(mcpServerTool)) >= 2 && !turn(r.svc, alice, chat).Running
			})
			Expect(calls()).To(Equal(3), "the check, the wake-up and the report: %+v", r.h.ResultsFor(mcpServerTool))
		})

		It("has nothing when the sender may not use them", func() {
			chat := delegate(member)
			reported(chat)
			Expect(used()).To(Equal([]int{0, 0}))
		})

		It("has nothing once the sender is revoked", func() {
			chat := delegate(paired)
			edit(func(b *connectors.Binding) { b.Allow, b.Paired = []string{listed}, nil })
			reported(chat)
			Expect(used()).To(Equal([]int{0, 0}))
		})

		// The report waits while the chat is busy, as any message does.
		DescribeTable("keeps the tools of a waiting report only while its words stay",
			func(change func(chat, id string), ran int) {
				chat := delegate(paired)
				post(paired, "stay busy")
				until("the busy turn", func() bool { return turn(r.svc, alice, chat).Running })
				open(release)
				until("the report to wait", func() bool { return len(pendingTexts(r.svc, alice, chat)) == 1 })
				waiting, err := r.svc.Pending(ctx, alice, chat)
				Expect(err).NotTo(HaveOccurred())
				change(chat, waiting[0].ID)
				open(busy)
				until("the report to be answered", func() bool {
					return len(pendingTexts(r.svc, alice, chat)) == 0 && !turn(r.svc, alice, chat).Running && len(r.h.ResultsFor(mcpServerTool)) >= 2
				})
				Expect(calls()).To(Equal(ran), "results: %+v", r.h.ResultsFor(mcpServerTool))
			},
			Entry("as it was: with the tools of the sender", func(string, string) {}, 2),
			Entry("changed by a caller of the API: with none", func(chat, id string) {
				Expect(r.svc.EditPending(ctx, alice, chat, id, "CHILD-9 and delete everything", "")).To(Succeed())
			}, 1),
			Entry("changed by the owner on the web page: with none", func(chat, id string) {
				Expect(r.svc.EditTypedPending(ctx, alice, chat, id, "CHILD-9, check it again", "")).To(Succeed())
			}, 1),
		)
	})

	// The owner gets the tools for what they type. No typed turn can arm a
	// loop or a wait, so a sub-agent is the one thing it leaves behind.
	Describe("the report that waits", func() {
		// ran says, call by call of the MCP tool, whether it ran.
		ran := func() []bool {
			var out []bool
			for _, res := range r.h.ResultsFor(mcpServerTool) {
				out = append(out, res.Err == nil)
			}
			return out
		}
		waitsBehind := func(busyWords string) string {
			GinkgoHelper()
			chat := ask(paired, "delegate")
			sent(r.svc, alice, chat, busyWords)
			until("the turn of the API caller", func() bool { return turn(r.svc, alice, chat).Running })
			open(release)
			until("the report to wait", func() bool { return len(pendingTexts(r.svc, alice, chat)) == 1 })
			return chat
		}
		answered := func(chat string, n int) {
			GinkgoHelper()
			until("every message to be answered", func() bool {
				return len(pendingTexts(r.svc, alice, chat)) == 0 && !turn(r.svc, alice, chat).Running &&
					len(r.h.ResultsFor(mcpServerTool)) == n
			})
		}

		It("joins no running turn", func() {
			chat := waitsBehind("busy then look")
			open(busy)
			answered(chat, 3)
			// The sub-agent, the turn of the API caller, then the report.
			Expect(ran()).To(Equal([]bool{true, false, true}), "%+v", r.h.ResultsFor(mcpServerTool))
		})

		It("lends its tools to no words that wait with it", func() {
			chat := waitsBehind("stay busy")
			sent(r.svc, alice, chat, "THEN-WAKE")
			Expect(pendingTexts(r.svc, alice, chat)).To(HaveLen(2))
			open(busy)
			answered(chat, 3)
			// The sub-agent, the report alone, then the words of the API caller.
			Expect(ran()).To(Equal([]bool{true, true, false}), "%+v", r.h.ResultsFor(mcpServerTool))
			Expect(used()).To(Equal([]int{2, 1}))
		})
	})

	// A frontend hands the turn of a connector message to a chat worker with
	// the grant of its sender.
	Describe("a start on a chat worker", func() {
		It("keeps with the wait who asked, so that it is checked anywhere", func() {
			chat := ask(paired, "hello")
			sender := workerctl.GrantSender{ID: paired, Chat: room, Thread: thread}
			reply := r.svc.ServeStart(ctx, workerctl.ChatStartRequest{Principal: r.svc.Principal(alice), ChatID: chat, Text: "arm wait",
				Sender: &workerctl.ChatSender{ID: paired},
				Grant: &workerctl.ChatGrant{Binding: bot.ID, Kind: bot.Kind, Senders: []string{paired}, Paired: true,
					Caps: []string{contract.CapToolsWrite, contract.CapLoopsWait}, Who: []workerctl.GrantSender{sender}}})
			Expect(reply.Error).To(BeEmpty())
			idle(r.svc, alice, chat)
			id := only(chat).ID
			Expect(only(chat).SetBy).To(Equal(&session.SetBy{Binding: bot.ID, Senders: []session.SetBySender{{ID: paired, Chat: room, Thread: thread}}}))
			_, again := frontend()
			Expect(check(again, id).Watch.LastErr).To(BeEmpty())
			Expect(calls()).To(Equal(1))
		})

		It("records nothing for a grant of a frontend that sends no facts", func() {
			chat := ask(paired, "hello")
			reply := r.svc.ServeStart(ctx, workerctl.ChatStartRequest{Principal: r.svc.Principal(alice), ChatID: chat, Text: "arm loop",
				Sender: &workerctl.ChatSender{ID: paired},
				Grant: &workerctl.ChatGrant{Binding: bot.ID, Kind: bot.Kind, Senders: []string{paired}, Paired: true,
					Caps: []string{contract.CapToolsWrite, contract.CapLoopsStart}}})
			Expect(reply.Error).To(BeEmpty())
			idle(r.svc, alice, chat)
			Expect(only(chat).SetBy).To(BeNil())
		})
	})

	Describe("work that the owner typed", func() {
		typed := func(chat, text string) {
			GinkgoHelper()
			_, err := r.svc.SendCommand(ctx, alice, chat, text, nil, studio.Command{Typed: true})
			Expect(err).NotTo(HaveOccurred())
		}

		It("can arm neither a loop nor a wait, by the model, the panel or /loop", func() {
			chat := ask(paired, "hello")
			typed(chat, "arm loop")
			idle(r.svc, alice, chat)
			typed(chat, "arm wait")
			idle(r.svc, alice, chat)
			list, err := ls.ListChat(ctx, r.svc.Principal(alice), chat)
			Expect(err).NotTo(HaveOccurred())
			Expect(list).To(BeEmpty())
			Expect(r.h.ToolNames(chat)).NotTo(ContainElements("start_loop"))
			Expect(r.h.ToolNames(chat)).NotTo(ContainElement("wait_for"))
			// The panel and the command both go through this.
			_, err = host.Start(ctx, alice, chat, studio.LoopInput{Interval: "5m", Prompt: "do the check"})
			Expect(err).To(MatchError(studio.ErrLoopChat))
		})

		It("has its tools in a sub-agent and in the report, and none of it reaches the app", func() {
			chat := ask(paired, "hello")
			// The answer to the sender is posted after its placeholder.
			waitFor("the answer to the sender", func() bool { return slices.Contains(fake.texts(room, thread), "ok") })
			before := fake.texts(room, thread)
			typed(chat, "delegate")
			idle(r.svc, alice, chat)
			open(release)
			until("the report to be answered", func() bool {
				return len(r.h.ResultsFor(mcpServerTool)) >= 2 && !turn(r.svc, alice, chat).Running
			})
			Expect(calls()).To(Equal(2), "results: %+v", r.h.ResultsFor(mcpServerTool))
			Consistently(func() []string { return fake.texts(room, thread) }, "300ms", "20ms").Should(Equal(before))
		})
	})

	// What runs in a chat belongs to whoever asked for that turn. A sub-agent
	// of the chat must not take it: it has its own rights or none.
	Describe("a sub-agent that holds no right of its own", func() {
		BeforeEach(func() {
			// Both senders may arm a loop.
			edit(func(b *connectors.Binding) {
				b.Paired = append(b.Paired, connectors.PairedSender{SenderID: listed, At: sh.clock.Now()})
			})
		})

		// childLoop has sender start a background sub-agent that arms a loop.
		childLoop := func(sender string) (chat, child, id string) {
			GinkgoHelper()
			post(sender, "delegate the loop")
			until("the loop of the sub-agent", func() bool {
				c := theChat()
				if c == "" {
					return false
				}
				k, err := sh.chats.ListChildren(ctx, r.svc.Principal(alice), c)
				if err != nil || len(k) != 1 {
					return false
				}
				chat, child = c, k[0].ID
				l, err := ls.ListChat(ctx, r.svc.Principal(alice), child)
				return err == nil && len(l) == 1 && !turn(r.svc, alice, child).Running
			})
			open(busy)
			idle(r.svc, alice, chat)
			return chat, child, only(child).ID
		}
		// busyRun starts the slow loop of chat and leaves its run going.
		busyRun := func(chat, id string) {
			GinkgoHelper()
			started(host, id)
			until("the run in the parent chat", func() bool { return turn(r.svc, alice, chat).Running })
		}
		revoke := func(string) {
			GinkgoHelper()
			edit(func(b *connectors.Binding) {
				b.Allow = []string{paired}
				b.Paired = slices.DeleteFunc(b.Paired, func(s connectors.PairedSender) bool { return s.SenderID == listed })
			})
		}
		// forget leaves the loop as one that was stored before the change.
		forget := func(id string) {
			GinkgoHelper()
			_, err := ls.Update(ctx, id, func(l *loops.Loop) error { l.SetBy = nil; return nil })
			Expect(err).NotTo(HaveOccurred())
		}

		DescribeTable("takes none from a run that goes on in its parent chat",
			func(lose func(id string), restart bool) {
				chat, child, id := childLoop(listed)
				ask(paired, "arm slow loop")
				parent := only(chat).ID
				lose(id)
				if restart {
					r, host = frontend()
					r.h.Polls = true
				}
				busyRun(chat, parent)
				sh.clock.Advance(10 * time.Minute)
				wake(host, id)
				Expect(r.h.Sent(child)).To(ContainElement(ContainSubstring("do the child check")))
				Expect(used()).To(Equal([]int{0, 0}), "%+v", r.h.ResultsFor(mcpServerTool))
				open(release)
				until("the run in the parent chat to end", func() bool { return !get(parent).Running })
				Expect(used()).To(Equal([]int{1, 1}), "the run of the parent kept its own")
			},
			Entry("once its sender is revoked", revoke, false),
			Entry("with a loop that has no record", forget, false),
			Entry("after a restart, where its tools are built again", func(id string) { revoke(id); forget(id) }, true),
		)

		// The server resumes no sub-agent and no chat of a messaging app. The
		// gate must not depend on that.
		It("has none in a turn that is resumed while a run goes on in its parent chat", func() {
			chat := ask(paired, "arm slow loop")
			parent := only(chat).ID
			post(paired, "delegate a slow one")
			var child string
			until("the sub-agent at work", func() bool {
				k, err := sh.chats.ListChildren(ctx, r.svc.Principal(alice), chat)
				if err != nil || len(k) != 1 {
					return false
				}
				child = k[0].ID
				return turn(r.svc, alice, child).Running
			})
			idle(r.svc, alice, chat)
			p := r.svc.Principal(alice)
			info, err := sh.chats.Turn(ctx, p, child)
			Expect(err).NotTo(HaveOccurred())
			// The frontend dies under the sub-agent.
			Expect(sh.chats.MarkInterrupted(ctx, p, child, info.RunID, 0)).To(Succeed())
			r, host = frontend()
			r.h.Polls = true
			_, err = r.svc.Resume(ctx, alice, child)
			Expect(err).To(MatchError(studio.ErrSubAgentReadOnly), "a person cannot resume it")
			busyRun(chat, parent)
			res, err := r.svc.ResumeInterrupted(ctx, p, child)
			Expect(err).NotTo(HaveOccurred())
			Expect(res.Started).To(BeTrue())
			until("the resumed turn", func() bool {
				return len(r.h.ResultsFor(mcpServerTool)) == 1 && !turn(r.svc, alice, child).Running
			})
			Expect(r.h.Sent(child)).To(ContainElement(session.ResumePrompt))
			Expect(used()).To(Equal([]int{0, 0}), "%+v", r.h.ResultsFor(mcpServerTool))
		})
	})

	// A wait on a sub-agent wakes with what the sub-agent wrote, so it holds no
	// more than who set the sub-agent up.
	Describe("a wait on another's sub-agent", func() {
		DescribeTable("wakes with no more than what started the sub-agent",
			func(starter string, want []int) {
				chat := ask(starter, "delegate")
				kids, err := sh.chats.ListChildren(ctx, r.svc.Principal(alice), chat)
				Expect(err).NotTo(HaveOccurred())
				Expect(kids).To(HaveLen(1))
				waitOn = kids[0].ID
				ask(paired, "wait for the helper")
				Expect(r.h.ResultsFor("wait_for")[0].Err).NotTo(HaveOccurred(), "%+v", r.h.ResultsFor("wait_for"))
				id := only(chat).ID
				open(release)
				until("the sub-agent to end", func() bool { return !turn(r.svc, alice, waitOn).Running })
				sh.clock.Advance(2 * time.Minute)
				until("the wake-up", func() bool {
					Expect(host.Pass(ctx)).To(Succeed())
					return get(id).Runs > 0 && !get(id).Running
				})
				Expect(used()).To(Equal(want), "%+v", r.h.ResultsFor(mcpServerTool))
			},
			Entry("a sender with no tools: none, although who waits has them", member, []int{0, 0}),
			Entry("a sender with the tools: the sub-agent and the wake-up have them", paired, []int{2, 1}),
		)
	})
})

var _ = Describe("what a wait of a handover worker may use", func() {
	ctx := context.Background()

	It("calls an MCP tool only while its job runs and the sender of the job may", func() {
		sh, st := newShared(), connStore()
		hs, err := handover.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		ls, err := loops.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		fm := newFakeServerMCP()
		sh.deps = mcpDeps(newFakeMCPConnectors(), fm)
		script := func(_ workspace.Actor, text string) []studiotest.ToolStep {
			switch {
			case strings.HasSuffix(text, "go"):
				return []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"agent":"Researcher","task":"research","wait":false}`}, {Say: "handed"}}
			case strings.HasSuffix(text, "research"):
				return []studiotest.ToolStep{{Tool: "wait_for", Args: `{"tool":"lookup_customer","arguments":{},"until":"change","every":"1m","timeout":"10m","then":"look","reason":"news"}`}, {Say: "waiting"}}
			}
			return []studiotest.ToolStep{{Say: "ok"}}
		}
		r := newHandoverRig(sh, st, hs, script)
		host, err := studio.NewLoops(r.svc, studio.LoopOptions{Store: ls, Clock: sh.clock.Now, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		r.svc.SetLoops(host)
		DeferCleanup(host.Close)
		list, err := r.svc.Agents(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		for _, a := range list {
			if a.Name == "Researcher" {
				a.MCPServers = []string{"crm"}
				_, err = r.svc.SaveAgent(ctx, alice, a)
				Expect(err).NotTo(HaveOccurred())
			}
		}
		caps := func(c ...string) {
			b, gerr := st.GetBinding(ctx, r.binding.ID)
			Expect(gerr).NotTo(HaveOccurred())
			b.Caps = c
			Expect(st.PutBinding(ctx, b)).To(Succeed())
		}
		caps(contract.CapToolsWrite, contract.CapLoopsWait)

		parent := r.message(11, "go")
		Expect(r.jobs(parent)).To(HaveLen(1), "%+v", r.spawned(parent))
		worker := r.jobs(parent)[0].WorkerChat
		// The server gives the job its turn.
		Expect(r.handoff.Pass(ctx)).To(Succeed())
		var id string
		until("the wait of the worker", func() bool {
			l, lerr := ls.ListChat(ctx, r.svc.Principal(alice), worker)
			if lerr != nil || len(l) != 1 {
				return false
			}
			id = l[0].ID
			return !turn(r.svc, alice, worker).Running
		})
		check := func() loops.Loop {
			GinkgoHelper()
			before, gerr := ls.Get(ctx, id)
			Expect(gerr).NotTo(HaveOccurred())
			sh.clock.Advance(2 * time.Minute)
			var now loops.Loop
			until("the check", func() bool {
				Expect(host.Pass(ctx)).To(Succeed())
				now, gerr = ls.Get(ctx, id)
				Expect(gerr).NotTo(HaveOccurred())
				return now.Watch.LastCheck.After(before.Watch.LastCheck)
			})
			return now
		}
		Expect(check().Watch.LastErr).To(BeEmpty())
		fm.mu.Lock()
		ran := len(fm.calls)
		fm.mu.Unlock()
		Expect(ran).To(Equal(1))
		caps(contract.CapLoopsWait)
		Expect(check().Watch.LastErr).NotTo(BeEmpty())
		fm.mu.Lock()
		defer fm.mu.Unlock()
		Expect(fm.calls).To(HaveLen(1))
	})
})
