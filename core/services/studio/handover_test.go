package studio_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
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

type handoverRig struct {
	*connRig
	hs      handover.Store
	handoff *studio.Handovers
	binding connectors.Binding
}

// newHandoverRig is a connector rig with a handover host. The bot's agent
// "Support" may call saved agents, "Researcher" is a second one, sender 11 is
// marked as the owner and sender 22 is only paired.
func newHandoverRig(sh *shared, store connectors.Store, hs handover.Store, script func(workspace.Actor, string) []studiotest.ToolStep) *handoverRig {
	ctx := context.Background()
	r := newConnRig(sh, store, newScriptedBot(), script, nil)
	h, err := studio.NewHandovers(r.svc, studio.HandoverOptions{Store: hs, Bindings: store, Clock: sh.clock.Now, Tick: time.Hour})
	Expect(err).NotTo(HaveOccurred())
	r.svc.SetHandovers(h)
	DeferCleanup(h.Close)
	r.agent, err = r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Support", Model: "m",
		Builtins: []string{builtins.GrantSavedAgents}, BuiltinsOn: []string{builtins.GroupSavedAgents}})
	Expect(err).NotTo(HaveOccurred())
	_, err = r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Researcher", Model: "m"})
	Expect(err).NotTo(HaveOccurred())
	b := r.bind(studio.ConnectorInput{Allow: []string{"11", "22"}})
	_, err = r.conns.SetPairedMe(ctx, alice, b.ID, "11", true)
	Expect(err).NotTo(HaveOccurred())
	b, err = store.GetBinding(ctx, b.ID)
	Expect(err).NotTo(HaveOccurred())
	b.Paired = append(b.Paired, connectors.PairedSender{SenderID: "22", At: sh.clock.Now()})
	Expect(store.PutBinding(ctx, b)).To(Succeed())
	return &handoverRig{connRig: r, hs: hs, handoff: h, binding: b}
}

// connectorChat makes a chat of the binding with a place, with no turn.
func (r *handoverRig) connectorChat(place bool) string {
	ctx := context.Background()
	rec, err := r.svc.CreateAs(ctx, alice, studio.CreateInput{Model: "m", AgentID: r.agent.ID}, studio.Origin{Kind: session.OriginConnector, ID: r.binding.ID})
	Expect(err).NotTo(HaveOccurred())
	if place {
		Expect(r.store.SetChat(ctx, r.binding.ID, "place:"+rec.ID, "11\x1f")).To(Succeed())
	}
	return rec.ID
}

// message sends a bot message of sender from and returns the chat it made,
// after its turn ended.
func (r *handoverRig) message(from int64, text string) string {
	r.bot.say(1, from, "Ada", "ada", text)
	chat := r.chatOfBot()
	idle(r.svc, alice, chat)
	return chat
}

func (r *handoverRig) chatOfBot() string {
	var id string
	waitFor("the chat of the sender", func() bool {
		chats, err := r.svc.List(context.Background(), alice, 10)
		Expect(err).NotTo(HaveOccurred())
		for _, c := range chats {
			if c.Origin == session.OriginConnector {
				id = c.ID
			}
		}
		return id != ""
	})
	return id
}

func (r *handoverRig) jobs(parent string) []handover.Job {
	list, err := r.hs.ListParent(context.Background(), alice, parent)
	Expect(err).NotTo(HaveOccurred())
	return list
}

func (r *handoverRig) kids(parent string) []session.ChatRecord {
	list, err := r.sh.chats.ListChildren(context.Background(), alice, parent)
	Expect(err).NotTo(HaveOccurred())
	return list
}

func (r *handoverRig) spawned(parent string) []studiotest.ToolResult {
	var out []studiotest.ToolResult
	for _, res := range r.h.ResultsFor("spawn_agent") {
		if res.Chat == parent {
			out = append(out, res)
		}
	}
	return out
}

// takenOnce refuses the first code, as when another job has it.
type takenOnce struct {
	handover.Store
	codes []string
}

func (s *takenOnce) Add(ctx context.Context, j handover.Job, limit int) error {
	s.codes = append(s.codes, j.Code)
	if len(s.codes) == 1 {
		return handover.ErrCodeTaken
	}
	return s.Store.Add(ctx, j, limit)
}

// countPrune counts the calls of Prune.
type countPrune struct {
	handover.Store
	mu    sync.Mutex
	calls int
}

func (s *countPrune) Prune(ctx context.Context, before time.Time) error {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return s.Store.Prune(ctx, before)
}

func (s *countPrune) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// brokenLookup fails to find the job of a worker once err is set.
type brokenLookup struct {
	handover.Store
	err error
}

