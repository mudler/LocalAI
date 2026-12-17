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

	"github.com/mudler/LocalAI/core/privacy"
	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/loops"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

const (
	webTitle = "Sub-agent Researcher: research"
	webDone  = "[Sub-agent finished: " + webTitle + "]\nchild done: 7"
)

// webRig is a service with a handover host and no connectors: what a web chat
// has.
type webRig struct {
	*trigRig
	hs      handover.Store
	handoff *studio.Handovers
	agent   agents.Agent
}

func newWebRig(sh *shared, hs handover.Store, script func(workspace.Actor, string) []studiotest.ToolStep) *webRig {
	ctx := context.Background()
	r := sh.rig(script, studio.TriggerOptions{})
	h, err := studio.NewHandovers(r.svc, studio.HandoverOptions{Store: hs, Bindings: connStore(), Clock: sh.clock.Now, Tick: time.Hour})
	Expect(err).NotTo(HaveOccurred())
	r.svc.SetHandovers(h)
	DeferCleanup(h.Close)
	w := &webRig{trigRig: r, hs: hs, handoff: h}
	list, err := r.svc.Agents(ctx, alice)
	Expect(err).NotTo(HaveOccurred())
	for _, a := range list {
		if a.Name == "Support" {
			w.agent = a
		}
	}
	if w.agent.ID == "" {
		w.agent, err = r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Support", Model: "m",
			Builtins: []string{builtins.GrantSavedAgents}, BuiltinsOn: []string{builtins.GroupSavedAgents}, Addons: []string{"office"}})
		Expect(err).NotTo(HaveOccurred())
		_, err = r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Researcher", Model: "m", Addons: []string{"office"}})
		Expect(err).NotTo(HaveOccurred())
	}
	return w
}

func (w *webRig) chat(ctx context.Context) string {
	rec, err := w.svc.Create(ctx, alice, studio.CreateInput{Model: "m", AgentID: w.agent.ID})
	Expect(err).NotTo(HaveOccurred())
	return rec.ID
}

// hand sends "go" to a new web chat and waits for its turn.
func (w *webRig) hand() string {
	id := w.chat(context.Background())
	sent(w.svc, alice, id, "go")
	idle(w.svc, alice, id)
	return id
}

func (w *webRig) jobs(parent string) []handover.Job {
	list, err := w.hs.ListParent(context.Background(), alice, parent)
	Expect(err).NotTo(HaveOccurred())
	return list
}

func (w *webRig) job(parent string) handover.Job {
	list := w.jobs(parent)
	Expect(list).To(HaveLen(1), "spawn: %+v", w.h.ResultsFor("spawn_agent"))
	return list[0]
}

func (w *webRig) pass() {
	GinkgoHelper()
	Expect(w.handoff.Pass(context.Background())).To(Succeed())
}

// until makes passes until f holds.
func (w *webRig) until(what string, f func() bool) {
	GinkgoHelper()
	waitFor(what, func() bool {
		w.pass()
		return f()
	})
}

// messages are the messages a chat was given, in its transcript or waiting.
func (w *webRig) messages(chat string) []string {
	entries, err := w.sh.chats.Entries(context.Background(), chat, 0, 200)
	Expect(err).NotTo(HaveOccurred())
	var out []string
	for _, e := range entries {
		if e.Role == session.RoleUser {
			out = append(out, e.Text)
		}
	}
	return out
}

func (w *webRig) reports(chat string) int {
	n := 0
	for _, m := range w.messages(chat) {
		n += strings.Count(m, "[Sub-agent finished:")
	}
	return n
}

// lostMark fails the write that marks the result notice as sent, once: a
// process that stopped after the message went to the parent.
type lostMark struct {
	handover.Store
	mu   sync.Mutex
	lost bool
}

