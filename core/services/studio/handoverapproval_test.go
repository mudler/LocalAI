package studio_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/studiobot"
)

// holdAddon is a messaging add-on that keeps what it was asked to send, with
// the buttons.
type holdAddon struct {
	mu   sync.Mutex
	sent []contract.ConnectorRequest
}

func (a *holdAddon) Connector(ctx context.Context, req contract.ConnectorRequest) (contract.ConnectorResponse, error) {
	switch req.Op {
	case contract.ConnectorOpPoll:
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Millisecond):
		}
		return contract.ConnectorResponse{NextOffset: req.Offset}, nil
	case contract.ConnectorOpSend:
		a.mu.Lock()
		defer a.mu.Unlock()
		a.sent = append(a.sent, req)
		return contract.ConnectorResponse{MessageID: fmt.Sprintf("out%d", len(a.sent))}, nil
	}
	return contract.ConnectorResponse{}, nil
}

func (a *holdAddon) posts(substr string) []contract.ConnectorRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []contract.ConnectorRequest
	for _, r := range a.sent {
		if strings.Contains(r.Text, substr) {
			out = append(out, r)
		}
	}
	return out
}

var _ = Describe("handover jobs that hold a write", func() {
	const (
		task  = "research the thing"
		write = "addon__office__write-doc"
		fixed = "The change waits for the person. End your turn now; the outcome arrives as your next message."
	)
	ctx := context.Background()

	var (
		sh    *shared
		st    connectors.Store
		hs    handover.Store
		mu    sync.Mutex
		steps map[string][]studiotest.ToolStep
		held  addontools.HeldProposal
		out   *holdAddon
	)
	on := func(text string, s ...studiotest.ToolStep) {
		mu.Lock()
		defer mu.Unlock()
		steps[text] = s
	}
	script := func(_ workspace.Actor, text string) []studiotest.ToolStep {
		mu.Lock()
		defer mu.Unlock()
		for suffix, s := range steps {
			if strings.HasSuffix(text, suffix) {
				return s
			}
		}
		return []studiotest.ToolStep{{Say: "ok"}}
	}
	writeStep := studiotest.ToolStep{Tool: write, Args: `{}`}
	setState := func(id, state string) {
		sh.addons.mu.Lock()
		defer sh.addons.mu.Unlock()
		if sh.addons.heldState == nil {
			sh.addons.heldState = map[string]string{}
		}
		sh.addons.heldState[id] = state
	}

	BeforeEach(func() {
		sh, st = newShared(), connStore()
		var err error
		hs, err = handover.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		steps = map[string][]studiotest.ToolStep{}
		held = addontools.HeldProposal{ID: "op1", Digest: "digest-1", AddonID: "office", Tool: write, Title: "Write a doc", Hold: "write_mode_propose",
			ExpiresAt: sh.clock.Now().Add(48 * time.Hour), Resource: "acme/docs", Facts: []contract.Fact{{Key: "title", Value: "Q3 plan"}, {Key: "to", Value: "team"}}}
		sh.addons.tools[alice] = append(sh.addons.tools[alice], studio.AddonTool{
			Name: write, AddonID: "office", Tool: "write-doc", Description: "writes", Schema: []byte(`{"type":"object"}`), Permission: "tools.write"})
		sh.addons.held, sh.addons.heldTool = &held, write
		on("go", studiotest.ToolStep{Tool: "spawn_agent", Args: `{"agent":"Researcher","task":"` + task + `"}`}, studiotest.ToolStep{Say: "handed"})
		on(task, writeStep, studiotest.ToolStep{Say: "waiting"})
	})

	// start builds a rig over a messaging add-on with or without buttons, and
	// hands a job to the Researcher, which can use the write tool. The hold is
	// read when the tool is called, so a spec changes held before the first pass.
	start := func(buttons bool, edit func(*connectors.Binding)) (*handoverRig, string, handover.Job) {
		out = &holdAddon{}
		// The stored proposals of the bot expire on the same clock as the rest.
		sh.deps = func(d *studio.Deps) { d.Clock = sh.clock.Now }
		tr := studiobot.NewTransport(studiobot.Addon{ID: "chat-addon", Runtime: out, Kind: contract.ConnectorKind{
			ID: "chatty", Title: "Chatty", Delivery: contract.DeliveryPull, Actions: buttons}})
		r := newConnRigWith(sh, st, tr, script, nil)
		h, err := studio.NewHandovers(r.svc, studio.HandoverOptions{Store: hs, Bindings: st, Clock: sh.clock.Now, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		r.svc.SetHandovers(h)
		DeferCleanup(h.Close)
		r.agent, err = r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Support", Model: "m",
			Builtins: []string{builtins.GrantSavedAgents}, BuiltinsOn: []string{builtins.GroupSavedAgents}, Addons: []string{"office"}})
		Expect(err).NotTo(HaveOccurred())
		_, err = r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Researcher", Model: "m", Addons: []string{"office"}})
		Expect(err).NotTo(HaveOccurred())
		b := r.bind(studio.ConnectorInput{Kind: "chatty", Token: "tok", Allow: []string{"11"}, ReplyLanguage: englishReplies()})
		_, err = r.conns.SetPairedMe(ctx, alice, b.ID, "11", true)
		Expect(err).NotTo(HaveOccurred())
		b, err = st.GetBinding(ctx, b.ID)
		Expect(err).NotTo(HaveOccurred())
		if edit != nil {
			edit(&b)
			Expect(st.PutBinding(ctx, b)).To(Succeed())
		}
		hr := &handoverRig{connRig: r, hs: hs, handoff: h, binding: b}
		Expect(r.conns.Ingest(ctx, "chat-addon", contract.ConnectorInbound{BindingID: b.ID, ConnectorMessage: contract.ConnectorMessage{
			Chat: "C1", Direct: true, Mention: true, MessageID: "m1", SenderID: "11", SenderName: "Ada", Text: "go"}})).To(Succeed())
		parent := hr.chatOfBot()
		idle(r.svc, alice, parent)
		return hr, parent, hr.job(parent)
	}
	// waiting makes passes until the job waits for the person.
	waiting := func(r *handoverRig, parent string) handover.Job {
		GinkgoHelper()
		waitFor("the job to wait for an approval", func() bool {
			Expect(r.handoff.Pass(ctx)).To(Succeed())
			return r.job(parent).State == handover.StateWaitingApproval
		})
		return r.job(parent)
	}
	// posted makes passes until the add-on was asked to send a message with
	// the text, and returns the last one.
	posted := func(r *handoverRig, substr string) contract.ConnectorRequest {
		GinkgoHelper()
		waitFor("the message "+substr, func() bool {
			Expect(r.handoff.Pass(ctx)).To(Succeed())
			return len(out.posts(substr)) > 0
		})
		p := out.posts(substr)
		return p[len(p)-1]
	}
	proposals := func(j handover.Job) []handover.Request {
		return slices.DeleteFunc(slices.Clone(j.Requests), func(r handover.Request) bool { return r.Kind == "question" })
	}

	It("posts the change with its facts and two buttons, and the worker waits", func() {
		r, parent, j := start(true, nil)
		got := waiting(r, parent)
		Expect(got.Requests).To(HaveLen(1))
		q := got.Requests[0]
		Expect(q.Kind).To(Equal("approval"))
		Expect(q.Status).To(Equal("open"))
		Expect(q.Proposal).To(Equal("op1"))
		Expect(q.Digest).To(Equal("digest-1"))
		Expect(q.Code).To(HaveLen(4))
		Expect(q.Code).NotTo(Equal(got.Code))
		Expect(q.Expires).To(Equal(q.Asked.Add(24*time.Hour)), "the earlier of the hold and a day")
		Expect(r.h.ResultsFor(write)).To(HaveLen(1))
		Expect(r.h.ResultsFor(write)[0].Out).To(Equal(fixed))
		p := posted(r, "wants to")
		Expect(p.Text).To(Equal("Researcher wants to (#" + got.Code + "): Write a doc (acme/docs)\n- title: Q3 plan\n- to: team"))
		nonce := studio.HoldNonceForTest(q)
		Expect(nonce).To(HaveLen(8))
		Expect(p.Actions).To(Equal([]contract.MessageAction{
			{ID: "handover:" + q.Code + ":approve:" + nonce, Label: "Approve"},
			{ID: "handover:" + q.Code + ":deny:" + nonce, Label: "Deny"},
		}))
		for _, secret := range []string{"op1", "digest-1"} {
			Expect(p.Text).NotTo(ContainSubstring(secret))
			for _, a := range p.Actions {
				Expect(a.ID).NotTo(ContainSubstring(secret))
			}
		}
		Expect(turn(r.svc, alice, j.WorkerChat).Running).To(BeFalse())
		Expect(r.words(j.WorkerChat)).To(Equal([]string{task}), "a waiting job starts no turn")
		Expect(got.Notices[0].Kind).To(Equal("approval"))
	})

	It("posts the hint line on a platform without buttons", func() {
		r, parent, _ := start(false, nil)
		got := waiting(r, parent)
		code := got.Requests[0].Code
		p := posted(r, "wants to")
		Expect(p.Actions).To(BeEmpty())
		Expect(p.Text).To(HaveSuffix("\n" + `Reply "approve ` + code + `" or "deny ` + code + `".`))
	})

	DescribeTable("posts only a web notice when no chat can answer",
		func(hold string, edit func(*connectors.Binding)) {
			held.Hold = hold
			r, parent, _ := start(true, edit)
			got := waiting(r, parent)
			Expect(got.Requests[0].Kind).To(Equal("web"))
			Expect(got.Requests[0].Proposal).To(Equal("op1"))
			p := posted(r, "waits (#")
			Expect(p.Text).To(Equal("Researcher waits (#" + got.Code + "): Write a doc. Confirm or cancel it in the web UI, on the Add-ons page."))
			Expect(p.Actions).To(BeEmpty())
			Expect(out.posts("wants to")).To(BeEmpty())
		},
		Entry("the tool always asks", "approval_always", nil),
		Entry("the connection cannot confirm in a chat", "write_mode_propose", func(b *connectors.Binding) {
			b.Caps = slices.DeleteFunc(slices.Clone(b.Caps), func(c string) bool { return c == "proposals.confirm" })
		}),
	)

	It("asks in the web UI when no paired sender is the owner", func() {
		r, _, j := start(true, nil)
		b, err := st.GetBinding(ctx, r.binding.ID)
		Expect(err).NotTo(HaveOccurred())
		b.Paired = slices.DeleteFunc(b.Paired, func(p connectors.PairedSender) bool { return p.Me })
		b.Paired = append(b.Paired, connectors.PairedSender{SenderID: "22", At: sh.clock.Now()})
		Expect(st.PutBinding(ctx, b)).To(Succeed())
		text, err := r.handoff.HoldForTest(ctx, j.ID, held)
		Expect(err).NotTo(HaveOccurred())
		Expect(text).To(Equal(fixed))
		got, err := hs.Get(ctx, j.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Requests[0].Kind).To(Equal("web"))
		Expect(got.Notices[len(got.Notices)-1].Kind).To(Equal("web"))
	})

	DescribeTable("closes the request when the owner decides in the web UI, and the worker goes on",
		func(state, outcome string) {
			r, parent, j := start(true, nil)
			waiting(r, parent)
			posted(r, "wants to")
			setState("op1", state)
			got := r.drive(parent)
			Expect(got.State).To(Equal(handover.StateDone))
			words := r.words(j.WorkerChat)
			Expect(words).To(HaveLen(2))
			Expect(words[1]).To(ContainSubstring("<<<" + outcome + ">>>"))
			Expect(words[1]).To(ContainSubstring("Write a doc"))
			Expect(got.Requests[0].Status).To(Equal("given"))
		},
		Entry("applied", "applied", "The change was applied."),
		Entry("cancelled", "cancelled", "The person cancelled the change. It was not applied."),
		Entry("rejected", "rejected", "The person cancelled the change. It was not applied."),
		Entry("expired", "expired", "The change expired before anyone confirmed it. It was not applied."),
		Entry("may have run", "outcome-unknown", "The outcome is not known. Do not repeat the change."),
		Entry("given up", "abandoned-unknown", "The outcome is not known. Do not repeat the change."),
	)

	It("leaves the request open while the add-on still holds it", func() {
		r, parent, _ := start(true, nil)
		waiting(r, parent)
		setState("op1", "executing")
		Expect(r.handoff.Pass(ctx)).To(Succeed())
		got := r.job(parent)
		Expect(got.State).To(Equal(handover.StateWaitingApproval))
		Expect(got.Requests[0].Status).To(Equal("open"))
	})

	It("closes a request that ran out of time as expired and does not end the job", func() {
		r, parent, j := start(true, nil)
		waiting(r, parent)
		sh.clock.Advance(25 * time.Hour)
		got := r.drive(parent)
		Expect(got.State).To(Equal(handover.StateDone))
		Expect(r.words(j.WorkerChat)[1]).To(ContainSubstring("The change expired before anyone confirmed it."))
		Expect(sh.addons.cancelled).To(Equal([]string{"op1"}), "the hold is withdrawn before it is called not applied")
	})

	DescribeTable("says the outcome is unknown when it cannot be told at the expiry",
		func(breakIt func()) {
			r, parent, j := start(true, nil)
			waiting(r, parent)
			breakIt()
			sh.clock.Advance(25 * time.Hour)
			r.drive(parent)
			Expect(r.words(j.WorkerChat)[1]).To(ContainSubstring("The outcome is not known. Do not repeat the change."))
			Expect(r.words(j.WorkerChat)[1]).NotTo(ContainSubstring("not applied"))
		},
		Entry("the state cannot be read", func() { sh.addons.heldStateErr = errors.New("down") }),
		Entry("the pending hold cannot be withdrawn", func() { sh.addons.cancelErr = errors.New("down") }),
	)

	It("closes a change that stays in the apply past its expiry and a grace, with an unknown outcome", func() {
		r, parent, j := start(true, nil)
		waiting(r, parent)
		setState("op1", "executing")
		sh.clock.Advance(24*time.Hour + time.Minute)
		Expect(r.handoff.Pass(ctx)).To(Succeed())
		Expect(r.job(parent).Requests[0].Status).To(Equal("open"), "still inside the grace")
		sh.clock.Advance(2 * time.Minute)
		r.drive(parent)
		Expect(r.words(j.WorkerChat)[1]).To(ContainSubstring("The outcome is not known. Do not repeat the change."))
		Expect(r.words(j.WorkerChat)[1]).NotTo(ContainSubstring("not applied"))
		Expect(sh.addons.cancelled).To(BeEmpty())
	})

	It("writes nothing while a change waits, and warns seldom when its state cannot be read", func() {
		counted := &countUpdates{Store: hs}
		hs = counted
		r, parent, _ := start(true, nil)
		waiting(r, parent)
		posted(r, "wants to")
		waitFor("the notice to be marked", func() bool {
			Expect(r.handoff.Pass(ctx)).To(Succeed())
			return len(r.job(parent).Messages) > 0
		})
		var logs syncBuffer
		h2, err := studio.NewHandovers(r.svc, studio.HandoverOptions{Store: hs, Bindings: st, Clock: sh.clock.Now, Tick: time.Hour,
			Logger: slog.New(slog.NewTextHandler(&logs, nil))})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(h2.Close)
		sh.addons.mu.Lock()
		sh.addons.heldStateErr = errors.New("down")
		sh.addons.mu.Unlock()
		before := counted.updates()
		for range 5 {
			Expect(h2.Pass(ctx)).To(Succeed())
		}
		Expect(counted.updates()).To(Equal(before))
		count := func() int { return strings.Count(logs.String(), "could not read the state of a held write") }
		Expect(count()).To(Equal(1))
		sh.clock.Advance(time.Hour)
		Expect(h2.Pass(ctx)).To(Succeed())
		Expect(count()).To(Equal(2))
	})

	It("does not expire a change that is being applied", func() {
		r, parent, j := start(true, nil)
		waiting(r, parent)
		setState("op1", "executing")
		sh.clock.Advance(24*time.Hour + time.Minute)
		Expect(r.handoff.Pass(ctx)).To(Succeed())
		Expect(r.job(parent).Requests[0].Status).To(Equal("open"))
		Expect(sh.addons.cancelled).To(BeEmpty())
		setState("op1", "applied")
		r.drive(parent)
		Expect(r.words(j.WorkerChat)[1]).To(ContainSubstring("The change was applied."))
	})

	It("expires with the hold when that ends before a day", func() {
		held.ExpiresAt = sh.clock.Now().Add(time.Hour)
		r, parent, j := start(true, nil)
		got := waiting(r, parent)
		Expect(got.Requests[0].Expires).To(BeTemporally("==", held.ExpiresAt))
		sh.clock.Advance(2 * time.Hour)
		r.drive(parent)
		Expect(r.words(j.WorkerChat)[1]).To(ContainSubstring("The change expired"))
	})

	It("names the change in the outcome", func() {
		r, parent, j := start(true, nil)
		waiting(r, parent)
		setState("op1", "applied")
		r.drive(parent)
		Expect(r.words(j.WorkerChat)[1]).To(ContainSubstring("<<<Write a doc (acme/docs)>>>"))
	})

	It("says that the web UI has the full change when facts are left out", func() {
		for i := range 12 {
			held.Facts = append(held.Facts, contract.Fact{Key: fmt.Sprintf("k%d", i), Value: "v"})
		}
		r, parent, _ := start(true, nil)
		waiting(r, parent)
		Expect(posted(r, "wants to").Text).To(HaveSuffix("\nFull change in the web UI."))
	})

	It("posts nothing for a change that was decided before its notice", func() {
		r, parent, _ := start(true, nil)
		setState("op1", "applied")
		r.drive(parent)
		for range 3 {
			Expect(r.handoff.Pass(ctx)).To(Succeed())
		}
		Expect(out.posts("wants to")).To(BeEmpty())
		for _, n := range r.job(parent).Notices {
			Expect(n.Sent).NotTo(BeZero())
		}
	})

	It("withdraws the pending holds of a job that is stopped", func() {
		r, parent, j := start(true, nil)
		waiting(r, parent)
		Expect(r.handoff.StopWorker(ctx, alice, j.WorkerChat, "user")).To(Succeed())
		Expect(sh.addons.cancelled).To(Equal([]string{"op1"}))
	})

	DescribeTable("withdraws a change that it refuses, and says it was not made",
		func(cancelErr error, want string) {
			r, parent, j := start(true, nil)
			waiting(r, parent)
			for range 4 {
				_, err := r.handoff.AskForTest(ctx, j.ID, "again?")
				Expect(err).NotTo(HaveOccurred())
			}
			sh.addons.cancelErr = cancelErr
			held.ID = "op9"
			_, err := r.handoff.HoldForTest(ctx, j.ID, held)
			Expect(err).To(MatchError(ContainSubstring(want)))
			if cancelErr == nil {
				Expect(sh.addons.cancelled).To(Equal([]string{"op9"}))
			}
		},
		Entry("withdrawn", nil, "The change was not made."),
		Entry("cannot be withdrawn", errors.New("down"), "The outcome is not known. Do not repeat the change."),
	)

	Describe("approving and denying from the chat", func() {
		const (
			web     = "Confirm or cancel it in the web UI, on the Add-ons page."
			applied = "The change was applied."
			unknown = "The outcome is not known. Do not repeat the change."
		)
		type asked struct {
			r      *handoverRig
			parent string
			j      handover.Job
			q      handover.Request
			say    func(contract.ConnectorMessage)
		}
		// ask starts a job that waits for an approval in a chat that can
		// confirm, after its notice went out and was marked.
		ask := func() asked {
			r, parent, _ := start(true, nil)
			r.svc.SetCapabilityGate(r.conns.CapabilityGate())
			waiting(r, parent)
			posted(r, "wants to")
			waitFor("the notice to be marked", func() bool {
				Expect(r.handoff.Pass(ctx)).To(Succeed())
				return len(r.job(parent).Messages) > 0
			})
			n := 1
			say := func(m contract.ConnectorMessage) {
				n++
				sh.clock.Advance(time.Second)
				m.Chat, m.Direct, m.Mention = "C1", true, true
				if m.SenderID == "" {
					m.SenderID, m.SenderName = "11", "Ada"
				}
				m.MessageID = fmt.Sprintf("m%d", n)
				Expect(r.conns.Ingest(ctx, "chat-addon", contract.ConnectorInbound{BindingID: r.binding.ID, ConnectorMessage: m})).To(Succeed())
			}
			j := r.job(parent)
			return asked{r: r, parent: parent, j: j, q: j.Requests[0], say: say}
		}
		tap := func(q handover.Request, verb string) contract.ConnectorMessage {
			return contract.ConnectorMessage{Action: "handover:" + q.Code + ":" + verb + ":" + studio.HoldNonceForTest(q)}
		}
		said := func(substr string) contract.ConnectorRequest {
			GinkgoHelper()
			waitFor("the answer "+substr, func() bool { return len(out.posts(substr)) > 0 })
			p := out.posts(substr)
			return p[len(p)-1]
		}
		confirmed := func() []string {
			sh.addons.mu.Lock()
			defer sh.addons.mu.Unlock()
			return slices.Clone(sh.addons.confirmed)
		}
		cancelled := func() []string {
			sh.addons.mu.Lock()
			defer sh.addons.mu.Unlock()
			return slices.Clone(sh.addons.cancelled)
		}
		addons := func(edit func()) {
			sh.addons.mu.Lock()
			defer sh.addons.mu.Unlock()
			edit()
		}
		untouched := func(a asked) {
			GinkgoHelper()
			Expect(confirmed()).To(BeEmpty())
			Expect(cancelled()).To(BeEmpty())
			Expect(a.r.job(a.parent).Requests[0].Status).To(Equal("open"))
		}
		// outcome drives the job to its end and returns what the worker was
		// told last.
		outcome := func(a asked) string {
			GinkgoHelper()
			Expect(a.r.drive(a.parent).State).To(Equal(handover.StateDone))
			w := a.r.words(a.j.WorkerChat)
			Expect(w).To(HaveLen(2))
			return w[1]
		}

		It("runs an approved change once, as the owner in the worker's chat, and tells the worker", func() {
			a := ask()
			turns := len(a.r.h.Sent(a.j.ParentChat))
			a.say(tap(a.q, "approve"))
			p := said("Approved (#" + a.q.Code + ")")
			Expect(p.Text).To(Equal("Approved (#" + a.q.Code + "). The change was applied. Researcher goes on. https://example.test/issues/7"))
			Expect(confirmed()).To(Equal([]string{"op1"}))
			addons(func() {
				Expect(sh.addons.confirmedAs.ChatID).To(Equal(a.j.WorkerChat))
				Expect(sh.addons.confirmedAs.Principal).To(Equal(a.j.Owner))
			})
			Expect(outcome(a)).To(ContainSubstring("<<<" + applied + " https://example.test/issues/7>>>"))
			Expect(a.r.h.Sent(a.j.ParentChat)).To(HaveLen(turns), "the bot does not read it")
		})

		It("gives the worker the result of a change that has one", func() {
			addons(func() { sh.addons.outputResult = `{"tool":"addon__office__write-doc","n":1}` })
			a := ask()
			a.say(tap(a.q, "approve"))
			p := said("Approved (#")
			Expect(p.Text).NotTo(ContainSubstring(`"n":1`))
			Expect(outcome(a)).To(ContainSubstring(`"n":1`))
		})

		It("takes the web owner's approval of a job of a messaging chat, with no paired account", func() {
			a := ask()
			page := studio.WithPersonConfirm(ctx, contract.Actor{UserID: alice, CredentialID: "session:s1", Mode: "named-user"})
			Expect(a.r.svc.ApproveSubAgent(page, alice, a.j.ParentChat, a.j.WorkerChat, a.q.Code, true)).To(Succeed())
			Expect(confirmed()).To(Equal([]string{"op1"}))
			a.say(tap(a.q, "approve"))
			said("#" + a.q.Code)
			Expect(confirmed()).To(HaveLen(1))
		})

		It("takes the web owner's approval of a write that the chat cannot answer", func() {
			held.Hold = "always"
			r, parent, _ := start(true, nil)
			j := waiting(r, parent)
			Expect(j.Requests[0].Kind).To(Equal("web"))
			page := studio.WithPersonConfirm(ctx, contract.Actor{UserID: alice, CredentialID: "session:s1", Mode: "named-user"})
			Expect(r.svc.ApproveSubAgent(page, alice, parent, j.WorkerChat, j.Requests[0].Code, true)).To(Succeed())
			Expect(confirmed()).To(Equal([]string{"op1"}))
		})

		It("cancels a denied change, and the job goes on", func() {
			a := ask()
			a.say(contract.ConnectorMessage{Text: "deny " + a.q.Code})
			said("Denied (#" + a.q.Code + ")")
			Expect(cancelled()).To(Equal([]string{"op1"}))
			Expect(confirmed()).To(BeEmpty())
			Expect(outcome(a)).To(ContainSubstring("The person cancelled the change. It was not applied."))
		})

		DescribeTable("takes the words of an answer with the code",
			func(text func(code string) string, reply, run bool) {
				a := ask()
				m := contract.ConnectorMessage{Text: text(a.q.Code)}
				if reply {
					m.ReplyTo = a.j.Messages[0].ID
				}
				a.say(m)
				if run {
					said("Approved (#")
					Expect(confirmed()).To(HaveLen(1))
				} else {
					said("Denied (#")
					Expect(cancelled()).To(HaveLen(1))
				}
			},
			Entry("approve", func(c string) string { return "Approve " + strings.ToLower(c) + "!" }, false, true),
			Entry("with a hash", func(c string) string { return "approve #" + c }, false, true),
			Entry("a quoted reply", func(c string) string { return "> Researcher wants to...\napprove " + c }, true, true),
			Entry("a yes word with the code", func(c string) string { return "yes " + c }, false, true),
			Entry("a no word with the code", func(c string) string { return "no " + c }, false, false),
		)

		DescribeTable("never approves on a reply without the code",
			func(text string) {
				a := ask()
				a.say(contract.ConnectorMessage{Text: text, ReplyTo: a.j.Messages[0].ID})
				said(`Reply "approve ` + a.q.Code + `" or "deny ` + a.q.Code + `".`)
				waitFor("the hint", func() bool { return len(out.posts(`Reply "approve `)) >= 1 })
				untouched(a)
			},
			Entry("yes", "yes"), Entry("approve", "approve"), Entry("any words", "what is this?"),
			Entry("another code", "approve ZZZ9"),
		)

		It("keeps a bare yes and an unknown code for what they meant", func() {
			sh.addons.heldSeq = true
			on("botwrite", writeStep, studiotest.ToolStep{Say: "bot asked"})
			a := ask()
			a.say(contract.ConnectorMessage{Text: "botwrite"})
			p := said("Waiting for your confirmation")
			idle(a.r.svc, alice, a.parent)
			m := regexp.MustCompile(`confirm ([A-Z0-9]{4})`).FindStringSubmatch(p.Text)
			Expect(m).NotTo(BeNil())
			a.say(contract.ConnectorMessage{Text: "confirm " + m[1]})
			waitFor("the bot's own hold", func() bool { return len(confirmed()) == 1 })
			Expect(a.r.job(a.parent).Requests[0].Status).To(Equal("open"))
			Expect(out.posts("Approved (#")).To(BeEmpty())
		})

		It("says to use the web UI for a change that the chat cannot decide", func() {
			held.Hold = "approval_always"
			r, parent, _ := start(true, nil)
			r.svc.SetCapabilityGate(r.conns.CapabilityGate())
			waiting(r, parent)
			p := posted(r, "waits (#")
			waitFor("the notice to be marked", func() bool {
				Expect(r.handoff.Pass(ctx)).To(Succeed())
				return len(r.job(parent).Messages) > 0
			})
			code := r.job(parent).Requests[0].Code
			Expect(p.Text).NotTo(BeEmpty())
			for i, m := range []contract.ConnectorMessage{
				{Text: "yes", ReplyTo: r.job(parent).Messages[0].ID},
				{Text: "approve " + code},
				{Action: "handover:" + code + ":approve:" + studio.HoldNonceForTest(r.job(parent).Requests[0])},
			} {
				m.Chat, m.Direct, m.Mention, m.SenderID, m.MessageID = "C1", true, true, "11", fmt.Sprintf("w%d", i)
				sh.clock.Advance(time.Second)
				Expect(r.conns.Ingest(ctx, "chat-addon", contract.ConnectorInbound{BindingID: r.binding.ID, ConnectorMessage: m})).To(Succeed())
				waitFor("the answer of the host", func() bool { return len(out.posts(web)) >= i+2 })
			}
			Expect(confirmed()).To(BeEmpty())
			Expect(cancelled()).To(BeEmpty())
		})

		DescribeTable("lets only the owner's account decide, at the time of the answer",
			func(sender string, after func(b *connectors.Binding)) {
				a := ask()
				b, err := st.GetBinding(ctx, a.r.binding.ID)
				Expect(err).NotTo(HaveOccurred())
				after(&b)
				Expect(st.PutBinding(ctx, b)).To(Succeed())
				for _, m := range []contract.ConnectorMessage{tap(a.q, "approve"), {Text: "approve " + a.q.Code}, {Text: "deny " + a.q.Code, ReplyTo: a.j.Messages[0].ID}} {
					m.SenderID = sender
					a.say(m)
				}
				waitFor("the refusals", func() bool { return len(out.posts(web)) == 3 })
				untouched(a)
			},
			Entry("paired, not the owner", "22", func(b *connectors.Binding) {
				b.Allow = append(b.Allow, "22")
				b.Paired = append(b.Paired, connectors.PairedSender{SenderID: "22", At: sh.clock.Now()})
			}),
			Entry("allowlisted only", "33", func(b *connectors.Binding) { b.Allow = append(b.Allow, "33") }),
			Entry("the mark was removed", "11", func(b *connectors.Binding) {
				for i := range b.Paired {
					b.Paired[i].Me = false
				}
			}),
			Entry("the pairing lapsed", "11", func(b *connectors.Binding) {
				for i := range b.Paired {
					b.Paired[i].At = sh.clock.Now().Add(-2 * connectors.PairedTTL)
				}
			}),
			Entry("confirming was turned off", "11", func(b *connectors.Binding) {
				b.Caps = slices.DeleteFunc(slices.Clone(b.Caps), func(c string) bool { return c == "proposals.confirm" })
			}),
		)

		It("decides nothing for a connection that is off", func() {
			a := ask()
			b, err := st.GetBinding(ctx, a.r.binding.ID)
			Expect(err).NotTo(HaveOccurred())
			old := b
			b.Enabled = false
			Expect(st.PutBinding(ctx, b)).To(Succeed())
			text, ok := a.r.conns.AnswerApprovalForTest(ctx, old, contract.ConnectorMessage{Chat: "C1", Direct: true, SenderID: "11", Text: "approve " + a.q.Code},
				hostmsg.Voice{Lang: hostmsg.English})
			Expect(ok).To(BeTrue())
			Expect(text).To(Equal(web))
			untouched(a)
		})

		It("confirms once for two answers at the same moment on two frontends", func() {
			a := ask()
			h2, err := studio.NewHandovers(a.r.svc, studio.HandoverOptions{Store: hs, Bindings: st, Clock: sh.clock.Now, Tick: time.Hour})
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(h2.Close)
			gate := make(chan struct{})
			addons(func() { sh.addons.confirmWait = gate })
			replies := make(chan string, 2)
			for _, h := range []*studio.Handovers{a.r.handoff, h2} {
				go func() {
					defer GinkgoRecover()
					text, err := h.DecideForTest(ctx, a.j.ID, a.q.Code, true, "11")
					Expect(err).NotTo(HaveOccurred())
					replies <- text
				}()
			}
			var first string
			Eventually(replies).Should(Receive(&first))
			Expect(first).To(ContainSubstring("is being decided already"))
			Expect(h2.Pass(ctx)).To(Succeed())
			Expect(a.r.job(a.parent).Requests[0].Status).To(Equal("answering"), "a fresh claim is left alone")
			close(gate)
			Eventually(replies).Should(Receive(ContainSubstring("Approved")))
			Expect(confirmed()).To(HaveLen(1))
		})

		It("says that a change is decided for a second tap", func() {
			a := ask()
			a.say(tap(a.q, "approve"))
			said("Approved (#")
			a.say(tap(a.q, "approve"))
			said("The change (#" + a.q.Code + ") no longer waits for an answer.")
			a.say(contract.ConnectorMessage{Text: "yes", ReplyTo: a.j.Messages[0].ID})
			waitFor("the answer to the reply", func() bool { return len(out.posts("no longer waits")) == 2 })
			outcome(a)
			a.say(tap(a.q, "deny"))
			waitFor("the answer once the job is over", func() bool { return len(out.posts("no longer waits")) == 3 })
			Expect(confirmed()).To(HaveLen(1))
			Expect(cancelled()).To(BeEmpty())
		})

		It("decides nothing from a button of an older change under the same code", func() {
			a := ask()
			old := tap(a.q, "approve")
			_, err := hs.Update(ctx, a.j.ID, func(w *handover.Job) error {
				w.Requests[0].Proposal = "op-newer"
				return nil
			})
			Expect(err).NotTo(HaveOccurred())
			a.say(old)
			said("no longer waits")
			Expect(confirmed()).To(BeEmpty())
			Expect(cancelled()).To(BeEmpty())
			a.say(contract.ConnectorMessage{Text: "approve " + a.q.Code})
			said("Approved (#")
		})

		It("takes a decision only in the thread of the job or of one of its messages", func() {
			a := ask()
			b, err := st.GetBinding(ctx, a.r.binding.ID)
			Expect(err).NotTo(HaveOccurred())
			say := func(thread string) string {
				text, ok := a.r.conns.AnswerApprovalForTest(ctx, b, contract.ConnectorMessage{Chat: "C1", Thread: thread, Direct: true,
					SenderID: "11", Text: "approve " + a.q.Code}, hostmsg.Voice{Lang: hostmsg.English})
				Expect(ok).To(BeTrue())
				return text
			}
			Expect(say("elsewhere")).To(Equal(web))
			untouched(a)
			Expect(say(a.j.Messages[0].ID)).To(HavePrefix("Approved (#"))
		})

		It("cancels a change on deny though its digest differs", func() {
			a := ask()
			addons(func() { held.Digest = "other" })
			a.say(contract.ConnectorMessage{Text: "deny " + a.q.Code})
			said("Denied (#" + a.q.Code + ")")
			Expect(cancelled()).To(Equal([]string{"op1"}))
		})

		DescribeTable("does not say not applied when the add-on refused but its record says otherwise",
			func(state string) {
				a := ask()
				addons(func() { sh.addons.heldRefused, sh.addons.heldErrState = true, state })
				a.say(tap(a.q, "approve"))
				said("is not known")
				Expect(outcome(a)).To(ContainSubstring(unknown))
				Expect(out.posts("was not applied")).To(BeEmpty())
			},
			Entry("still runs", "executing"),
			Entry("may have run", "outcome-unknown"),
		)

		It("refuses a change whose stored digest differs", func() {
			a := ask()
			addons(func() { held.Digest = "other" })
			a.say(tap(a.q, "approve"))
			said("is not the one that was asked about")
			untouched(a)
		})

		It("leaves the change open when the add-on cannot be read", func() {
			a := ask()
			addons(func() { sh.addons.heldStateErr = errors.New("down") })
			a.say(tap(a.q, "approve"))
			said("Try again, or use the web UI.")
			untouched(a)
		})

		It("leaves the change open when it cannot be cancelled", func() {
			a := ask()
			addons(func() { sh.addons.cancelErr = errors.New("down") })
			a.say(tap(a.q, "deny"))
			said("Try again, or use the web UI.")
			untouched(a)
		})

		DescribeTable("tells the outcome of a confirmation that failed, honestly",
			func(state string, cancelErr error, reply, told string) {
				a := ask()
				addons(func() {
					sh.addons.heldErr = &studio.AddonHoldFailure{Reason: "unavailable"}
					sh.addons.heldErrState, sh.addons.cancelErr = state, cancelErr
				})
				a.say(tap(a.q, "approve"))
				said(reply)
				got := outcome(a)
				Expect(got).To(ContainSubstring(told))
				if !strings.Contains(told, "not applied") {
					Expect(got).NotTo(ContainSubstring("not applied"))
					Expect(out.posts("was not applied")).To(BeEmpty())
				}
			},
			Entry("refused by the add-on", "rejected", nil, "was not applied:", "The change was not applied"),
			Entry("never sent", "", nil, "was not applied:", "The change was not applied"),
			Entry("never sent and cannot be withdrawn", "", errors.New("down"), "is not known", unknown),
			Entry("may have run", "outcome-unknown", nil, "is not known", unknown),
			Entry("still runs", "executing", nil, "is not known", unknown),
			Entry("ran all the same", "applied", nil, "Approved (#", applied),
		)

		It("says that a refused apply changed nothing", func() {
			a := ask()
			addons(func() { sh.addons.heldRefused = true })
			a.say(tap(a.q, "approve"))
			said("was not applied:")
			Expect(outcome(a)).To(ContainSubstring("The change was not applied"))
		})

		DescribeTable("says that an answer came after the change expired, and tells the worker",
			func(ttl, later time.Duration, passFirst bool) {
				held.ExpiresAt = sh.clock.Now().Add(ttl)
				a := ask()
				sh.clock.Advance(later)
				if passFirst {
					Expect(a.r.handoff.Pass(ctx)).To(Succeed())
				}
				a.say(tap(a.q, "approve"))
				said("The change (#" + a.q.Code + ") expired before it was answered, so it was not applied.")
				Expect(confirmed()).To(BeEmpty())
				Expect(cancelled()).To(Equal([]string{"op1"}))
				Expect(outcome(a)).To(ContainSubstring("The change expired before anyone confirmed it. It was not applied."))
			},
			Entry("the add-on's few minutes", 5*time.Minute, 6*time.Minute, false),
			Entry("a day", 48*time.Hour, 25*time.Hour, false),
			Entry("closed by the leader first", 5*time.Minute, 6*time.Minute, true),
		)

		It("claims no outcome for an expired change that cannot be withdrawn", func() {
			held.ExpiresAt = sh.clock.Now().Add(5 * time.Minute)
			a := ask()
			addons(func() { sh.addons.cancelErr = errors.New("down") })
			sh.clock.Advance(6 * time.Minute)
			a.say(tap(a.q, "approve"))
			said("is not known")
			Expect(confirmed()).To(BeEmpty())
			Expect(outcome(a)).To(ContainSubstring(unknown))
		})

		DescribeTable("resolves a claim that nobody finished, from the add-on's state",
			func(state, status, told string) {
				a := ask()
				_, err := hs.Update(ctx, a.j.ID, func(w *handover.Job) error {
					w.Requests[0].Status, w.Requests[0].Claimed = "answering", sh.clock.Now()
					return nil
				})
				Expect(err).NotTo(HaveOccurred())
				setState("op1", state)
				Expect(a.r.handoff.Pass(ctx)).To(Succeed())
				Expect(a.r.job(a.parent).Requests[0].Status).To(Equal("answering"))
				sh.clock.Advance(3 * time.Minute)
				Expect(a.r.handoff.Pass(ctx)).To(Succeed())
				got := a.r.job(a.parent).Requests[0]
				if status == "open" {
					Expect(got.Status).To(Equal("open"))
				} else {
					Expect(got.Answer).To(Equal(told))
				}
				Expect(confirmed()).To(BeEmpty())
				Expect(cancelled()).To(BeEmpty())
			},
			Entry("pending", "pending", "open", ""),
			Entry("applied", "applied", "closed", applied),
			Entry("cancelled", "cancelled", "closed", "The person cancelled the change. It was not applied."),
			Entry("expired", "expired", "closed", "The change expired before anyone confirmed it. It was not applied."),
			Entry("executing", "executing", "closed", unknown),
			Entry("unknown", "outcome-unknown", "closed", unknown),
		)

		It("takes over a claim that nobody finished when the person answers", func() {
			a := ask()
			_, err := hs.Update(ctx, a.j.ID, func(w *handover.Job) error {
				w.Requests[0].Status, w.Requests[0].Claimed = "answering", sh.clock.Now()
				return nil
			})
			Expect(err).NotTo(HaveOccurred())
			a.say(tap(a.q, "approve"))
			said("is being decided already")
			sh.clock.Advance(3 * time.Minute)
			a.say(tap(a.q, "approve"))
			said("Approved (#")
			Expect(confirmed()).To(HaveLen(1))
		})
	})

	DescribeTable("reads the words that decide a held write",
		func(text string, approve bool, code string, ok bool) {
			a, c, got := studio.ParseApprovalForTest(text)
			Expect(got).To(Equal(ok))
			if ok {
				Expect(a).To(Equal(approve))
				Expect(c).To(Equal(code))
			}
		},
		Entry(nil, "approve k7qd", true, "K7QD", true),
		Entry(nil, "Deny #K7QD.", false, "K7QD", true),
		Entry(nil, "confirm K7QD", true, "K7QD", true),
		Entry(nil, "cancel K7QD", false, "K7QD", true),
		Entry(nil, "approve", false, "", false),
		Entry(nil, "yes", false, "", false),
		Entry(nil, "approve K7QD now", false, "", false),
	)

	It("takes two holds of one turn, and goes on once both are decided", func() {
		sh.addons.heldSeq = true
		on(task, writeStep, writeStep, studiotest.ToolStep{Say: "waiting"})
		r, parent, j := start(true, nil)
		got := waiting(r, parent)
		Expect(got.Requests).To(HaveLen(2))
		Expect(got.Requests[0].Code).NotTo(Equal(got.Requests[1].Code))
		Expect(got.Requests[0].Proposal).To(Equal("op1-1"))
		Expect(got.Requests[1].Proposal).To(Equal("op1-2"))
		waitFor("both posts", func() bool {
			Expect(r.handoff.Pass(ctx)).To(Succeed())
			return len(out.posts("wants to")) == 2
		})
		setState("op1-1", "applied")
		Expect(r.handoff.Pass(ctx)).To(Succeed())
		Expect(r.job(parent).State).To(Equal(handover.StateWaitingApproval))
		Expect(r.words(j.WorkerChat)).To(HaveLen(1))
		setState("op1-2", "cancelled")
		fin := r.drive(parent)
		Expect(fin.State).To(Equal(handover.StateDone))
		words := r.words(j.WorkerChat)
		Expect(words).To(HaveLen(2))
		Expect(words[1]).To(ContainSubstring("The change was applied."))
		Expect(words[1]).To(ContainSubstring("The person cancelled the change."))
	})

	It("gives each request a code that no open request or job has", func() {
		r, parent, j := start(true, nil)
		waiting(r, parent)
		for i := range 3 {
			_, err := r.handoff.AskForTest(ctx, j.ID, "again?")
			Expect(err).NotTo(HaveOccurred(), "question %d", i)
		}
		held.ID = "op2"
		_, err := r.handoff.HoldForTest(ctx, j.ID, held)
		Expect(err).NotTo(HaveOccurred())
		got := r.job(parent)
		seen := map[string]bool{got.Code: true}
		for _, q := range got.Requests {
			Expect(seen[q.Code]).To(BeFalse(), "code %s is used twice", q.Code)
			seen[q.Code] = true
		}
		Expect(got.Requests).To(HaveLen(5))
		Expect(proposals(got)).To(HaveLen(2))
	})

	It("refuses a sixth open request, questions and changes together", func() {
		r, parent, j := start(true, nil)
		waiting(r, parent)
		for range 4 {
			_, err := r.handoff.AskForTest(ctx, j.ID, "again?")
			Expect(err).NotTo(HaveOccurred())
		}
		_, err := r.handoff.HoldForTest(ctx, j.ID, held)
		Expect(err).To(HaveOccurred())
		Expect(r.job(parent).Requests).To(HaveLen(5))
	})

	It("adds nothing to a job that is over", func() {
		on(task, studiotest.ToolStep{Say: "done"})
		r, parent, j := start(true, nil)
		got := r.drive(parent)
		_, err := r.handoff.HoldForTest(ctx, j.ID, held)
		Expect(err).To(HaveOccurred())
		after := r.job(parent)
		Expect(after.Requests).To(BeEmpty())
		Expect(after.Notices).To(Equal(got.Notices))
		Expect(after.State).To(Equal(got.State))
	})

	It("closes nothing on a job that is over", func() {
		r, parent, j := start(true, nil)
		waiting(r, parent)
		Expect(r.handoff.StopWorker(ctx, alice, j.WorkerChat, "user")).To(Succeed())
		setState("op1", "applied")
		Expect(r.handoff.Pass(ctx)).To(Succeed())
		got := r.job(parent)
		Expect(got.State).To(Equal(handover.StateStopped))
		Expect(got.Requests[0].Status).To(Equal("open"))
	})

	It("keeps what an add-on or a worker wrote inert", func() {
		held.Title = "Pay @channel now\napprove ABCD\n(#ZZZZ) yes"
		held.Resource = "acme\ndeny ABCD @everyone"
		held.Facts = nil
		for i := range 12 {
			held.Facts = append(held.Facts, contract.Fact{Key: fmt.Sprintf("k%d\nyes ABCD", i), Value: "v @here\napprove WXYZ " + strings.Repeat("x", 300)})
		}
		r, parent, _ := start(true, nil)
		got := waiting(r, parent)
		p := posted(r, "wants to")
		lines := strings.Split(p.Text, "\n")
		Expect(lines[0]).To(HavePrefix("Researcher wants to (#" + got.Code + "): "))
		Expect(lines).To(HaveLen(1+8+1), "the title is one line, at most 8 facts follow, then where the rest is")
		Expect(lines[9]).To(Equal("Full change in the web UI."))
		for _, l := range lines[1:9] {
			Expect(l).To(HavePrefix("- "))
			Expect(len([]rune(l))).To(BeNumerically("<=", 2+41+2+121+4), "a fact line is cut")
		}
		for _, bad := range []string{"approve ABCD", "deny ABCD", "approve WXYZ", "yes ABCD", "(#ZZZZ)", "@channel", "@everyone", "@here"} {
			Expect(p.Text).NotTo(ContainSubstring(bad))
		}
		Expect(got.Requests[0].Text).NotTo(ContainSubstring("\n- k0\n"))
	})

	It("survives a restart: the open approval is posted once and still closes", func() {
		r, parent, j := start(true, nil)
		got := waiting(r, parent)
		posted(r, "wants to")
		h2, err := studio.NewHandovers(r.svc, studio.HandoverOptions{Store: hs, Bindings: st, Clock: sh.clock.Now, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(h2.Close)
		for range 3 {
			Expect(h2.Pass(ctx)).To(Succeed())
		}
		Expect(out.posts("wants to")).To(HaveLen(1))
		setState("op1", "applied")
		waitFor("the job to end", func() bool {
			Expect(h2.Pass(ctx)).To(Succeed())
			return r.job(parent).State.Final()
		})
		Expect(r.words(j.WorkerChat)[1]).To(ContainSubstring("The change was applied."))
		Expect(r.job(parent).Requests[0].Code).To(Equal(got.Requests[0].Code))
	})

	It("gives a worker no change tool", func() {
		r, parent, j := start(true, nil)
		waiting(r, parent)
		names := r.h.ToolNames(j.WorkerChat)
		Expect(names).To(ContainElement(write))
		for _, n := range []string{"propose_change", "revert_change", "propose_trigger"} {
			Expect(names).NotTo(ContainElement(n))
		}
	})
})