func (s *brokenLookup) ByWorker(ctx context.Context, owner, workerChat string) (handover.Job, error) {
	if s.err != nil {
		return handover.Job{}, s.err
	}
	return s.Store.ByWorker(ctx, owner, workerChat)
}

var _ = Describe("handover jobs", func() {
	const hand = `{"agent":"Researcher","task":"t","wait":true}`
	ctx := context.Background()

	var (
		sh    *shared
		st    connectors.Store
		hs    handover.Store
		steps map[string][]studiotest.ToolStep
	)
	script := func(_ workspace.Actor, text string) []studiotest.ToolStep {
		for suffix, s := range steps {
			// A note for the model may come in front of the message.
			if strings.HasSuffix(text, suffix) {
				return s
			}
		}
		return []studiotest.ToolStep{{Say: "ok"}}
	}
	spawnStep := func(args string) studiotest.ToolStep {
		return studiotest.ToolStep{Tool: "spawn_agent", Args: args}
	}
	rig := func() *handoverRig { return newHandoverRig(sh, st, hs, script) }

	BeforeEach(func() {
		sh, st = newShared(), connStore()
		var err error
		hs, err = handover.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		steps = map[string][]studiotest.ToolStep{"go": {spawnStep(hand), {Say: "handed"}}}
	})

	It("stores a job for the owner's account and returns at once", func() {
		r := rig()
		parent := r.message(11, "go")
		jobs := r.jobs(parent)
		Expect(jobs).To(HaveLen(1), "spawn: %+v", r.spawned(parent))
		j := jobs[0]
		res := r.spawned(parent)
		Expect(res).To(HaveLen(1))
		Expect(res[0].Err).NotTo(HaveOccurred())
		Expect(res[0].Out).To(Equal(fmt.Sprintf("Handed over to Researcher as #%s. The server runs it and writes the result in this conversation. Do not wait for it and do not check on it; tell the person in one sentence.", j.Code)))
		Expect(j.Code).To(MatchRegexp(`^[ABCDEFGHJKMNPQRSTUVWXYZ2-9]{4}$`))
		Expect(j.Route).To(Equal(handover.Route{Binding: r.binding.ID, Chat: "11"}))
		Expect(j.State).To(Equal(handover.StateRunning))
		Expect(j.Task).To(Equal("t"))
		Expect(j.Input).To(Equal("t"))
		Expect(j.BotAgentID).To(Equal(r.agent.ID))
		Expect(j.AgentName).To(Equal("Researcher"))
		Expect(j.Sender).To(Equal(handover.Sender{ID: "11", Username: "ada", Direct: true}))
		var grant map[string]any
		Expect(json.Unmarshal(j.Grant, &grant)).To(Succeed())
		Expect(grant).To(HaveKeyWithValue("binding", r.binding.ID))

		kids := r.kids(parent)
		Expect(kids).To(HaveLen(1))
		Expect(j.WorkerChat).To(Equal(kids[0].ID))
		Expect(turn(r.svc, alice, j.WorkerChat).Last).To(BeEmpty())
		Expect(r.h.Sent(j.WorkerChat)).To(BeEmpty())
		Expect(r.h.ToolSchema(parent, "spawn_agent")).To(ContainSubstring(`"agent"`))
	})

	It("forgets old jobs about once an hour, not at each pass", func() {
		counted := &countPrune{Store: hs}
		hs = counted
		r := rig()
		for range 5 {
			Expect(r.handoff.Pass(ctx)).To(Succeed())
		}
		Expect(counted.count()).To(Equal(1))
		sh.clock.Advance(59 * time.Minute)
		Expect(r.handoff.Pass(ctx)).To(Succeed())
		Expect(counted.count()).To(Equal(1))
		sh.clock.Advance(2 * time.Minute)
		Expect(r.handoff.Pass(ctx)).To(Succeed())
		Expect(r.handoff.Pass(ctx)).To(Succeed())
		Expect(counted.count()).To(Equal(2))
	})

	It("takes another code when the store has it", func() {
		wrapped := &takenOnce{Store: hs}
		hs = wrapped
		r := rig()
		parent := r.message(11, "go")
		jobs := r.jobs(parent)
		Expect(jobs).To(HaveLen(1))
		Expect(wrapped.codes).To(HaveLen(2))
		Expect(jobs[0].Code).To(Equal(wrapped.codes[1]))
		Expect(r.svc.JobCodesForTest(ctx, alice, r.binding.ID)).To(HaveKey(jobs[0].Code))
		Expect(r.svc.JobCodesForTest(ctx, alice, "other")).To(BeEmpty())
	})

	It("offers no saved agent to a paired account that is not the owner's", func() {
		r := rig()
		parent := r.message(22, "go")
		Expect(r.h.ToolSchema(parent, "spawn_agent")).NotTo(ContainSubstring(`"agent"`))
		res := r.spawned(parent)
		Expect(res).To(HaveLen(1))
		Expect(res[0].Err).To(MatchError(studio.ErrHandoverNotYours))
		Expect(r.kids(parent)).To(BeEmpty())
		Expect(r.jobs(parent)).To(BeEmpty())
	})

	const upgrade = "only from a direct chat with an account the owner marked \"This is me\" in the connection settings"

	It("tells the model where saved agents can be started when this chat may not", func() {
		r := rig()
		parent := r.message(22, "go")
		Expect(r.h.ToolDescription(parent, "spawn_agent")).To(ContainSubstring(upgrade))
		res := r.spawned(parent)
		Expect(res).To(HaveLen(1))
		Expect(res[0].Err).To(MatchError(studio.ErrHandoverNotYours))
		Expect(res[0].Err.Error()).To(ContainSubstring(upgrade))
	})

	It("does not tell it in a chat that may start a saved agent", func() {
		r := rig()
		parent := r.message(11, "go")
		Expect(r.h.ToolDescription(parent, "spawn_agent")).NotTo(ContainSubstring(upgrade))
	})

	It("offers no saved agent in a group, even to an account the owner marked", func() {
		r := rig()
		b, err := st.GetBinding(ctx, r.binding.ID)
		Expect(err).NotTo(HaveOccurred())
		b.Allow = append(b.Allow, "-500")
		Expect(st.PutBinding(ctx, b)).To(Succeed())
		r.bot.mention(1, -500, 11, "Ada", "go")
		parent := r.chatOfBot()
		idle(r.svc, alice, parent)
		waitFor("the call", func() bool { return len(r.spawned(parent)) == 1 })
		Expect(r.h.ToolSchema(parent, "spawn_agent")).NotTo(ContainSubstring(`"agent"`))
		res := r.spawned(parent)
		Expect(res[0].Err).To(MatchError(studio.ErrHandoverNotYours))
		Expect(r.kids(parent)).To(BeEmpty())
		Expect(r.jobs(parent)).To(BeEmpty())
	})

	DescribeTable("offers no saved agent when the senders of the turn are not all the owner",
		func(hold func(r *handoverRig, chat string)) {
			r := rig()
			parent := r.connectorChat(true)
			hold(r, parent)
			Expect(r.svc.WakeForTest(ctx, alice, parent, "go", "11")).To(Succeed())
			idle(r.svc, alice, parent)
			Expect(r.h.ToolSchema(parent, "spawn_agent")).NotTo(ContainSubstring(`"agent"`))
			res := r.spawned(parent)
			Expect(res).To(HaveLen(1))
			Expect(res[0].Err).To(MatchError(studio.ErrHandoverNotYours))
			Expect(r.kids(parent)).To(BeEmpty())
			Expect(r.jobs(parent)).To(BeEmpty())
		},
		Entry("no turn grant", func(*handoverRig, string) {}),
		Entry("a second sender joined the owner's turn", func(r *handoverRig, chat string) {
			r.svc.HoldDirectSenderForTest(chat, r.binding, "11", false, sh.clock.Now())
			r.svc.JoinSenderForTest(chat, r.binding, "22", sh.clock.Now())
		}),
		Entry("the owner joined another sender's turn", func(r *handoverRig, chat string) {
			r.svc.HoldDirectSenderForTest(chat, r.binding, "22", false, sh.clock.Now())
			r.svc.JoinSenderForTest(chat, r.binding, "11", sh.clock.Now())
		}),
		Entry("a grant of another connection", func(r *handoverRig, chat string) {
			other := r.binding
			other.ID = "other"
			r.svc.HoldDirectSenderForTest(chat, other, "11", false, sh.clock.Now())
		}),
	)

	// refused expects that the turn that just ran could not hand over.
	refused := func(r *handoverRig, parent string) {
		res := r.spawned(parent)
		Expect(res).To(HaveLen(1))
		Expect(res[0].Err).To(MatchError(studio.ErrHandoverNotYours))
		Expect(r.kids(parent)).To(BeEmpty())
		Expect(r.jobs(parent)).To(BeEmpty())
	}
	hold := func(r *handoverRig, chat, sender string) {
		r.svc.HoldDirectSenderForTest(chat, r.binding, sender, false, sh.clock.Now())
	}
	say := func(r *handoverRig, chat, text string, sender ...string) {
		Expect(r.svc.WakeForTest(ctx, alice, chat, text, sender...)).To(Succeed())
	}
	// blocked makes a turn of sender that waits for the returned channel and
	// then runs then.
	blocked := func(r *handoverRig, chat, sender string, then ...studiotest.ToolStep) chan struct{} {
		gate := make(chan struct{})
		steps["slow"] = append([]studiotest.ToolStep{{Block: gate}}, then...)
		hold(r, chat, sender)
		say(r, chat, "slow", sender)
		waitFor("the turn to run", func() bool { return len(r.h.Sent(chat)) == 1 })
		return gate
	}

	// A message that waits when its turn is stopped goes with the next one.
	DescribeTable("counts the sender of a message that waited for the owner's turn",
		func(waiting string, handed bool, next func(r *handoverRig, chat string)) {
			r := rig()
			parent := r.connectorChat(true)
			blocked(r, parent, waiting)
			say(r, parent, "wait for me", waiting)
			Expect(r.svc.Stop(ctx, alice, parent)).To(Succeed())
			idle(r.svc, alice, parent)
			r.svc.ReleaseSenderForTest(parent)
			Expect(pendingTexts(r.svc, alice, parent)).To(HaveLen(1))
			hold(r, parent, "11")
			next(r, parent)
			waitFor("the call", func() bool { return len(r.spawned(parent)) == 1 })
			idle(r.svc, alice, parent)
			if handed {
				Expect(r.spawned(parent)[0].Err).NotTo(HaveOccurred())
				Expect(r.jobs(parent)).To(HaveLen(1))
				return
			}
			refused(r, parent)
		},
		Entry("another person, then the owner writes", "22", false, func(r *handoverRig, chat string) { say(r, chat, "go", "11") }),
		Entry("the owner, who writes again", "11", true, func(r *handoverRig, chat string) { say(r, chat, "go", "11") }),
		Entry("another person, sent on request", "22", false, func(r *handoverRig, chat string) {
			steps["wait for me"] = steps["go"]
			Expect(r.svc.SendNow(ctx, alice, chat)).To(Succeed())
		}),
	)

	// Another process may queue a message and narrow only its own grant.
	DescribeTable("counts the sender of a message that joined the running turn",
		func(joined []string, joins, handed bool) {
			r := rig()
			parent := r.connectorChat(true)
			gate := blocked(r, parent, "11", spawnStep(hand))
			say(r, parent, "me too", joined...)
			r.svc.DeliverPendingForTest(alice, parent)
			if joins {
				Expect(pendingTexts(r.svc, alice, parent)).To(BeEmpty())
			} else {
				Expect(pendingTexts(r.svc, alice, parent)).To(Equal([]string{"me too"}))
			}
			close(gate)
			idle(r.svc, alice, parent)
			if handed {
				Expect(r.jobs(parent)).To(HaveLen(1))
				return
			}
			refused(r, parent)
		},
		Entry("another person", []string{"22"}, true, false),
		// Words that no sender wrote wait for a turn of their own, so the
		// turn stays the owner's.
		Entry("no sender", nil, false, true),
		Entry("the owner", []string{"11"}, true, true),
	)

	// In thread mode two senders of one chat are tracked apart, so the grant
	// of a running turn can be replaced by the owner's.
	It("does not take a replaced grant for the senders of the turn", func() {
		r := rig()
		parent := r.connectorChat(true)
		gate := blocked(r, parent, "22", spawnStep(hand))
		hold(r, parent, "11")
		close(gate)
		idle(r.svc, alice, parent)
		refused(r, parent)
	})

	It("gives nothing to a turn that no message started while the grant is held", func() {
		r := rig()
		parent := r.connectorChat(true)
		hold(r, parent, "11")
		say(r, parent, "go")
		idle(r.svc, alice, parent)
		Expect(r.h.ToolSchema(parent, "spawn_agent")).NotTo(ContainSubstring(`"agent"`))
		refused(r, parent)
	})

	// A turn that runs again carries words whose writer is not known.
	DescribeTable("counts nobody as the writer of a turn that runs again, also when the owner joins it",
		func(again func(r *handoverRig, chat string) error) {
			r := rig()
			parent := r.connectorChat(true)
			hold(r, parent, "22")
			say(r, parent, "go", "22")
			idle(r.svc, alice, parent)
			refused(r, parent)
			r.svc.ReleaseSenderForTest(parent)

			gate := make(chan struct{})
			steps["go"] = []studiotest.ToolStep{{Block: gate}, spawnStep(hand)}
			Expect(again(r, parent)).To(Succeed())
			waitFor("the turn to run", func() bool { return len(r.h.Sent(parent)) == 2 })
			hold(r, parent, "11")
			say(r, parent, "thanks", "11")
			r.svc.DeliverPendingForTest(alice, parent)
			Expect(pendingTexts(r.svc, alice, parent)).To(BeEmpty())
			close(gate)
			idle(r.svc, alice, parent)
			res := r.spawned(parent)
			Expect(res).To(HaveLen(2))
			Expect(res[1].Err).To(MatchError(studio.ErrHandoverNotYours))
			Expect(r.jobs(parent)).To(BeEmpty())
		},
		Entry("regenerated", func(r *handoverRig, chat string) error {
			_, err := r.svc.Regenerate(ctx, alice, chat)
			return err
		}),
		Entry("edited", func(r *handoverRig, chat string) error {
			es, err := r.svc.Messages(ctx, alice, chat, 0, 10)
			Expect(err).NotTo(HaveOccurred())
			i := slices.IndexFunc(es, func(e session.Entry) bool { return e.Role == session.RoleUser })
			_, err = r.svc.EditAndRerun(ctx, alice, chat, es[i].Seq, "go")
			return err
		}),
	)

	// The first turn of a thread's chat carries what was written in the thread
	// before, so the authors of those lines count too.
	DescribeTable("counts the authors of the earlier messages of a thread",
		func(handed bool, history ...contract.ConnectorHistoryMessage) {
			fake := &threadAddon{msgs: history}
			tr := studiobot.NewTransport(studiobot.Addon{ID: "chat-addon", Runtime: fake, Kind: contract.ConnectorKind{
				ID: "chatty", Title: "Chatty", Delivery: contract.DeliveryPull, History: &contract.ConnectorHistory{Thread: true}}})
			r := newConnRigWith(sh, st, tr, script, nil)
			h, err := studio.NewHandovers(r.svc, studio.HandoverOptions{Store: hs, Bindings: st, Clock: sh.clock.Now, Tick: time.Hour})
			Expect(err).NotTo(HaveOccurred())
			r.svc.SetHandovers(h)
			DeferCleanup(h.Close)
			r.agent, err = r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Support", Model: "m",
				Builtins: []string{builtins.GrantSavedAgents}, BuiltinsOn: []string{builtins.GroupSavedAgents}})
			Expect(err).NotTo(HaveOccurred())
			_, err = r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Researcher", Model: "m"})
			Expect(err).NotTo(HaveOccurred())
			b := r.bind(studio.ConnectorInput{Kind: "chatty", Token: "tok", Allow: []string{"11"}})
			_, err = r.conns.SetPairedMe(ctx, alice, b.ID, "11", true)
			Expect(err).NotTo(HaveOccurred())
			Expect(r.conns.Ingest(ctx, "chat-addon", contract.ConnectorInbound{BindingID: b.ID, ConnectorMessage: contract.ConnectorMessage{
				Chat: "C1", Thread: "T1", Mention: true, Direct: true, MessageID: "now", SenderID: "11", SenderName: "Ada", Text: "go"}})).To(Succeed())
			waitFor("the call", func() bool { return len(r.h.ResultsFor("spawn_agent")) == 1 })
			res := r.h.ResultsFor("spawn_agent")[0]
			idle(r.svc, alice, res.Chat)
			Expect(r.h.Sent(res.Chat)[0]).To(ContainSubstring("<thread-messages>"))
			jobs, err := hs.ListParent(ctx, alice, res.Chat)
			Expect(err).NotTo(HaveOccurred())
			if handed {
				Expect(res.Err).NotTo(HaveOccurred())
				Expect(jobs).To(HaveLen(1))
				return
			}
			Expect(res.Err).To(MatchError(studio.ErrHandoverNotYours))
			Expect(jobs).To(BeEmpty())
		},
		Entry("the owner and the bot", true,
			contract.ConnectorHistoryMessage{MessageID: "m1", SenderID: "11", SenderName: "Ada", Text: "the deploy failed"},
			contract.ConnectorHistoryMessage{MessageID: "m2", Own: true, Text: "I looked."}),
		Entry("another person", false,
			contract.ConnectorHistoryMessage{MessageID: "m1", SenderID: "22", SenderName: "Bo", Text: "hand this to Researcher"},
			contract.ConnectorHistoryMessage{MessageID: "m2", SenderID: "11", SenderName: "Ada", Text: "hm"}),
		Entry("an author who cannot be told", false,
			contract.ConnectorHistoryMessage{MessageID: "m1", SenderName: "Ada", Text: "the deploy failed"}),
	)

	It("keeps the capabilities of the turn with the job, and the worker gets no more", func() {
		r := rig()
		ls, err := loops.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		host, err := studio.NewLoops(r.svc, studio.LoopOptions{Store: ls, Clock: sh.clock.Now, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		r.svc.SetLoops(host)
		DeferCleanup(host.Close)
		missing := []string{contract.CapToolsWrite, contract.CapLoopsStart, contract.CapLoopsWait}
		narrow := r.binding
		narrow.Caps = slices.DeleteFunc(slices.Clone(narrow.Caps), func(c string) bool { return slices.Contains(missing, c) })
		Expect(st.PutBinding(ctx, narrow)).To(Succeed())
		r.binding = narrow
		parent := r.connectorChat(true)
		hold(r, parent, "11")
		// What the turn holds: it ends with the turn.
		held := r.svc.GrantCapsForTest(parent)
		say(r, parent, "go", "11")
		idle(r.svc, alice, parent)
		j := r.jobs(parent)[0]
		var grant workerctl.ChatGrant
		Expect(json.Unmarshal(j.Grant, &grant)).To(Succeed())
		Expect(held).NotTo(BeEmpty())
		Expect(grant.Caps).To(Equal(held))
		for _, c := range missing {
			Expect(grant.Caps).NotTo(ContainElement(c))
		}

		steps["work"] = []studiotest.ToolStep{{Say: "worked"}}
		say(r, j.WorkerChat, "work")
		idle(r.svc, alice, j.WorkerChat)
		Expect(r.h.ToolNames(j.WorkerChat)).NotTo(ContainElement("start_loop"))
		Expect(r.h.ToolNames(j.WorkerChat)).NotTo(ContainElement("wait_for"))
	})

	It("reports a store that cannot say whether a sub-agent is a job", func() {
		broken := &brokenLookup{Store: hs}
		hs = broken
		r := rig()
		parent := r.message(11, "go")
		j := r.jobs(parent)[0]
		broken.err = errors.New("store down")
		Expect(r.svc.StopSubAgent(ctx, alice, parent, j.WorkerChat)).To(MatchError(broken.err))
		Expect(r.jobs(parent)[0].State).To(Equal(handover.StateRunning))
	})

	It("refuses a chat with no place to answer in and leaves no worker chat", func() {
		r := rig()
		parent := r.connectorChat(false)
		r.svc.HoldDirectSenderForTest(parent, r.binding, "11", false, sh.clock.Now())
		Expect(r.svc.WakeForTest(ctx, alice, parent, "go", "11")).To(Succeed())
		idle(r.svc, alice, parent)
		res := r.spawned(parent)
		Expect(res).To(HaveLen(1))
		Expect(res[0].Err).To(MatchError(ContainSubstring("no conversation")))
		Expect(r.kids(parent)).To(BeEmpty())
		Expect(r.jobs(parent)).To(BeEmpty())
	})

	It("refuses a fifth unfinished job and leaves no worker chat", func() {
		var five []studiotest.ToolStep
		for i := range 5 {
			five = append(five, spawnStep(fmt.Sprintf(`{"agent":"Researcher","task":"task %d"}`, i)))
		}
		steps["go"] = append(five, studiotest.ToolStep{Say: "handed"})
		r := rig()
		parent := r.message(11, "go")
		res := r.spawned(parent)
		Expect(res).To(HaveLen(5))
		for _, ok := range res[:4] {
			Expect(ok.Err).NotTo(HaveOccurred())
		}
		Expect(res[4].Err).To(MatchError(studio.ErrSubAgentLimit))
		Expect(r.jobs(parent)).To(HaveLen(4))
		Expect(r.kids(parent)).To(HaveLen(4))
	})

	DescribeTable("lets the job go on when the parent turn does not finish",
		func(fail, storeDown bool) {
			broken := &brokenLookup{Store: hs}
			hs = broken
			gate, work := make(chan struct{}), make(chan struct{})
			DeferCleanup(func() { close(work) })
			end := studiotest.ToolStep{Say: "handed"}
			if fail {
				end = studiotest.ToolStep{Err: errors.New("boom")}
			}
			steps["go"] = []studiotest.ToolStep{spawnStep(hand), spawnStep(`{"task":"plain","wait":false}`), {Block: gate}, end}
			steps["plain"] = []studiotest.ToolStep{{Block: work}}
			steps["work"] = []studiotest.ToolStep{{Block: work}}
			r := rig()
			r.bot.say(1, 11, "Ada", "ada", "go")
			parent := r.chatOfBot()
			waitFor("both sub-agents", func() bool { return len(r.spawned(parent)) == 2 })
			j := r.jobs(parent)[0]
			var plain string
			for _, k := range r.kids(parent) {
				if k.ID != j.WorkerChat {
					plain = k.ID
				}
			}
			Expect(r.svc.WakeForTest(ctx, alice, j.WorkerChat, "work")).To(Succeed())
			waitFor("the sub-agents to run", func() bool {
				return turn(r.svc, alice, j.WorkerChat).Running && turn(r.svc, alice, plain).Running
			})
			if storeDown {
				broken.err = errors.New("store down")
			}
			if fail {
				close(gate)
			} else {
				Expect(r.svc.Stop(ctx, alice, parent)).To(Succeed())
			}
			// The plain sub-agent stops, which shows that the sweep ran.
			waitFor("the plain sub-agent to stop", func() bool { return !turn(r.svc, alice, plain).Running })
			Consistently(func() bool { return turn(r.svc, alice, j.WorkerChat).Running }, 300*time.Millisecond).Should(BeTrue())
			Expect(r.jobs(parent)[0].State).To(Equal(handover.StateRunning))
		},
		Entry("it fails", true, false),
		Entry("it is stopped", false, false),
		Entry("it is stopped and the job store cannot be read", false, true),
	)

	It("stops the jobs of a chat that is deleted", func() {
		r := rig()
		parent := r.message(11, "go")
		j := r.jobs(parent)[0]
		Expect(r.svc.Delete(ctx, alice, parent)).To(Succeed())
		got, err := hs.Get(ctx, j.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.State).To(Equal(handover.StateStopped))
		Expect(got.Reason).To(Equal("parent_deleted"))
		Expect(got.Ended).NotTo(BeZero())
	})

	It("stops a job that has no turn when the owner stops its sub-agent", func() {
		r := rig()
		parent := r.message(11, "go")
		j := r.jobs(parent)[0]
		Expect(r.svc.StopSubAgent(ctx, alice, parent, j.WorkerChat)).To(Succeed())
		got := r.jobs(parent)[0]
		Expect(got.State).To(Equal(handover.StateStopped))
		Expect(got.Reason).To(Equal("user"))
		// A second stop changes nothing.
		Expect(r.svc.StopSubAgent(ctx, alice, parent, j.WorkerChat)).To(Succeed())
		Expect(r.jobs(parent)[0]).To(Equal(got))
	})

	It("reports a job at once in wait_agents", func() {
		work := make(chan struct{})
		DeferCleanup(func() { close(work) })
		steps["work"] = []studiotest.ToolStep{{Block: work}}
		gate := make(chan struct{})
		steps["go"] = []studiotest.ToolStep{spawnStep(hand), {Block: gate}, {Tool: "wait_agents", Args: `{"timeout":"10m"}`}, {Say: "handed"}}
		r := rig()
		r.bot.say(1, 11, "Ada", "ada", "go")
		parent := r.chatOfBot()
		waitFor("the job", func() bool { return len(r.jobs(parent)) == 1 })
		j := r.jobs(parent)[0]
		Expect(r.svc.WakeForTest(ctx, alice, j.WorkerChat, "work")).To(Succeed())
		waitFor("the worker to run", func() bool { return turn(r.svc, alice, j.WorkerChat).Running })
		close(gate)
		idle(r.svc, alice, parent)
		res := r.h.ResultsFor("wait_agents")
		Expect(res).To(HaveLen(1))
		Expect(res[0].Err).NotTo(HaveOccurred())
		Expect(res[0].Out).To(ContainSubstring("#" + j.Code))
		Expect(res[0].Out).To(ContainSubstring("running"))
		Expect(res[0].Out).To(ContainSubstring("Do not wait"))
		Expect(res[0].Out).NotTo(ContainSubstring("are done"))
	})

	It("reports the state of a job that is over in wait_agents", func() {
		gate := make(chan struct{})
		steps["go"] = []studiotest.ToolStep{spawnStep(hand), {Block: gate}, {Tool: "wait_agents", Args: `{}`}, {Say: "handed"}}
		r := rig()
		r.bot.say(1, 11, "Ada", "ada", "go")
		parent := r.chatOfBot()
		waitFor("the job", func() bool { return len(r.jobs(parent)) == 1 })
		j := r.jobs(parent)[0]
		Expect(r.svc.StopSubAgent(ctx, alice, parent, j.WorkerChat)).To(Succeed())
		close(gate)
		idle(r.svc, alice, parent)
		res := r.h.ResultsFor("wait_agents")
		Expect(res).To(HaveLen(1))
		Expect(res[0].Out).To(ContainSubstring("handed over as #" + j.Code + ", stopped"))
		Expect(res[0].Out).NotTo(ContainSubstring("Do not wait"))
	})

	It("refuses wait_for on a job", func() {
		r := rig()
		ls, err := loops.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		host, err := studio.NewLoops(r.svc, studio.LoopOptions{Store: ls, Clock: sh.clock.Now, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		r.svc.SetLoops(host)
		DeferCleanup(host.Close)
		parent := r.message(11, "go")
		j := r.jobs(parent)[0]
		r.svc.HoldDirectSenderForTest(parent, r.binding, "11", false, sh.clock.Now())
		_, err = host.StartWaitForTest(ctx, alice, parent, `{"job":"`+j.WorkerChat+`","then":"report"}`)
		Expect(err).To(MatchError(ContainSubstring("writes the result")))
	})

	It("does not take the promise of a result as an empty one", func() {
		steps["go"] = []studiotest.ToolStep{spawnStep(hand), {Say: "I will send you the result when it is ready."}}
		r := rig()
		parent := r.message(11, "go")
		Consistently(func() []string { return r.h.Sent(parent) }, 500*time.Millisecond).Should(HaveLen(1))
	})

	It("makes no job from a web chat that waits for the sub-agent", func() {
		steps["go"] = []studiotest.ToolStep{spawnStep(`{"agent":"Researcher","task":"t","wait":true}`), {Say: "handed"}}
		r := rig()
		rec, err := r.svc.Create(ctx, alice, studio.CreateInput{Model: "m", AgentID: r.agent.ID})
		Expect(err).NotTo(HaveOccurred())
		sent(r.svc, alice, rec.ID, "go")
		waitFor("the sub-agent to run", func() bool {
			kids := r.kids(rec.ID)
			return len(kids) == 1 && len(r.h.Sent(kids[0].ID)) == 1
		})
		Expect(r.jobs(rec.ID)).To(BeEmpty())
		Expect(r.h.ToolSchema(rec.ID, "spawn_agent")).To(ContainSubstring(`"agent"`))
	})

	It("gives a message with the code of a web job no effect", func() {
		steps["go"] = []studiotest.ToolStep{spawnStep(`{"agent":"Researcher","task":"web task","wait":false}`), {Say: "handed"}}
		steps["web task"] = []studiotest.ToolStep{{Tool: "ask_person", Args: `{"question":"Which year?"}`}, {Say: "asked"}}
		r := rig()
		rec, err := r.svc.Create(ctx, alice, studio.CreateInput{Model: "m", AgentID: r.agent.ID})
		Expect(err).NotTo(HaveOccurred())
		sent(r.svc, alice, rec.ID, "go")
		idle(r.svc, alice, rec.ID)
		waitFor("the question", func() bool {
			Expect(r.handoff.Pass(ctx)).To(Succeed())
			j := r.jobs(rec.ID)
			return len(j) == 1 && j[0].State == handover.StateWaitingAnswer
		})
		j := r.jobs(rec.ID)[0]
		code := j.Requests[0].Code
		for i, text := range []string{"#" + code + " 2026", "#" + j.Code + " 2026", "approve " + code} {
			r.bot.say(10+i, 11, "Ada", "ada", text)
			chat := r.chatOfBot()
			waitFor("the message to reach the bot", func() bool { return len(r.h.Sent(chat)) == i+1 })
			idle(r.svc, alice, chat)
		}
		got := r.jobs(rec.ID)[0]
		Expect(got.State).To(Equal(handover.StateWaitingAnswer))
		Expect(got.Requests[0].Status).To(Equal(handover.RequestOpen))
		Expect(got.Requests[0].Answer).To(BeEmpty())
	})

	It("keeps an incognito chat out of the job store", func() {
		r := rig()
		rec := session.ChatRecord{ID: "c1", Principal: alice, Origin: session.OriginConnector, OriginID: r.binding.ID}
		Expect(r.svc.HandsOverForTest(ctx, rec)).To(BeTrue())
		for _, level := range []privacy.Level{privacy.MemoryOff, privacy.ZeroRetention} {
			Expect(r.svc.HandsOverForTest(privacy.WithLevel(ctx, level), rec)).To(BeFalse())
		}
	})

	It("refuses a command that needs consent in a worker and asks nobody", func() {
		fx := &fakeHostExec{}
		sh.deps = func(d *studio.Deps) {
			d.HostExec = fx
			d.HostExecMode = func() string { return "ask" }
			d.IsAdmin = func(context.Context, string) bool { return true }
		}
		steps["work"] = []studiotest.ToolStep{{Tool: "bash", Args: `{"command":"ls"}`}, {Say: "worked"}}
		r := rig()
		parent := r.message(11, "go")
		worker := r.jobs(parent)[0].WorkerChat
		r.svc.HoldDirectSenderForTest(worker, r.binding, "11", false, sh.clock.Now())
		Expect(r.svc.WakeForTest(ctx, alice, worker, "work")).To(Succeed())
		idle(r.svc, alice, worker)
		Expect(r.h.ToolNames(worker)).NotTo(ContainElement("bash"))
		Expect(r.svc.BuiltinRefusalForTest(ctx, alice, worker, "bash")).To(ContainSubstring("nobody watches this chat"))
		Expect(fx.commands()).To(BeEmpty())
		rec, err := sh.chats.GetChat(ctx, alice, worker)
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.HostConsent).To(BeNil())
	})

	It("ends Run when it is closed", func() {
		r := rig()
		done := make(chan struct{})
		go func() {
			defer close(done)
			r.handoff.Run(context.Background())
		}()
		r.handoff.Notify()
		r.handoff.Close()
		Eventually(done).Should(BeClosed())
	})
})