func (s *lostMark) Update(ctx context.Context, id string, change func(*handover.Job) error) (handover.Job, error) {
	return s.Store.Update(ctx, id, func(j *handover.Job) error {
		if err := change(j); err != nil {
			return err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, n := range j.Notices {
			if n.Kind == "done" && !n.Sent.IsZero() && !s.lost {
				s.lost = true
				return errors.New("the process stopped")
			}
		}
		return nil
	})
}

// failingTurns fails the claim of a turn of one chat.
type failingTurns struct {
	store.Store
	mu   sync.Mutex
	chat string
}

func (s *failingTurns) fail(chat string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chat = chat
}

func (s *failingTurns) check(chat string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if chat == s.chat {
		return errors.New("the chat store is down")
	}
	return nil
}

func (s *failingTurns) ClaimTurn(ctx context.Context, p, chat, run string) error {
	if err := s.check(chat); err != nil {
		return err
	}
	return s.Store.ClaimTurn(ctx, p, chat, run)
}

func (s *failingTurns) ClaimTurnFor(ctx context.Context, p, chat, run string, l store.RunLimits) error {
	if err := s.check(chat); err != nil {
		return err
	}
	return s.Store.ClaimTurnFor(ctx, p, chat, run, l)
}

var _ = Describe("handover jobs of web chats", func() {
	const spawn = `{"agent":"Researcher","task":"research","wait":false}`
	ctx := context.Background()

	var (
		sh    *shared
		hs    handover.Store
		mu    sync.Mutex
		steps map[string][]studiotest.ToolStep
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
	spawnStep := func(args string) studiotest.ToolStep {
		return studiotest.ToolStep{Tool: "spawn_agent", Args: args}
	}
	rig := func() *webRig { return newWebRig(sh, hs, script) }
	// loopHost gives the rig loops and waits.
	loopHost := func(r *webRig) *studio.Loops {
		ls, err := loops.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		host, err := studio.NewLoops(r.svc, studio.LoopOptions{Store: ls, Clock: sh.clock.Now, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		r.svc.SetLoops(host)
		DeferCleanup(host.Close)
		return host
	}
	block := func() chan struct{} {
		c := make(chan struct{})
		DeferCleanup(func() {
			select {
			case <-c:
			default:
				close(c)
			}
		})
		return c
	}

	BeforeEach(func() {
		sh = newShared()
		var err error
		hs, err = handover.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		steps = map[string][]studiotest.ToolStep{
			"go":       {spawnStep(spawn), {Say: "handed"}},
			"research": {{Say: "child done: 7"}},
		}
	})

	It("keeps a background saved agent as a job with no route, sender or grant", func() {
		r := rig()
		id := r.chat(ctx)
		events, cancel, err := r.svc.Events(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		defer cancel()
		sent(r.svc, alice, id, "go")
		idle(r.svc, alice, id)
		j := r.job(id)
		Expect(j.Route).To(Equal(handover.Route{}))
		Expect(j.Sender).To(Equal(handover.Sender{}))
		Expect(j.Grant).To(BeEmpty())
		Expect(j.State).To(Equal(handover.StateRunning))
		Expect(j.Input).To(Equal("research"))
		res := r.h.ResultsFor("spawn_agent")
		Expect(res).To(HaveLen(1))
		Expect(res[0].Err).NotTo(HaveOccurred())
		Expect(res[0].Out).To(HavePrefix("Started sub-agent " + j.WorkerChat + " in the background."))
		Expect(r.h.Sent(j.WorkerChat)).To(BeEmpty(), "the server starts the worker")
		Eventually(events).Should(Receive(And(
			HaveField("Kind", session.KindSubAgentStarted), HaveField("IDs", []string{j.WorkerChat}), HaveField("Text", webTitle))))
	})

	It("leaves a foreground saved agent as it was", func() {
		on("go", spawnStep(`{"agent":"Researcher","task":"research","wait":true}`), studiotest.ToolStep{Say: "handed"})
		r := rig()
		id := r.hand()
		Expect(r.jobs(id)).To(BeEmpty())
		res := r.h.ResultsFor("spawn_agent")
		Expect(res).To(HaveLen(1))
		Expect(res[0].Out).To(Equal("child done: 7"))
	})

	It("delivers the result once, as a message and an event, without connectors", func() {
		r := rig()
		id := r.chat(ctx)
		events, cancel, err := r.svc.Events(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		defer cancel()
		var seen []session.EventKind
		var seenMu sync.Mutex
		go func() {
			for e := range events {
				seenMu.Lock()
				seen = append(seen, e.Kind)
				seenMu.Unlock()
			}
		}()
		sent(r.svc, alice, id, "go")
		idle(r.svc, alice, id)
		r.until("the result", func() bool { return r.reports(id) == 1 })
		idle(r.svc, alice, id)
		for range 3 {
			sh.clock.Advance(11 * time.Minute)
			r.pass()
		}
		Expect(r.reports(id)).To(Equal(1))
		Expect(r.messages(id)).To(ContainElement(webDone))
		j := r.job(id)
		Expect(j.State).To(Equal(handover.StateDone))
		Expect(j.Notices).To(HaveLen(1))
		Expect(j.Notices[0].Sent.IsZero()).To(BeFalse())
		Eventually(func() []session.EventKind {
			seenMu.Lock()
			defer seenMu.Unlock()
			return slices.Clone(seen)
		}).Should(ContainElement(session.KindSubAgentDone))
	})

	It("delivers the message once after a restart between the end of the worker and the delivery", func() {
		a := rig()
		id := a.hand()
		// One pass starts the worker. A later pass of the first process can
		// find the worker ended and deliver, which is not the case under test.
		a.pass()
		waitFor("the worker to run", func() bool { return len(a.h.Sent(a.job(id).WorkerChat)) == 1 })
		worker := a.job(id).WorkerChat
		idle(a.svc, alice, worker)
		Expect(a.reports(id)).To(BeZero())

		b := newWebRig(sh, hs, script)
		b.until("the result", func() bool { return b.reports(id) == 1 })
		idle(b.svc, alice, id)
		sh.clock.Advance(11 * time.Minute)
		b.pass()
		a.pass()
		Expect(b.reports(id)).To(Equal(1))
	})

	It("does not send the message again when the process stopped before it marked it sent", func() {
		hs = &lostMark{Store: hs}
		r := rig()
		id := r.hand()
		r.until("the result", func() bool { return r.reports(id) == 1 })
		idle(r.svc, alice, id)
		Expect(r.job(id).Notices[0].Sent.IsZero()).To(BeTrue(), "the mark was lost")
		sh.clock.Advance(11 * time.Minute)
		r.pass()
		Expect(r.job(id).Notices[0].Sent.IsZero()).To(BeFalse())
		Expect(r.reports(id)).To(Equal(1))
	})

	It("delivers the message once when two processes make a pass together", func() {
		a := rig()
		id := a.hand()
		a.until("the worker to run", func() bool { return len(a.h.Sent(a.job(id).WorkerChat)) == 1 })
		idle(a.svc, alice, a.job(id).WorkerChat)
		b := newWebRig(sh, hs, script)
		var wg sync.WaitGroup
		for _, r := range []*webRig{a, b} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer GinkgoRecover()
				r.pass()
			}()
		}
		wg.Wait()
		a.until("the result", func() bool { return a.reports(id) > 0 })
		Consistently(func() int { a.pass(); b.pass(); return a.reports(id) }, "300ms", "30ms").Should(Equal(1))
	})

	It("sends no second message to a chat whose wait_for watches the worker", func() {
		release := block()
		on("research", studiotest.ToolStep{Block: release}, studiotest.ToolStep{Say: "child done: 7"})
		r := rig()
		host := loopHost(r)
		id := r.hand()
		r.until("the worker to run", func() bool { return len(r.h.Sent(r.job(id).WorkerChat)) == 1 })
		worker := r.job(id).WorkerChat
		out, err := host.StartWaitForTest(ctx, alice, id, `{"job":"`+worker+`","then":"report it"}`)
		Expect(err).NotTo(HaveOccurred(), "out: %s", out)
		close(release)
		r.until("the job to end", func() bool { return r.job(id).State.Final() })
		for range 3 {
			sh.clock.Advance(11 * time.Minute)
			r.pass()
		}
		Expect(r.reports(id)).To(BeZero())
		waitFor("the wait to wake the parent", func() bool {
			sh.clock.Advance(time.Minute)
			host.Pass(ctx)
			return slices.ContainsFunc(r.h.Sent(id), func(m string) bool { return strings.Contains(m, "child done: 7") })
		})
		Expect(r.reports(id)).To(BeZero())
	})

	It("counts a waiting worker as running for wait_for", func() {
		on("research", studiotest.ToolStep{Tool: "ask_person", Args: `{"question":"Which year?"}`}, studiotest.ToolStep{Say: "asked"})
		r := rig()
		host := loopHost(r)
		id := r.hand()
		r.until("the question", func() bool { return r.job(id).State == handover.StateWaitingAnswer })
		_, err := host.StartWaitForTest(ctx, alice, id, `{"job":"`+r.job(id).WorkerChat+`","then":"report it"}`)
		Expect(err).NotTo(HaveOccurred())
		Consistently(func() bool {
			sh.clock.Advance(time.Minute)
			host.Pass(ctx)
			return slices.ContainsFunc(r.h.Sent(id), func(m string) bool { return strings.Contains(m, "[Wait ended") })
		}, "300ms", "30ms").Should(BeFalse(), "the job waits for the person, so it is not finished")
	})

	DescribeTable("ends a job that waits for the person",
		func(end func(r *webRig, parent, worker string), state handover.State) {
			on("research", studiotest.ToolStep{Tool: "ask_person", Args: `{"question":"Which year?"}`}, studiotest.ToolStep{Say: "asked"})
			r := rig()
			host := loopHost(r)
			id := r.hand()
			r.until("the question", func() bool { return r.job(id).State == handover.StateWaitingAnswer })
			worker := r.job(id).WorkerChat
			idle(r.svc, alice, worker)
			_, err := host.StartWaitForTest(ctx, alice, id, `{"job":"`+worker+`","then":"report it"}`)
			Expect(err).NotTo(HaveOccurred())

			end(r, id, worker)
			r.until("the job to end", func() bool { return r.job(id).State == state })
			var wake string
			waitFor("the wait to wake the parent", func() bool {
				sh.clock.Advance(time.Minute)
				host.Pass(ctx)
				for _, m := range r.h.Sent(id) {
					if strings.Contains(m, "[Wait ended") {
						wake = m
					}
				}
				return wake != ""
			})
			Expect(wake).To(ContainSubstring("finished: " + string(state)))
			Expect(wake).NotTo(ContainSubstring("asked"), "the last words of a dead job are not its result")
			j := r.job(id)
			Expect(r.handoff.AnswerForTest(ctx, j.ID, j.Requests[0].Code, "2026", alice)).To(MatchError(studio.ErrRequestClosed))
			Expect(r.reports(id)).To(BeZero())
		},
		Entry("by a stop", func(r *webRig, parent, worker string) {
			Expect(r.svc.StopSubAgent(ctx, alice, parent, worker)).To(Succeed())
		}, handover.StateStopped),
		Entry("when the question expires", func(*webRig, string, string) {
			sh.clock.Advance(25 * time.Hour)
		}, handover.StateExpired),
	)

	It("shows a job that waits for the person as running, with its task still open", func() {
		on("research", studiotest.ToolStep{Tool: "ask_person", Args: `{"question":"Which year?"}`}, studiotest.ToolStep{Say: "asked"})
		r := rig()
		id := r.hand()
		r.until("the question", func() bool { return r.job(id).State == handover.StateWaitingAnswer })
		worker := r.job(id).WorkerChat
		idle(r.svc, alice, worker)
		running := func() bool {
			list, err := r.svc.SubAgents(ctx, alice, id)
			Expect(err).NotTo(HaveOccurred())
			Expect(list).To(HaveLen(1))
			return list[0].Turn.Running
		}
		Expect(running()).To(BeTrue())
		Expect(r.svc.BusyWithTaskForTest(ctx, alice, id)).To(BeTrue())
		Expect(r.svc.StopSubAgent(ctx, alice, id, worker)).To(Succeed())
		Expect(running()).To(BeFalse())
		Expect(r.svc.BusyWithTaskForTest(ctx, alice, id)).To(BeFalse())
	})

	DescribeTable("has nothing to tell a chat that was deleted",
		func(claimed bool) {
			hs = &lostMark{Store: hs}
			r := rig()
			id := r.hand()
			r.until("the result", func() bool { return r.reports(id) == 1 })
			idle(r.svc, alice, id)
			j := r.job(id)
			Expect(j.State).To(Equal(handover.StateDone))
			Expect(j.Notices[0].Sent.IsZero()).To(BeTrue())
			if !claimed {
				_, err := hs.Update(ctx, j.ID, func(w *handover.Job) error {
					w.Notices[0].Claimed, w.Notices[0].After = time.Time{}, 0
					return nil
				})
				Expect(err).NotTo(HaveOccurred())
			}
			Expect(r.svc.Delete(ctx, alice, id)).To(Succeed())
			sh.clock.Advance(11 * time.Minute)
			r.pass()
			got, err := hs.Get(ctx, j.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(got.Notices[0].Sent.IsZero()).To(BeFalse(), "the notice is closed, not tried for ever")
		},
		Entry("after a claim", true),
		Entry("before a claim", false),
	)

	It("lines the result up behind a running turn that has a confirmed tool result", func() {
		work, turnHeld := block(), block()
		on("research", studiotest.ToolStep{Block: work}, studiotest.ToolStep{Say: "child done: 7"})
		on("hold", studiotest.ToolStep{Block: turnHeld}, studiotest.ToolStep{Say: "held"})
		r := rig()
		id := r.hand()
		r.until("the worker to run", func() bool { return len(r.h.Sent(r.job(id).WorkerChat)) == 1 })
		sent(r.svc, alice, id, "hold")
		waitFor("the parent turn", func() bool { return len(r.h.Sent(id)) == 2 })
		Expect(sh.chats.AppendOutputOnce(ctx, alice, id, "op1", "written")).To(Succeed())
		close(work)
		r.until("the result to be given", func() bool {
			j := r.job(id)
			return j.State == handover.StateDone && !j.Notices[0].Sent.IsZero()
		})
		waiting, err := sh.chats.Pending(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		Expect(waiting).To(HaveLen(1))
		Expect(waiting[0].Text).To(Equal(webDone))
		close(turnHeld)
		waitFor("the result", func() bool { return r.reports(id) == 1 })
	})

	It("waits for a web job with wait_agents", func() {
		release := block()
		on("research", studiotest.ToolStep{Block: release}, studiotest.ToolStep{Say: "child done: 7"})
		on("check", studiotest.ToolStep{Tool: "wait_agents", Args: `{"timeout":"10m"}`}, studiotest.ToolStep{Say: "checked"})
		r := rig()
		id := r.hand()
		r.until("the worker to run", func() bool { return len(r.h.Sent(r.job(id).WorkerChat)) == 1 })
		sent(r.svc, alice, id, "check")
		Consistently(func() []studiotest.ToolResult { return r.h.ResultsFor("wait_agents") }, "200ms").Should(BeEmpty())
		close(release)
		r.until("wait_agents to return", func() bool { return len(r.h.ResultsFor("wait_agents")) == 1 })
		Expect(r.h.ResultsFor("wait_agents")[0].Out).To(HavePrefix("All the sub-agents you waited for are done."))
	})

	It("stops the job on a Stop of the parent chat by the person", func() {
		release := block()
		on("research", studiotest.ToolStep{Block: release}, studiotest.ToolStep{Say: "child done: 7"})
		r := rig()
		id := r.hand()
		r.until("the worker to run", func() bool { return len(r.h.Sent(r.job(id).WorkerChat)) == 1 })
		Expect(r.svc.Stop(ctx, alice, id)).To(Succeed())
		j := r.job(id)
		Expect(j.State).To(Equal(handover.StateStopped))
		Expect(j.Reason).To(Equal("user"))
		waitFor("the worker to stop", func() bool { return turn(r.svc, alice, j.WorkerChat).Last == store.TurnStopped })
		r.pass()
		Expect(r.reports(id)).To(BeZero())
	})

	It("keeps the job when a turn of the parent chat fails", func() {
		release := block()
		on("research", studiotest.ToolStep{Block: release}, studiotest.ToolStep{Say: "child done: 7"})
		on("fail", studiotest.ToolStep{Err: errors.New("boom")})
		r := rig()
		id := r.hand()
		r.until("the worker to run", func() bool { return len(r.h.Sent(r.job(id).WorkerChat)) == 1 })
		sent(r.svc, alice, id, "fail")
		waitFor("the parent turn to fail", func() bool { return turn(r.svc, alice, id).Last == store.TurnFailed })
		worker := r.job(id).WorkerChat
		Consistently(func() bool { return turn(r.svc, alice, worker).Running }, "200ms").Should(BeTrue())
		close(release)
		r.until("the result", func() bool { return r.reports(id) == 1 })
	})

	It("stops the job when the parent chat is deleted", func() {
		release := block()
		on("research", studiotest.ToolStep{Block: release}, studiotest.ToolStep{Say: "child done: 7"})
		r := rig()
		id := r.hand()
		r.until("the worker to run", func() bool { return len(r.h.Sent(r.job(id).WorkerChat)) == 1 })
		Expect(r.svc.Delete(ctx, alice, id)).To(Succeed())
		j := r.job(id)
		Expect(j.State).To(Equal(handover.StateStopped))
		Expect(j.Reason).To(Equal("parent_deleted"))
	})

	It("writes nothing to the handover store for an incognito chat", func() {
		r := rig()
		id := r.chat(privacy.WithLevel(ctx, privacy.MemoryOff))
		sent(r.svc, alice, id, "go")
		idle(r.svc, alice, id)
		waitFor("the report of the sub-agent", func() bool {
			return slices.ContainsFunc(r.h.Sent(id), func(m string) bool { return strings.Contains(m, webDone) })
		})
		Expect(r.jobs(id)).To(BeEmpty())
		working, err := hs.Working(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(working).To(BeEmpty())
	})

	It("limits the background sub-agents of one chat to four, jobs and others together", func() {
		release := block()
		on("plain", studiotest.ToolStep{Block: release}, studiotest.ToolStep{Say: "x"})
		var spawns []studiotest.ToolStep
		for i := range 2 {
			spawns = append(spawns, spawnStep(fmt.Sprintf(`{"task":"%d plain","wait":false}`, i)))
		}
		for i := range 3 {
			spawns = append(spawns, spawnStep(fmt.Sprintf(`{"agent":"Researcher","task":"saved %d","wait":false}`, i)))
		}
		on("many", spawns...)
		on("after", spawnStep(`{"task":"5 plain","wait":false}`), studiotest.ToolStep{Say: "tried"})
		r := rig()
		id := r.chat(ctx)
		sent(r.svc, alice, id, "many")
		idle(r.svc, alice, id)
		res := r.h.ResultsFor("spawn_agent")
		Expect(res).To(HaveLen(5))
		for i := range 4 {
			Expect(res[i].Err).NotTo(HaveOccurred(), "spawn %d", i)
		}
		Expect(res[4].Err).To(MatchError(studio.ErrSubAgentLimit))
		Expect(r.jobs(id)).To(HaveLen(2))

		sent(r.svc, alice, id, "after")
		idle(r.svc, alice, id)
		res = r.h.ResultsFor("spawn_agent")
		Expect(res[5].Err).To(MatchError(studio.ErrSubAgentLimit), "jobs count against a plain sub-agent too")
	})

	It("refuses the same task twice while its job has not started", func() {
		on("go", spawnStep(spawn), spawnStep(spawn), studiotest.ToolStep{Say: "handed"})
		r := rig()
		id := r.hand()
		res := r.h.ResultsFor("spawn_agent")
		Expect(res).To(HaveLen(2))
		Expect(res[1].Err).To(HaveOccurred())
		Expect(r.jobs(id)).To(HaveLen(1))
	})

	It("gives the worker the tools of today's background sub-agent, and ask_person", func() {
		today := sh.rig(script, studio.TriggerOptions{})
		r := rig()
		old, err := today.svc.Create(ctx, alice, studio.CreateInput{Model: "m", AgentID: r.agent.ID})
		Expect(err).NotTo(HaveOccurred())
		sent(today.svc, alice, old.ID, "go")
		idle(today.svc, alice, old.ID)
		waitFor("the sub-agent of the service without handovers", func() bool {
			k := childrenOf(today.svc, alice, old.ID)
			return len(k) == 1 && len(today.h.ToolNames(k[0].ID)) > 0
		})
		before := today.h.ToolNames(childrenOf(today.svc, alice, old.ID)[0].ID)

		id := r.hand()
		r.until("the worker to run", func() bool { return len(r.h.Sent(r.job(id).WorkerChat)) == 1 })
		worker := r.job(id).WorkerChat
		idle(r.svc, alice, worker)
		Expect(before).NotTo(ContainElement("ask_person"))
		Expect(r.h.ToolNames(worker)).To(ConsistOf(append(slices.Clone(before), "ask_person")))
		_, held := r.svc.HeldGrantForTest(worker)
		Expect(held).To(BeFalse(), "a web worker holds no connector rights")
	})

	inbox := func(r *webRig) []string {
		list, err := r.inbox.List(ctx, alice, false, 0)
		Expect(err).NotTo(HaveOccurred())
		var out []string
		for _, n := range list {
			out = append(out, n.Link+" "+n.Body)
		}
		return out
	}

	It("gives the Inbox a result that cannot be sent to its chat for ten minutes", func() {
		var broken *failingTurns
		sh.deps = func(d *studio.Deps) {
			broken = &failingTurns{Store: d.Store}
			d.Store = broken
		}
		release := block()
		on("research", studiotest.ToolStep{Block: release}, studiotest.ToolStep{Say: "child done: 7"})
		r := rig()
		id := r.hand()
		r.until("the worker to run", func() bool { return len(r.h.Sent(r.job(id).WorkerChat)) == 1 })
		broken.fail(id)
		close(release)
		waitFor("the send to fail", func() bool {
			err := r.handoff.Pass(ctx)
			return err != nil && r.job(id).State == handover.StateDone
		})
		sh.clock.Advance(time.Minute)
		r.pass()
		Expect(inbox(r)).To(BeEmpty())
		sh.clock.Advance(10 * time.Minute)
		r.pass()
		j := r.job(id)
		Expect(j.Notices[0].Sent.IsZero()).To(BeFalse())
		Expect(inbox(r)).To(HaveLen(1))
		Expect(inbox(r)[0]).To(And(HavePrefix("/app/chats/"+id+" "), ContainSubstring("child done: 7")))
	})

	DescribeTable("says what happened when a wait is armed on a job that ended without a result",
		func(end func(r *webRig, parent, worker string), word string) {
			on("research", studiotest.ToolStep{Tool: "ask_person", Args: `{"question":"Which year?"}`}, studiotest.ToolStep{Say: "asked"})
			r := rig()
			host := loopHost(r)
			id := r.hand()
			r.until("the question", func() bool { return r.job(id).State == handover.StateWaitingAnswer })
			worker := r.job(id).WorkerChat
			idle(r.svc, alice, worker)
			end(r, id, worker)
			r.until("the job to end", func() bool { return r.job(id).State.Final() })
			out, err := host.StartWaitForTest(ctx, alice, id, `{"job":"`+worker+`","then":"report it"}`)
			said := out
			if err != nil {
				said = err.Error()
			}
			Expect(said).To(ContainSubstring(word))
			Expect(said).To(ContainSubstring("no result"))
			Expect(said).NotTo(ContainSubstring("arrived as a message"))
		},
		Entry("stopped", func(r *webRig, parent, worker string) {
			Expect(r.svc.StopSubAgent(ctx, alice, parent, worker)).To(Succeed())
		}, "stopped"),
		Entry("expired", func(*webRig, string, string) { sh.clock.Advance(25 * time.Hour) }, "expired"),
	)

	It("puts a question in the Inbox with a link to the parent chat", func() {
		on("research", studiotest.ToolStep{Tool: "ask_person", Args: `{"question":"Which year?"}`}, studiotest.ToolStep{Say: "asked"})
		r := rig()
		id := r.hand()
		events, cancel, err := r.svc.Events(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		defer cancel()
		r.until("the Inbox item and the wait", func() bool { return len(inbox(r)) == 1 && r.job(id).State == handover.StateWaitingAnswer })
		j := r.job(id)
		Expect(inbox(r)).To(Equal([]string{"/app/chats/" + id + " Researcher asks (#" + j.Requests[0].Code + "): Which year?"}))
		Eventually(events).Should(Receive(HaveField("Kind", session.KindHandover)))
		r.pass()
		Expect(inbox(r)).To(HaveLen(1))
		Expect(r.reports(id)).To(BeZero())

		on("Which year?\nThe person answered: <<<2026>>>", studiotest.ToolStep{Say: "child done: 7"})
		Expect(r.handoff.AnswerForTest(ctx, j.ID, j.Requests[0].Code, "2026", alice)).To(Succeed())
		r.until("the result", func() bool { return r.reports(id) == 1 })
	})

	It("keeps a held write as an approval, and goes on when the web UI decides it", func() {
		const write = "addon__office__write-doc"
		held := addontools.HeldProposal{ID: "op1", Digest: "digest-1", AddonID: "office", Tool: write, Title: "Write a doc", Hold: "always",
			ExpiresAt: sh.clock.Now().Add(48 * time.Hour), Facts: []contract.Fact{{Key: "title", Value: "Q3 plan"}}}
		sh.addons.tools[alice] = append(sh.addons.tools[alice], studio.AddonTool{
			Name: write, AddonID: "office", Tool: "write-doc", Description: "writes", Schema: []byte(`{"type":"object"}`), Permission: "tools.write"})
		sh.addons.held, sh.addons.heldTool = &held, write
		on("research", studiotest.ToolStep{Tool: write, Args: `{}`}, studiotest.ToolStep{Say: "waiting"})
		r := rig()
		id := r.hand()
		r.until("the Inbox item and the wait", func() bool { return len(inbox(r)) == 1 && r.job(id).State == handover.StateWaitingApproval })
		j := r.job(id)
		Expect(j.Requests).To(HaveLen(1))
		Expect(j.Requests[0].Kind).To(Equal("approval"))
		Expect(inbox(r)[0]).To(Equal("/app/chats/" + id + " Researcher waits (#" + j.Code + "): Write a doc. Confirm or cancel it in the web UI, on the Add-ons page."))

		on("The outcome: <<<The change was applied.>>>", studiotest.ToolStep{Say: "child done: 7"})
		sh.addons.mu.Lock()
		sh.addons.heldState = map[string]string{"op1": "applied"}
		sh.addons.mu.Unlock()
		r.until("the result", func() bool { return r.reports(id) == 1 })
	})
})
