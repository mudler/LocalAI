package studio_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Two people of different standing write in one conversation. A turn may use
// only what every sender whose message it carries may use, so a message of the
// lower sender never runs under the grant of the higher one, whatever order
// the messages came in.
var _ = Describe("connector turns with senders of different standing", func() {
	const high, low = "U1", "U2" // high is paired with the bot, low is only on the allowlist

	type seen struct {
		grant studio.HeldGrantView
		ok    bool
	}
	// rig builds a binding with both senders in one shared chat. The script
	// records the grant the chat holds when each turn starts, by turn text.
	type rig struct {
		r       *connRig
		bot     *scriptedBot
		b       connectors.Binding
		release chan struct{}
		mu      sync.Mutex
		starts  map[string]seen
		chat    string
	}
	setup := func(mode string, block map[string]bool, fail map[string]bool) *rig {
		x := &rig{release: make(chan struct{}), starts: map[string]seen{}}
		sh, bot := newShared(), newScriptedBot()
		script := func(a workspace.Actor, text string) []studiotest.ToolStep {
			g, ok := x.r.svc.HeldGrantForTest(a.ChatID)
			x.mu.Lock()
			x.starts[text], x.chat = seen{g, ok}, a.ChatID
			x.mu.Unlock()
			switch {
			case fail[text]:
				return []studiotest.ToolStep{{Block: x.release}, {Err: errors.New("the model failed")}}
			case block[text]:
				return []studiotest.ToolStep{{Say: "ok " + text}, {Block: x.release}}
			}
			return []studiotest.ToolStep{{Say: "ok " + text}}
		}
		x.r = newConnRig(sh, connStore(), bot, script, func(context.Context) bool { return false })
		x.r.untrusted = true
		x.bot = bot
		x.b = x.r.bind(studio.ConnectorInput{Allow: []string{high, low}, Conversation: mode, Caps: contract.ConnectorCapabilityNames()})
		b, err := x.r.store.GetBinding(context.Background(), x.b.ID)
		Expect(err).NotTo(HaveOccurred())
		b.Paired = append(b.Paired, connectors.PairedSender{SenderID: high, At: sh.clock.Now().Add(-time.Hour)})
		Expect(x.r.store.PutBinding(context.Background(), b)).To(Succeed())
		DeferCleanup(func() {
			select {
			case <-x.release:
			default:
				close(x.release)
			}
		})
		return x
	}
	say := func(x *rig, who, text string, more ...func(*contract.ConnectorMessage)) {
		m := contract.ConnectorMessage{Chat: "500", Direct: true, SenderID: who, SenderName: who, Text: text, MessageID: "id-" + text}
		for _, f := range more {
			f(&m)
		}
		Expect(x.r.conns.Ingest(context.Background(), "telegram", contract.ConnectorInbound{BindingID: x.b.ID, ConnectorMessage: m})).To(Succeed())
	}
	started := func(x *rig, text string) seen {
		var s seen
		Eventually(func() bool {
			x.mu.Lock()
			defer x.mu.Unlock()
			var ok bool
			s, ok = x.starts[text]
			return ok
		}, "10s", "10ms").Should(BeTrue(), "the turn of %q started", text)
		return s
	}
	// onlyLow says a grant holds nothing that the low sender lacks.
	onlyLow := func(s seen) {
		GinkgoHelper()
		Expect(s.ok).To(BeTrue())
		Expect(s.grant.Paired).To(BeFalse(), "grant = %+v", s.grant)
		Expect(s.grant.Senders).To(ContainElement(low), "grant = %+v", s.grant)
	}

	It("runs a message of a single sender under that sender's grant, as before", func() {
		x := setup(connectors.ConversationChat, nil, nil)
		say(x, high, "alone")
		s := started(x, "alone")
		Expect(s.ok).To(BeTrue())
		Expect(s.grant.Senders).To(Equal([]string{high}))
		Expect(s.grant.Paired).To(BeTrue())
		Eventually(func() []string { return x.bot.answers() }, "10s").Should(ContainElement("ok alone"))

		say(x, low, "alone too")
		s = started(x, "alone too")
		Expect(s.grant.Senders).To(Equal([]string{low}))
		Expect(s.grant.Paired).To(BeFalse())
	})

	It("does not run a waiting message of the low sender under the grant of a high sender whose turn failed", func() {
		x := setup(connectors.ConversationChat, nil, map[string]bool{"first": true})
		say(x, high, "first")
		started(x, "first")
		say(x, low, "second") // waits behind the running turn
		close(x.release)      // the first turn fails
		Eventually(func() []string { return x.bot.answers() }, "10s").ShouldNot(BeEmpty())
		Eventually(func() bool { return !turn(x.r.svc, alice, x.chat).Running }, "10s", "10ms").Should(BeTrue())
		// The next message of the high sender takes the waiting one with it.
		say(x, high, "third")
		started(x, "second\n\nthird")
		x.mu.Lock()
		s := x.starts["second\n\nthird"]
		x.mu.Unlock()
		onlyLow(s)
		Expect(s.grant.Senders).To(ContainElement(high))
	})

	It("does not let a reply in another thread replace the grant of the running turn", func() {
		x := setup(connectors.ConversationThread, map[string]bool{"low runs": true}, nil)
		say(x, low, "start")
		started(x, "start")
		Eventually(func() []int64 { x.bot.mu.Lock(); defer x.bot.mu.Unlock(); return slices.Clone(x.bot.sentIDs) }, "10s").ShouldNot(BeEmpty())
		var answer string
		x.bot.mu.Lock()
		answer = strconv.FormatInt(x.bot.sentIDs[0], 10)
		x.bot.mu.Unlock()
		Eventually(func() bool { return x.r.conns.RepliesActiveForTest() }, "10s", "10ms").Should(BeFalse())

		// The low sender answers the bot: the turn blocks.
		say(x, low, "low runs", func(m *contract.ConnectorMessage) { m.ReplyTo = answer })
		started(x, "low runs")
		// The high sender replies to the first message, which is the same chat
		// under another key. The message waits; it must not change the turn.
		say(x, high, "high asks", func(m *contract.ConnectorMessage) { m.ReplyTo = "id-start" })
		Consistently(func() studio.HeldGrantView { g, _ := x.r.svc.HeldGrantForTest(x.chat); return g }, "500ms", "20ms").Should(And(
			HaveField("Paired", BeFalse()), HaveField("Senders", Equal([]string{low}))))

		close(x.release)
		s := started(x, "high asks")
		Expect(s.ok).To(BeTrue())
		Expect(s.grant.Senders).To(Equal([]string{high}))
	})

	It("routes the answer of a reply in another thread as before while the first turn runs", func() {
		x := setup(connectors.ConversationThread, map[string]bool{"a runs": true}, nil)
		say(x, low, "start")
		started(x, "start")
		Eventually(func() int { x.bot.mu.Lock(); defer x.bot.mu.Unlock(); return len(x.bot.sentIDs) }, "10s").Should(Equal(1))
		x.bot.mu.Lock()
		answer := strconv.FormatInt(x.bot.sentIDs[0], 10)
		x.bot.mu.Unlock()
		Eventually(func() bool { return x.r.conns.RepliesActiveForTest() }, "10s", "10ms").Should(BeFalse())

		say(x, low, "a runs", func(m *contract.ConnectorMessage) { m.ReplyTo, m.Thread = answer, "7" })
		started(x, "a runs")
		say(x, low, "b asks", func(m *contract.ConnectorMessage) { m.ReplyTo, m.Thread = "id-start", "8" })
		close(x.release)
		Eventually(func() []string { return x.bot.answers() }, "10s").Should(ContainElement("ok b asks"))
		x.bot.mu.Lock()
		defer x.bot.mu.Unlock()
		i := slices.Index(x.bot.sent, "ok b asks")
		// The answer follows the reply goroutine of the running turn, as it did
		// before grants were kept with the messages. This pins that the fix
		// leaves the routing as it was.
		Expect(x.bot.sentThr[i]).To(BeEquivalentTo(7))
	})

	It("keeps the grants of two chats apart", func() {
		x := setup(connectors.ConversationSender, map[string]bool{"from high": true, "from low": true}, nil)
		say(x, high, "from high", func(m *contract.ConnectorMessage) { m.Direct = true; m.Chat = high })
		say(x, low, "from low", func(m *contract.ConnectorMessage) { m.Direct = true; m.Chat = low })
		h, l := started(x, "from high"), started(x, "from low")
		Expect(h.grant.Senders).To(Equal([]string{high}))
		Expect(h.grant.Paired).To(BeTrue())
		Expect(l.grant.Senders).To(Equal([]string{low}))
		Expect(l.grant.Paired).To(BeFalse())
	})
})

