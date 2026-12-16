package studio_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/loops"
	"github.com/mudler/LocalAI/core/services/studio/proposals"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/studiobot"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// placeAddon is a connector add-on of a made-up platform that records where
// every call of the host goes.
type placeAddon struct {
	mu sync.Mutex
	// refuse is how many notices of a restart the platform still refuses;
	// refused counts the ones it did.
	refuse, refused int
	next            int
	ops             []contract.ConnectorRequest
}

func (a *placeAddon) Connector(ctx context.Context, req contract.ConnectorRequest) (contract.ConnectorResponse, error) {
	if req.Op == contract.ConnectorOpPoll {
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Millisecond):
		}
		return contract.ConnectorResponse{NextOffset: req.Offset}, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.refuse > 0 && req.Thread == "8" && strings.Contains(req.Text, "send your message again") {
		a.refuse--
		a.refused++
		return contract.ConnectorResponse{}, errors.New("the add-on is not up yet")
	}
	a.ops = append(a.ops, req)
	a.next++
	return contract.ConnectorResponse{MessageID: fmt.Sprintf("out%d", a.next)}, nil
}

// at is what went to the thread: the texts of the calls with the op, or the
// file names for send_file.
func (a *placeAddon) at(thread string, ops ...string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, r := range a.ops {
		if r.Thread != thread || !slices.Contains(ops, r.Op) {
			continue
		}
		if r.Op == contract.ConnectorOpSendFile && r.Transfer != nil {
			out = append(out, r.Transfer.Name)
			continue
		}
		out = append(out, r.Text)
	}
	return out
}

func (a *placeAddon) said(thread string) string {
	return strings.Join(a.at(thread, contract.ConnectorOpSend, contract.ConnectorOpEdit), "\n")
}

// brokenHarness cannot open a session while broken is set, so a turn does not
// start.
type brokenHarness struct {
	session.Harness
	broken atomic.Bool
}

func (h *brokenHarness) Start(ctx context.Context, env session.HarnessEnv) (session.HarnessSession, error) {
	if h.broken.Load() {
		return nil, errors.New("the harness is broken")
	}
	return h.Harness.Start(ctx, env)
}

// brokenPlaces cannot keep the place of a chat while broken is set.
type brokenPlaces struct {
	connectors.Store
	broken atomic.Bool
}

func (p *brokenPlaces) SetChat(ctx context.Context, binding, sender, chat string) error {
	if p.broken.Load() && strings.HasPrefix(sender, "place:") {
		return errors.New("the store is broken")
	}
	return p.Store.SetChat(ctx, binding, sender, chat)
}

// brokenQueue fails to queue a message while broken is set.
type brokenQueue struct {
	store.Store
	mu     sync.Mutex
	broken bool
}

func (q *brokenQueue) AddPendingFrom(ctx context.Context, principal, chatID, text string, sender *session.Sender) (store.Pending, error) {
	q.mu.Lock()
	broken := q.broken
	q.mu.Unlock()
	if broken {
		return store.Pending{}, errors.New("the queue is broken")
	}
	return q.Store.AddPendingFrom(ctx, principal, chatID, text, sender)
}

