package studio_test

import (
	"context"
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
		tr := studiobot.NewTransport(studiobot.Addon{ID: "chat-addon", Runtime: out, Kind: contract.ConnectorKind{
			ID: "chatty", Title: "Chatty", Delivery: contract.DeliveryPull, Actions: buttons}})
		r := newConnRigWith(sh, st, tr, script, nil)
		h, err := studio.NewHandovers(r.svc, studio.HandoverOptions{Store: hs, Bindings: st, Clock: sh.clock.Now, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		r.svc.SetHandovers(h)
		DeferCleanup(h.Close)
		r.agent, err = r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Support", Model: "m",
			Builtins: []string{builtins.GrantSavedAgents}, BuiltinsOn: []string{builtins.GroupSavedAgents}})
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
		Expect(lines).To(HaveLen(1+8), "the title is one line and at most 8 facts follow")
		for _, l := range lines[1:] {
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