// A chat worker keeps no grant of its own: the grant of a turn comes from the
// messages that the turn carries, whichever process runs it.
var _ = Describe("a chat worker with senders of different standing", func() {
	It("keeps the grant of the running turn when a message of a higher sender waits, and runs the waiting message under both", func() {
		ctx := context.Background()
		release := make(chan struct{})
		var mu sync.Mutex
		grants := map[string]studio.HeldGrantView{}
		var r *trigRig
		r = newShared().rig(func(a workspace.Actor, text string) []studiotest.ToolStep {
			g, _ := r.svc.HeldGrantForTest(a.ChatID)
			mu.Lock()
			grants[text] = g
			mu.Unlock()
			if text == "one" {
				return []studiotest.ToolStep{{Block: release}}
			}
			return []studiotest.ToolStep{{Say: "ok"}}
		}, studio.TriggerOptions{})
		DeferCleanup(func() {
			select {
			case <-release:
			default:
				close(release)
			}
		})
		rec, err := r.svc.Create(ctx, alice, studio.CreateInput{Model: "m"})
		Expect(err).NotTo(HaveOccurred())
		lowG := studio.HeldGrantView{Senders: []string{"U2"}, Caps: []string{contract.CapMemoryWrite}}
		highG := studio.HeldGrantView{Senders: []string{"U1"}, Caps: []string{contract.CapMemoryWrite, contract.CapToolsWrite}, Paired: true}

		_, _, e := r.svc.ServeStartForTest(ctx, alice, rec.ID, "one", "U2", lowG)
		Expect(e).To(BeEmpty())
		Eventually(func() bool { mu.Lock(); defer mu.Unlock(); _, ok := grants["one"]; return ok }, "10s", "10ms").Should(BeTrue())
		_, waiting, e := r.svc.ServeStartForTest(ctx, alice, rec.ID, "two", "U1", highG)
		Expect(e).To(BeEmpty())
		Expect(waiting).To(BeFalse())

		g, _ := r.svc.HeldGrantForTest(rec.ID)
		Expect(g.Paired).To(BeFalse(), "the running turn of the low sender holds %+v", g)
		Expect(g.Caps).NotTo(ContainElement(contract.CapToolsWrite))

		close(release)
		Eventually(func() bool { mu.Lock(); defer mu.Unlock(); _, ok := grants["two"]; return ok }, "10s", "10ms").Should(BeTrue())
		mu.Lock()
		two := grants["two"]
		mu.Unlock()
		Expect(two.Senders).To(Equal([]string{"U1"}))
		Expect(two.Paired).To(BeTrue())
	})
})