var _ = Describe("a chat that is written from two threads", func() {
	ctx := context.Background()
	var (
		fake         *placeAddon
		sh           *shared
		r            *connRig
		b            connectors.Binding
		holdA, holdB chan struct{}
		openA, openB func()
		queue        *brokenQueue
		harness      *brokenHarness
		places       *brokenPlaces
		holdChild    chan struct{}
		openChild    func()
		failA        *atomic.Bool
		proposing    bool
		lead         func(context.Context) bool
	)
	BeforeEach(func() { proposing, lead = false, nil })
	gate := func() (chan struct{}, func()) {
		ch := make(chan struct{})
		var once sync.Once
		open := func() { once.Do(func() { close(ch) }) }
		return ch, open
	}
	script := func(a, bb, child chan struct{}, fail *atomic.Bool) func(workspace.Actor, string) []studiotest.ToolStep {
		return func(_ workspace.Actor, text string) []studiotest.ToolStep {
			switch {
			case strings.Contains(text, "Sub-agent finished"):
				return []studiotest.ToolStep{{Tool: "send_message", Args: `{"text":"note of the report"}`}, {Say: "reporting"}}
			case strings.Contains(text, "child work"):
				return []studiotest.ToolStep{{Block: child}, {Say: "child result"}}
			case strings.Contains(text, "delegate"):
				return []studiotest.ToolStep{{Tool: "spawn_agent", Args: `{"task":"child work","wait":false}`}, {Say: "delegated"}}
			case strings.Contains(text, "timer"):
				return []studiotest.ToolStep{{Tool: "start_loop", Args: armArgs}, {Say: "armed"}}
			case strings.Contains(text, "Check the download"):
				return []studiotest.ToolStep{{Say: "checked"}}
			case strings.Contains(text, "propose"):
				return []studiotest.ToolStep{{Tool: "propose_change", Args: proposeArgs("memory", "channel", "index.md", "- standup\n", "Standup time")}, {Say: "asked"}}
			case strings.Contains(text, "tell"):
				return []studiotest.ToolStep{{Tool: "send_message", Args: `{"text":"note of tell"}`}, {Say: "told"}}
			case strings.Contains(text, "alpha") && fail.Load():
				return []studiotest.ToolStep{{Block: a}, {Err: errors.New("boom")}}
			case strings.Contains(text, "warm"):
				return []studiotest.ToolStep{{Say: "warmed"}}
			case strings.Contains(text, "alpha"):
				return []studiotest.ToolStep{
					write("/out/alpha.txt", "a"), {Block: a},
					{Tool: "send_message", Args: `{"text":"note of alpha"}`}, {Say: "answer alpha"},
				}
			case strings.Contains(text, "bravo"):
				return []studiotest.ToolStep{write("/out/bravo.txt", "b"), {Block: bb}, {Say: "answer bravo"}}
			}
			return []studiotest.ToolStep{{Say: "ok"}}
		}
	}
	setup := func(h *studiotest.GateHarness, in studio.ConnectorInput) {
		fake = &placeAddon{}
		sh = changeShared(grantAll)
		queue = &brokenQueue{Store: sh.chats}
		sh.chats = queue
		props, err := proposals.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		prev := sh.deps
		sh.deps = func(d *studio.Deps) {
			prev(d)
			d.Proposals = props
			if h != nil {
				d.Harness = h
			}
			harness = &brokenHarness{Harness: d.Harness}
			d.Harness = harness
		}
		holdChild, openChild = gate()
		DeferCleanup(openChild)
		failA = &atomic.Bool{}
		holdA, openA = gate()
		holdB, openB = gate()
		DeferCleanup(openA)
		DeferCleanup(openB)
		kind := contract.ConnectorKind{ID: "chatty", Title: "Chatty", Delivery: contract.DeliveryPull}
		tr := studiobot.NewTransport(studiobot.Addon{ID: "chat-addon", Kind: kind, Runtime: fake,
			Files: &contract.ConnectorFiles{Send: &contract.FileAbility{MaxBytes: 1 << 20}}})
		places = &brokenPlaces{Store: connStore()}
		r = newConnRigWith(sh, places, tr, script(holdA, holdB, holdChild, failA), lead)
		if proposing {
			r.svc.SetCapabilityGate(r.conns.CapabilityGate())
			r.grantBuiltins(contract.CapMemoryWrite)
		}
		in.Kind, in.Token, in.Allow = "chatty", "tok", []string{"11", "U1", "G1"}
		b = r.bind(in)
	}
	msg := func(sender, thread, id, text, replyTo string) contract.ConnectorMessage {
		return contract.ConnectorMessage{Chat: "C1", Thread: thread, Mention: true, MessageID: id, ReplyTo: replyTo, SenderID: sender, SenderName: "S" + sender, Text: text}
	}
	ingest := func(m contract.ConnectorMessage) {
		Expect(r.conns.Ingest(ctx, "chat-addon", contract.ConnectorInbound{BindingID: b.ID, ConnectorMessage: m})).To(Succeed())
	}
	idle := func() {
		Eventually(func() bool { return r.conns.RepliesActiveForTest() }, "10s", "10ms").Should(BeFalse())
	}
	// answerID is the ID of the first message of thread 7 that holds text: the
	// add-on names it in the ReplyTo of a reply.
	answerID := func(text string) string {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		for i, o := range fake.ops {
			switch {
			case o.Thread != "7" || !strings.Contains(o.Text, text):
			case o.Op == contract.ConnectorOpEdit:
				return o.MessageID
			case o.Op == contract.ConnectorOpSend:
				return fmt.Sprintf("out%d", i+1)
			}
		}
		Fail("no answer holds " + text)
		return ""
	}
	// warm makes the chat of thread 7 and returns the ID of the answer in it,
	// which a reply from another thread names.
	warm := func() string {
		ingest(msg("11", "7", "m1", "warm", ""))
		waitFor("the first answer", func() bool { return strings.Contains(fake.said("7"), "warmed") })
		idle()
		return answerID("warmed")
	}
	thread := studio.ConnectorInput{Conversation: connectors.ConversationThread, Reply: connectors.ReplyProgress}

	It("sends each answer, preview, typing, file and tool message to the thread that asked", func() {
		setup(nil, thread)
		answer := warm()
		ingest(msg("11", "7", "m2", "alpha", ""))
		waitFor("the preview of alpha", func() bool { return strings.Contains(fake.said("7"), "write_file") })
		ingest(msg("U1", "8", "m3", "bravo", answer))
		Expect(r.svc.List(ctx, alice, 10)).To(HaveLen(1), "the reply goes on in the chat of the answer")
		Expect(fake.at("8", contract.ConnectorOpSend, contract.ConnectorOpEdit, contract.ConnectorOpTyping)).To(BeEmpty(),
			"nothing of the turn of alpha shows in the other thread")

		openA()
		waitFor("the preview of bravo", func() bool { return strings.Contains(fake.said("8"), "write_file") })
		Expect(fake.at("8", contract.ConnectorOpTyping)).NotTo(BeEmpty())
		openB()
		waitFor("the answer of bravo", func() bool { return strings.Contains(fake.said("8"), "answer bravo") })
		idle()

		Expect(fake.said("7")).To(ContainSubstring("answer alpha"))
		Expect(fake.said("7")).To(ContainSubstring("note of alpha"))
		Expect(fake.said("7")).NotTo(ContainSubstring("bravo"))
		Expect(fake.said("8")).NotTo(ContainSubstring("alpha"))
		Expect(fake.at("7", contract.ConnectorOpSendFile)).To(Equal([]string{"alpha.txt"}))
		Expect(fake.at("8", contract.ConnectorOpSendFile)).To(Equal([]string{"bravo.txt"}))
	})

	It("keeps a message of another thread out of the running turn, also at its next model request", func() {
		h := studiotest.NewGateHarness()
		setup(h, studio.ConnectorInput{Conversation: connectors.ConversationThread})
		h.Gate <- struct{}{}
		ingest(msg("11", "7", "m1", "warm", ""))
		waitFor("the first answer", func() bool { return fake.said("7") != "" })
		idle()

		ingest(msg("11", "7", "m2", "alpha", ""))
		waitFor("the turn of alpha", func() bool { return len(h.Sent()) == 2 })
		ingest(msg("U1", "8", "m3", "bravo", answerID("warmdone")))
		Expect(r.svc.List(ctx, alice, 10)).To(HaveLen(1), "the reply goes on in the chat of the answer")
		h.Gate <- struct{}{}
		waitFor("the turn of bravo", func() bool { return len(h.Sent()) == 3 })
		Expect(h.Delivered()).To(BeEmpty())
		h.Gate <- struct{}{}
		waitFor("the answer of bravo", func() bool { return fake.said("8") != "" })
		idle()
		Expect(h.Sent()[2]).To(Equal("bravo"))
		Expect(fake.at("7", contract.ConnectorOpSend)).To(HaveExactElements(HaveSuffix("warmdone"), HaveSuffix("alphadone")))
		Expect(fake.at("8", contract.ConnectorOpSend)).To(HaveExactElements(HaveSuffix("bravodone")))
	})

	It("still lets a message of the same thread join the running turn", func() {
		h := studiotest.NewGateHarness()
		setup(h, studio.ConnectorInput{Conversation: connectors.ConversationThread})
		ingest(msg("11", "7", "m1", "alpha", ""))
		waitFor("the turn", func() bool { return len(h.Sent()) == 1 })
		ingest(msg("U1", "7", "m2", "and more", ""))
		h.Gate <- struct{}{}
		idle()
		Expect(h.Delivered()).To(Equal([][]string{{"and more"}}))
		Expect(h.Sent()).To(HaveLen(1))
		Expect(fake.at("7", contract.ConnectorOpSend)).To(HaveLen(1))
	})

	It("leaves the turn of one thread intact when a message of another cannot start", func() {
		setup(nil, thread)
		answer := warm()
		ingest(msg("11", "7", "m2", "alpha", ""))
		waitFor("the preview of alpha", func() bool { return strings.Contains(fake.said("7"), "write_file") })
		queue.mu.Lock()
		queue.broken = true
		queue.mu.Unlock()
		ingest(msg("U1", "8", "m3", "bravo", answer))
		Expect(fake.at("8", contract.ConnectorOpSend)).To(HaveLen(1), "the person is told")
		openA()
		waitFor("the answer of alpha", func() bool { return strings.Contains(fake.said("7"), "answer alpha") })
		idle()
		Expect(fake.said("7")).To(ContainSubstring("note of alpha"), "the grant of the running turn is kept")
		Expect(fake.said("8")).NotTo(ContainSubstring("alpha"))
	})
	chatID := func() string {
		l, err := r.svc.List(ctx, alice, 10)
		Expect(err).NotTo(HaveOccurred())
		// The sub-agent of a spec has a chat of its own.
		l = slices.DeleteFunc(l, func(c session.ChatRecord) bool { return c.ParentID != "" })
		Expect(l).To(HaveLen(1))
		return l[0].ID
	}
	queued := func() []store.Pending {
		p, err := r.svc.Pending(ctx, alice, chatID())
		Expect(err).NotTo(HaveOccurred())
		return p
	}
	// both holds the turn of alpha in thread 7 with a message of thread 8
	// waiting behind it.
	both := func() {
		answer := warm()
		ingest(msg("11", "7", "m2", "alpha", ""))
		waitFor("the turn of alpha", func() bool { return len(r.h.Sent(chatID())) == 2 })
		ingest(msg("U1", "8", "m3", "bravo", answer))
		Expect(queued()).To(HaveLen(1))
		openB()
	}

	It("answers the other thread after a Stop of the running turn", func() {
		setup(nil, thread)
		both()
		Expect(r.svc.Stop(ctx, alice, chatID())).To(Succeed())
		waitFor("the answer of bravo", func() bool { return strings.Contains(fake.said("8"), "answer bravo") })
		idle()
		Expect(fake.said("7")).NotTo(ContainSubstring("bravo"))
		Expect(fake.said("8")).NotTo(ContainSubstring("alpha"))
		Expect(queued()).To(BeEmpty())
	})

	It("answers the other thread after the running turn failed", func() {
		setup(nil, thread)
		failA.Store(true)
		both()
		openA()
		waitFor("the answer of bravo", func() bool { return strings.Contains(fake.said("8"), "answer bravo") })
		idle()
		Expect(fake.said("7")).NotTo(ContainSubstring("bravo"))
		Expect(fake.said("8")).NotTo(ContainSubstring("boom"))
		Expect(queued()).To(BeEmpty())
	})

	It("tells the other thread when its turn cannot start after a Stop", func() {
		setup(nil, thread)
		both()
		harness.broken.Store(true)
		Expect(r.svc.Stop(ctx, alice, chatID())).To(Succeed())
		waitFor("the notice", func() bool { return strings.Contains(fake.said("8"), "because of an error") })
		idle()
		Expect(queued()).To(BeEmpty())
	})

	It("tells the sender of a waiting message when the turn is lost in a restart", func() {
		h := studiotest.NewGateHarness()
		setup(h, studio.ConnectorInput{Conversation: connectors.ConversationThread})
		ingest(msg("11", "7", "m1", "alpha", ""))
		waitFor("the turn", func() bool { return len(h.Sent()) == 1 })
		ingest(msg("11", "7", "m2", "warm", ""))
		h.Gate <- struct{}{}
		idle()
		ingest(msg("11", "7", "m3", "alpha again", ""))
		waitFor("the second turn", func() bool { return len(h.Sent()) == 2 })
		ingest(msg("U1", "8", "m4", "bravo", answerID("alphadone")))
		Expect(queued()).To(HaveLen(1))
		n, err := r.svc.ReapStale(ctx, -time.Minute)
		Expect(err).NotTo(HaveOccurred())
		Expect(n).To(Equal(1))
		waitFor("the notice", func() bool { return strings.Contains(fake.said("8"), "send your message again") })
		Expect(queued()).To(BeEmpty())
		h.Gate <- struct{}{}
	})

	It("answers the report of a sub-agent where the sub-agent was asked for", func() {
		setup(nil, thread)
		answer := warm()
		ingest(msg("11", "7", "m2", "delegate", ""))
		waitFor("the answer", func() bool { return strings.Contains(fake.said("7"), "delegated") })
		idle()
		ingest(msg("U1", "8", "m3", "bravo", answer))
		openChild()
		Eventually(queued, "10s", "10ms").Should(HaveLen(1), "the report waits behind the turn of bravo")
		openB()
		waitFor("the report", func() bool { return strings.Contains(fake.said("7")+fake.said("8"), "reporting") })
		idle()
		Expect(fake.said("7")).To(ContainSubstring("reporting"))
		// No sender started the report turn, so send_message is refused in
		// it, also when it waited behind the turn of another sender.
		Expect(fake.said("7")).NotTo(ContainSubstring("note of the report"))
		Expect(fake.said("8")).NotTo(ContainSubstring("report"))
	})

	It("runs a loop for the thread that armed it", func() {
		proposing = true
		in := thread
		in.Caps = []string{contract.CapLoopsStart, contract.CapLoopsWait}
		setup(nil, in)
		ls, err := loops.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		host, err := studio.NewLoops(r.svc, studio.LoopOptions{Store: ls, Clock: sh.clock.Now})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(host.Close)
		r.svc.SetLoops(host)
		answer := warm()
		ingest(msg("11", "7", "m2", "timer", ""))
		waitFor("the answer", func() bool { return strings.Contains(fake.said("7"), "armed") })
		idle()
		Expect(host.List(ctx, alice, chatID())).To(HaveLen(1))
		ingest(msg("U1", "8", "m3", "tell", answer))
		waitFor("the other answer", func() bool { return strings.Contains(fake.said("8"), "told") })
		idle()
		sh.clock.Advance(3 * time.Minute)
		Expect(host.Pass(ctx)).To(Succeed())
		waitFor("the run of the loop", func() bool { return len(r.h.Sent(chatID())) == 4 })
		idle()
		// What the run asks or posts by place goes where the loop was armed.
		_, at, ok := r.conns.PlaceOf(ctx, b.ID, chatID())
		Expect(ok).To(BeTrue())
		Expect(at).To(Equal("7"))
	})

	It("takes the yes to a proposal in the thread that was asked, after a turn of another", func() {
		proposing = true
		setup(nil, thread)
		answer := warm()
		ingest(msg("11", "7", "m2", "propose", ""))
		waitFor("the answer", func() bool { return strings.Contains(fake.said("7"), "asked") })
		idle()
		ingest(msg("U1", "8", "m3", "tell", answer))
		waitFor("the other answer", func() bool { return strings.Contains(fake.said("8"), "told") })
		idle()
		status := func() contract.ProposalStatus {
			l, err := r.svc.Changes().List(ctx, alice)
			Expect(err).NotTo(HaveOccurred())
			Expect(l).To(HaveLen(1))
			return l[0].Status
		}
		ingest(msg("U1", "8", "m4", "yes", answer))
		idle()
		Expect(status()).To(Equal(contract.ProposalPending), "the other thread was not asked")
		ingest(msg("11", "7", "m5", "yes", ""))
		Expect(status()).To(Equal(contract.ProposalApplied))
	})

	It("writes nothing to the thread before when it cannot keep the new place", func() {
		setup(nil, thread)
		answer := warm()
		places.broken.Store(true)
		ingest(msg("U1", "8", "m3", "tell", answer))
		waitFor("the answer", func() bool { return strings.Contains(fake.said("8"), "told") })
		idle()
		Expect(fake.said("7")).NotTo(ContainSubstring("note of tell"))
	})

	It("keeps a direct message separate from an unclassified room during a turn", func() {
		setup(nil, studio.ConnectorInput{})
		group := contract.ConnectorMessage{Chat: "G1", Mention: true, MessageID: "g1", SenderID: "11", SenderName: "S", Text: "alpha"}
		ingest(group)
		waitFor("the turn of alpha", func() bool {
			l, _ := r.svc.List(ctx, alice, 10)
			return len(l) == 1 && len(r.h.Sent(l[0].ID)) == 1
		})
		roomID := chatID()
		ingest(contract.ConnectorMessage{Chat: "D11", Direct: true, MessageID: "d1", SenderID: "11", SenderName: "S", Text: "bravo"})
		Expect(r.svc.List(ctx, alice, 10)).To(HaveLen(2))
		Expect(r.svc.Pending(ctx, alice, roomID)).To(BeEmpty())
		p, err := r.svc.AddonConversationPlace(ctx, alice, roomID)
		Expect(err).NotTo(HaveOccurred())
		Expect(p.Reason).To(Equal(contract.ConversationShared))
		openA()
		openB()
		idle()
	})

	It("tells the other thread when its turn cannot start after the running one finished", func() {
		setup(nil, thread)
		both()
		harness.broken.Store(true)
		openA()
		waitFor("the notice", func() bool { return strings.Contains(fake.said("8"), "because of an error") })
		idle()
		Expect(queued()).To(BeEmpty())
		harness.broken.Store(false)
		ingest(msg("U1", "8", "m9", "/new", ""))
		waitFor("the answer of /new", func() bool { return strings.Contains(fake.said("8"), "starts a new chat") })
		Expect(fake.said("8")).NotTo(ContainSubstring("still answering"))
	})

	// The frontend that ran the turn of alpha is gone before the connectors
	// of this one are up, so nothing could be told when the turn was reaped.
	It("tells the senders after a start that found the turn already lost", func() {
		h := studiotest.NewGateHarness()
		setup(h, studio.ConnectorInput{Conversation: connectors.ConversationThread})
		ingest(msg("11", "7", "m1", "warm", ""))
		waitFor("the turn", func() bool { return len(h.Sent()) == 1 })
		h.Gate <- struct{}{}
		idle()
		ingest(msg("11", "7", "m2", "alpha", ""))
		waitFor("the second turn", func() bool { return len(h.Sent()) == 2 })
		ingest(msg("U1", "8", "m4", "bravo", answerID("warm")))
		Expect(queued()).To(HaveLen(1))
		_, err := sh.chats.AddPendingTo(ctx, alice, chatID(), "a report", &session.Destination{Chat: "G9", Thread: "9"})
		Expect(err).NotTo(HaveOccurred())
		r.svc.SetConnectors(nil)
		_, err = r.svc.ReapStale(ctx, -time.Minute)
		Expect(err).NotTo(HaveOccurred())
		Expect(queued()).To(HaveLen(2))
		r.svc.SetConnectors(r.conns)
		r.conns.RecoverWaiting(ctx)
		waitFor("the notice", func() bool { return strings.Contains(fake.said("8"), "send your message again") })
		Expect(queued()).To(BeEmpty())
		Expect(fake.said("9")).To(BeEmpty(), "nobody sent the report")
		h.Gate <- struct{}{}
	})

	It("sends no file when files were turned off while the turn ran", func() {
		setup(nil, thread)
		warm()
		ingest(msg("11", "7", "m2", "alpha", ""))
		waitFor("the turn of alpha", func() bool { return len(r.h.Sent(chatID())) == 2 })
		cur, err := places.GetBinding(ctx, b.ID)
		Expect(err).NotTo(HaveOccurred())
		cur.FilesOff = true
		Expect(places.PutBinding(ctx, cur)).To(Succeed())
		before := len(fake.at("7", contract.ConnectorOpSendFile))
		openA()
		idle()
		Expect(fake.at("7", contract.ConnectorOpSendFile)).To(HaveLen(before))
	})

	// behind leaves a turn of thread 7 running with a message of thread 8
	// waiting, on a harness whose turns end only when told to.
	behind := func() *studiotest.GateHarness {
		h := studiotest.NewGateHarness()
		setup(h, studio.ConnectorInput{Conversation: connectors.ConversationThread})
		ingest(msg("11", "7", "m1", "warm", ""))
		waitFor("the turn", func() bool { return len(h.Sent()) == 1 })
		h.Gate <- struct{}{}
		idle()
		ingest(msg("11", "7", "m2", "alpha", ""))
		waitFor("the second turn", func() bool { return len(h.Sent()) == 2 })
		ingest(msg("U1", "8", "m4", "bravo", answerID("warm")))
		Expect(queued()).To(HaveLen(1))
		DeferCleanup(func() { close(h.Gate) })
		return h
	}
	reap := func() {
		n, err := r.svc.ReapStale(ctx, -time.Minute)
		Expect(err).NotTo(HaveOccurred())
		Expect(n).To(Equal(1))
	}

	// The line is what starts a message of a busy agent, on whichever
	// frontend has a free place: the message is alive there.
	DescribeTable("a lost turn whose chat waits in the line of its agent",
		func(several bool, left int) {
			if several {
				lead = func(context.Context) bool { return true }
			}
			behind()
			_, err := sh.chats.JoinWaitLine(ctx, alice, chatID(), r.agent.ID, 5, time.Hour)
			Expect(err).NotTo(HaveOccurred())
			r.svc.SetConnectors(nil)
			reap()
			r.svc.SetConnectors(r.conns)
			r.conns.RecoverWaiting(ctx)
			Expect(queued()).To(HaveLen(left))
		},
		Entry("keeps the message when other frontends share the database", true, 1),
		Entry("drops it when this process is the only one, whose line went with it", false, 0),
	)

	Describe("a notice that the platform refuses at first", func() {
		BeforeEach(func() { DeferCleanup(studio.RetryTellEveryForTest(10 * time.Millisecond)) })

		It("is tried again after a turn was reaped", func() {
			behind()
			fake.mu.Lock()
			fake.refuse = 2
			fake.mu.Unlock()
			reap()
			waitFor("the notice", func() bool { return strings.Contains(fake.said("8"), "send your message again") })
			Expect(queued()).To(BeEmpty())
		})

		It("is given up after a bounded number of tries", func() {
			behind()
			fake.mu.Lock()
			fake.refuse = 1000
			fake.mu.Unlock()
			reap()
			refused := func() int {
				fake.mu.Lock()
				defer fake.mu.Unlock()
				return fake.refused
			}
			Eventually(refused, "5s", "10ms").Should(Equal(12))
			Consistently(refused, "300ms", "10ms").Should(Equal(12))
		})
	})

})
