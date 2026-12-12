package studio_test

import (
	"context"
	"errors"
	"fmt"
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
		Expect(p.Actions).To(Equal([]contract.MessageAction{
			{ID: "handover:" + q.Code + ":approve", Label: "Approve"},
			{ID: "handover:" + q.Code + ":deny", Label: "Deny"},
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

	It("does not expire a change that is being applied", func() {
		r, parent, j := start(true, nil)
		waiting(r, parent)
		setState("op1", "executing")
		sh.clock.Advance(25 * time.Hour)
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

	Describe("until the chat can approve", func() {
		const web = "Confirm or cancel it in the web UI, on the Add-ons page."
		// both starts a job that waits for an approval, then has the bot hold
		// a write of its own in the same chat.
		both := func() (*handoverRig, handover.Job, func(contract.ConnectorMessage)) {
			sh.addons.heldSeq = true
			on("botwrite", writeStep, studiotest.ToolStep{Say: "bot asked"})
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
				sh.clock.Advance(time.Minute)
				m.Chat, m.Direct, m.Mention, m.SenderID, m.SenderName = "C1", true, true, "11", "Ada"
				m.MessageID = fmt.Sprintf("m%d", n)
				Expect(r.conns.Ingest(ctx, "chat-addon", contract.ConnectorInbound{BindingID: r.binding.ID, ConnectorMessage: m})).To(Succeed())
			}
			say(contract.ConnectorMessage{Text: "botwrite"})
			waitFor("the bot's hold", func() bool { return len(out.posts("Waiting for your confirmation")) == 1 })
			idle(r.svc, alice, parent)
			return r, r.job(parent), say
		}

		DescribeTable("the host answers it, and nothing is confirmed",
			func(msg func(j handover.Job) contract.ConnectorMessage) {
				r, j, say := both()
				turns := len(r.h.Sent(j.ParentChat))
				say(msg(j))
				waitFor("the answer of the host", func() bool { return len(out.posts(web)) == 1 })
				Expect(out.posts(web)[0].Text).To(Equal(web))
				Expect(sh.addons.confirmed).To(BeEmpty())
				Expect(sh.addons.cancelled).To(BeEmpty())
				Expect(r.h.Sent(j.ParentChat)).To(HaveLen(turns), "the bot does not read it")
				Expect(r.hs.Get(ctx, j.ID)).To(HaveField("Requests", HaveEach(HaveField("Status", "open"))))
			},
			Entry("a reply yes", func(j handover.Job) contract.ConnectorMessage {
				return contract.ConnectorMessage{Text: "yes", ReplyTo: j.Messages[0].ID}
			}),
			Entry("a reply approve with a code", func(j handover.Job) contract.ConnectorMessage {
				return contract.ConnectorMessage{Text: "approve " + j.Requests[0].Code, ReplyTo: j.Messages[0].ID}
			}),
			Entry("a reply in any words", func(j handover.Job) contract.ConnectorMessage {
				return contract.ConnectorMessage{Text: "what is this?", ReplyTo: j.Messages[0].ID}
			}),
			Entry("approve with the code", func(j handover.Job) contract.ConnectorMessage {
				return contract.ConnectorMessage{Text: "approve " + j.Requests[0].Code}
			}),
			Entry("deny with the code", func(j handover.Job) contract.ConnectorMessage {
				return contract.ConnectorMessage{Text: "Deny " + strings.ToLower(j.Requests[0].Code) + "."}
			}),
			Entry("a button", func(j handover.Job) contract.ConnectorMessage {
				return contract.ConnectorMessage{Action: "handover:" + j.Requests[0].Code + ":approve"}
			}),
		)

		It("leaves a bare yes that is no reply to the bot's own hold", func() {
			_, _, say := both()
			say(contract.ConnectorMessage{Text: "yes"})
			waitFor("the confirmation", func() bool {
				sh.addons.mu.Lock()
				defer sh.addons.mu.Unlock()
				return len(sh.addons.confirmed) == 1
			})
			Expect(out.posts(web)).To(BeEmpty())
		})
	})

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
