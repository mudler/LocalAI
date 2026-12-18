package studio_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

const restartText = "The server restarted while you worked. Go on from where you stopped. If the last step did not finish, do it again."

// job reads the one job that the chat started.
func (r *handoverRig) job(parent string) handover.Job {
	list := r.jobs(parent)
	Expect(list).To(HaveLen(1), "spawn: %+v", r.spawned(parent))
	return list[0]
}

// drive makes passes until the job of the chat is over.
func (r *handoverRig) drive(parent string) handover.Job {
	waitFor("the job to end", func() bool {
		Expect(r.handoff.Pass(context.Background())).To(Succeed())
		return r.job(parent).State.Final()
	})
	return r.job(parent)
}

// words are the messages in the transcript of a chat.
func (r *handoverRig) words(chat string) []string {
	entries, err := r.sh.chats.Entries(context.Background(), chat, 0, 100)
	Expect(err).NotTo(HaveOccurred())
	var out []string
	for _, e := range entries {
		if e.Role == session.RoleUser {
			out = append(out, e.Text)
		}
	}
	return out
}

// frontend is another process on the stores of r.
func (r *handoverRig) frontend(script func(workspace.Actor, string) []studiotest.ToolStep) *handoverRig {
	c := newConnRig(r.sh, r.store, r.bot, script, func(context.Context) bool { return false })
	h, err := studio.NewHandovers(c.svc, studio.HandoverOptions{Store: r.hs, Bindings: r.store, Clock: r.sh.clock.Now, Tick: time.Hour})
	Expect(err).NotTo(HaveOccurred())
	c.svc.SetHandovers(h)
	DeferCleanup(h.Close)
	c.agent = r.agent
	return &handoverRig{connRig: c, hs: r.hs, handoff: h, binding: r.binding}
}

// chatWorkers answers the starts that a frontend sends.
type chatWorkers struct {
	mu    sync.Mutex
	got   []workerctl.ChatStartRequest
	reply workerctl.ChatStartReply
}

func (w *chatWorkers) StartChat(_ context.Context, req workerctl.ChatStartRequest) (*workerctl.ChatStartReply, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.got = append(w.got, req)
	reply := w.reply
	return &reply, nil
}

func (w *chatWorkers) starts() []workerctl.ChatStartRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.got)
}

var _ = Describe("handover jobs that the server drives", func() {
	const (
		task  = "research the thing"
		write = "addon__office__write-doc"
	)
	ctx := context.Background()

	var (
		sh    *shared
		st    connectors.Store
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
	block := func() studiotest.ToolStep {
		gate := make(chan struct{})
		DeferCleanup(func() { close(gate) })
		return studiotest.ToolStep{Block: gate}
	}

	BeforeEach(func() {
		sh, st = newShared(), connStore()
		var err error
		hs, err = handover.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		steps = map[string][]studiotest.ToolStep{}
		on("go", studiotest.ToolStep{Tool: "spawn_agent", Args: `{"agent":"Researcher","task":"` + task + `"}`}, studiotest.ToolStep{Say: "handed"})
		on(task, studiotest.ToolStep{Say: "found it"})
	})

	// start makes the job of an owner's message; no pass has run.
	start := func() (*handoverRig, string, handover.Job) {
		r := newHandoverRig(sh, st, hs, script)
		parent := r.message(11, "go")
		return r, parent, r.job(parent)
	}
	running := func(r *handoverRig, chat string) {
		waitFor("the turn of the worker", func() bool { return turn(r.svc, alice, chat).Running })
	}

	It("gives the worker the task once and ends the job with its answer", func() {
		r, parent, j := start()
		got := r.drive(parent)
		Expect(got.State).To(Equal(handover.StateDone))
		Expect(got.Result).To(Equal("found it"))
		Expect(got.Reason).To(BeEmpty())
		Expect(got.Input).To(BeEmpty())
		Expect(got.Ended).NotTo(BeZero())
		Expect(got.Notices).To(HaveLen(1))
		Expect(got.Notices[0].Kind).To(Equal("done"))
		Expect(r.words(j.WorkerChat)).To(Equal([]string{task}))
		Expect(r.handoff.Pass(ctx)).To(Succeed())
		Expect(r.job(parent)).To(Equal(got))
	})

	It("ends the job as failed when the turn of the worker fails", func() {
		on(task, studiotest.ToolStep{Err: errors.New("boom")})
		r, parent, _ := start()
		got := r.drive(parent)
		Expect(got.State).To(Equal(handover.StateFailed))
		Expect(got.Reason).To(Equal("error"))
		Expect(got.Notices).To(HaveLen(1))
		Expect(got.Notices[0].Kind).To(Equal("failed"))
	})

	DescribeTable("ends the job as stopped when the owner stops its worker",
		func(stop func(r *handoverRig, parent, worker string) error) {
			on(task, block())
			r, parent, j := start()
			Expect(r.handoff.Pass(ctx)).To(Succeed())
			running(r, j.WorkerChat)
			Expect(stop(r, parent, j.WorkerChat)).To(Succeed())
			idle(r.svc, alice, j.WorkerChat)
			got := r.drive(parent)
			Expect(got.State).To(Equal(handover.StateStopped))
			Expect(got.Reason).To(Equal("user"))
			Expect(got.Notices).To(HaveLen(1))
			Expect(got.Notices[0].Kind).To(Equal("stopped"))
		},
		Entry("with the stop of the sub-agent run", func(r *handoverRig, parent, worker string) error {
			return r.svc.StopSubAgent(ctx, alice, parent, worker)
		}),
		Entry("with the stop of its chat", func(r *handoverRig, _, worker string) error {
			return r.svc.Stop(ctx, alice, worker)
		}),
	)

	It("goes on in another process after a restart", func() {
		on(task, block())
		on(restartText, studiotest.ToolStep{Say: "found it after all"})
		a, parent, j := start()
		Expect(a.handoff.Pass(ctx)).To(Succeed())
		running(a, j.WorkerChat)
		b := a.frontend(script)
		Expect(a.svc.Close(ctx)).To(Succeed())
		Expect(a.handoff.Pass(ctx)).To(Succeed())
		Expect(b.job(parent).Resumes).To(BeZero(), "a process that closes drives nothing")

		got := b.drive(parent)
		Expect(got.State).To(Equal(handover.StateDone))
		Expect(got.Result).To(Equal("found it after all"))
		Expect(got.Resumes).To(Equal(1))
		Expect(b.words(j.WorkerChat)).To(Equal([]string{task, restartText}))
	})

	It("gives up at the fourth interruption", func() {
		on(task, block())
		on(restartText, block())
		r, parent, j := start()
		for range 4 {
			waitFor("a turn of the worker", func() bool {
				Expect(r.handoff.Pass(ctx)).To(Succeed())
				return turn(r.svc, alice, j.WorkerChat).Running
			})
			next := r.frontend(script)
			Expect(r.svc.Close(ctx)).To(Succeed())
			waitFor("the turn to be marked interrupted", func() bool {
				// Last stays interrupted while the next turn runs.
				in := turn(next.svc, alice, j.WorkerChat)
				return !in.Running && in.Last == store.TurnInterrupted
			})
			r = next
		}
		got := r.drive(parent)
		Expect(got.State).To(Equal(handover.StateFailed))
		Expect(got.Reason).To(Equal("interrupted"))
		Expect(got.Resumes).To(Equal(3))
		Expect(r.words(j.WorkerChat)).To(Equal([]string{task, restartText, restartText, restartText}))
	})

	It("starts the worker once when two processes drive the job", func() {
		a, parent, j := start()
		b := a.frontend(script)
		var wg sync.WaitGroup
		for _, h := range []*studio.Handovers{a.handoff, b.handoff, a.handoff, b.handoff} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer GinkgoRecover()
				for range 5 {
					Expect(h.Pass(ctx)).To(Succeed())
				}
			}()
		}
		wg.Wait()
		Expect(a.drive(parent).State).To(Equal(handover.StateDone))
		Expect(a.words(j.WorkerChat)).To(Equal([]string{task}))
	})

	It("starts no second turn for words that the worker already has", func() {
		on(task, block())
		a, _, j := start()
		b := a.frontend(script)
		res, err := a.svc.SendHandoverTurnForTest(ctx, alice, j.WorkerChat, task)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Started).To(BeTrue())
		// While the turn runs the words do not wait for the next one.
		res, err = b.svc.SendHandoverTurnForTest(ctx, alice, j.WorkerChat, task)
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(Equal(studio.SendResult{}))
		Expect(pendingTexts(a.svc, alice, j.WorkerChat)).To(BeEmpty())
		Expect(a.svc.Stop(ctx, alice, j.WorkerChat)).To(Succeed())
		idle(a.svc, alice, j.WorkerChat)
		// A process that read the job before the turn finds the words there.
		res, err = b.svc.SendHandoverTurnForTest(ctx, alice, j.WorkerChat, task)
		Expect(err).NotTo(HaveOccurred())
		Expect(res.Started).To(BeFalse())
		Expect(a.words(j.WorkerChat)).To(Equal([]string{task}))
		Expect(turn(a.svc, alice, j.WorkerChat).Last).To(Equal(store.TurnStopped))
	})

	agentID := func(name string) string {
		list, err := sh.agents.List(ctx, alice)
		Expect(err).NotTo(HaveOccurred())
		i := slices.IndexFunc(list, func(a agents.Agent) bool { return a.Name == name })
		Expect(i).To(BeNumerically(">=", 0))
		return list[i].ID
	}
	change := func(r *handoverRig, edit func(*connectors.Binding)) {
		b, err := st.GetBinding(ctx, r.binding.ID)
		Expect(err).NotTo(HaveOccurred())
		edit(&b)
		Expect(st.PutBinding(ctx, b)).To(Succeed())
	}

	DescribeTable("stops a job that may not go on",
		func(reason string, take func(r *handoverRig, j handover.Job)) {
			on(task, block())
			r, parent, j := start()
			Expect(r.handoff.Pass(ctx)).To(Succeed())
			running(r, j.WorkerChat)
			take(r, j)
			Expect(r.handoff.Pass(ctx)).To(Succeed())
			got := r.job(parent)
			Expect(got.State).To(Equal(handover.StateStopped))
			Expect(got.Reason).To(Equal(reason))
			Expect(got.Notices).To(HaveLen(1))
			waitFor("the turn of the worker to end", func() bool {
				info, err := sh.chats.Turn(ctx, alice, j.WorkerChat)
				return errors.Is(err, session.ErrNotFound) || !info.Running
			})
		},
		Entry("the connection is switched off", "binding", func(r *handoverRig, _ handover.Job) {
			change(r, func(b *connectors.Binding) { b.Enabled = false })
		}),
		Entry("the connection is deleted", "binding", func(r *handoverRig, _ handover.Job) {
			Expect(st.DeleteBinding(ctx, r.binding.ID)).To(Succeed())
		}),
		Entry("the agent that works is deleted", "agent_gone", func(*handoverRig, handover.Job) {
			Expect(sh.agents.Delete(ctx, alice, agentID("Researcher"))).To(Succeed())
		}),
		Entry("the agent of the bot is deleted", "agent_gone", func(*handoverRig, handover.Job) {
			Expect(sh.agents.Delete(ctx, alice, agentID("Support"))).To(Succeed())
		}),
		Entry("the sender is taken off the allowlist", "sender", func(r *handoverRig, _ handover.Job) {
			change(r, func(b *connectors.Binding) { b.Allow = []string{"22"} })
		}),
		Entry("the owner takes the mark \"this is me\" off the sender", "sender", func(r *handoverRig, _ handover.Job) {
			_, err := r.conns.SetPairedMe(ctx, alice, r.binding.ID, "11", false)
			Expect(err).NotTo(HaveOccurred())
		}),
		Entry("the pairing of the sender is removed", "sender", func(r *handoverRig, _ handover.Job) {
			change(r, func(b *connectors.Binding) { b.Paired = nil })
		}),
		Entry("the chat that started it is gone", "parent_deleted", func(_ *handoverRig, j handover.Job) {
			Expect(sh.chats.DeleteChat(ctx, alice, j.ParentChat)).To(Succeed())
		}),
		Entry("the chat of the worker is gone", "user", func(_ *handoverRig, j handover.Job) {
			Expect(sh.chats.DeleteChat(ctx, alice, j.WorkerChat)).To(Succeed())
		}),
	)

	Describe("the rights of a worker", func() {
		BeforeEach(func() {
			before := sh.deps
			sh.deps = func(d *studio.Deps) {
				if before != nil {
					before(d)
				}
				d.ClientTools = newFakeClientTools()
			}
			sh.addons.tools[alice] = append(sh.addons.tools[alice], studio.AddonTool{
				Name: write, AddonID: "office", Tool: "write-doc", Description: "writes",
				Schema: json.RawMessage(`{"type":"object"}`), Permission: "tools.write",
			})
		})
		// rig is a handover rig whose Researcher has an add-on with a write tool.
		rig := func(edit func(*connectors.Binding)) (*handoverRig, string, handover.Job) {
			r := newHandoverRig(sh, st, hs, script)
			ag, err := sh.agents.Get(ctx, alice, agentID("Researcher"))
			Expect(err).NotTo(HaveOccurred())
			ag.Addons = []string{"office"}
			_, err = r.svc.SaveAgent(ctx, alice, ag)
			Expect(err).NotTo(HaveOccurred())
			if edit != nil {
				change(r, edit)
			}
			parent := r.message(11, "go")
			return r, parent, r.job(parent)
		}
		noWrite := func(b *connectors.Binding) {
			b.Caps = slices.DeleteFunc(slices.Clone(b.Caps), func(c string) bool { return c == "tools.write" })
		}
		tools := func(r *handoverRig, parent, worker string) []string {
			Expect(r.drive(parent).State).To(Equal(handover.StateDone))
			return r.h.ToolNames(worker)
		}

		It("are those of the sender who started the job", func() {
			r, parent, j := rig(nil)
			Expect(tools(r, parent, j.WorkerChat)).To(ContainElement(write))
		})

		It("shrink with the connection", func() {
			r, parent, j := rig(nil)
			change(r, noWrite)
			Expect(tools(r, parent, j.WorkerChat)).NotTo(ContainElement(write))
		})

		DescribeTable("decide whether the worker has the LocalAI tools",
			func(edit func(*connectors.Binding), has bool) {
				r, parent, j := rig(nil)
				change(r, edit)
				names := tools(r, parent, j.WorkerChat)
				if has {
					Expect(names).To(ContainElement("generate_image"))
					return
				}
				Expect(names).NotTo(ContainElement("generate_image"))
			},
			Entry("the sender may still ask for changes", func(*connectors.Binding) {}, true),
			Entry("the owner took the tick away", func(b *connectors.Binding) {
				noWrite(b)
				b.WriteTickRemoved = true
			}, false),
		)

		It("do not grow with the connection or with a later turn of the parent chat", func() {
			var before []string
			r, parent, j := rig(func(b *connectors.Binding) {
				before = slices.Clone(b.Caps)
				noWrite(b)
			})
			Expect(before).To(ContainElement("tools.write"))
			change(r, func(b *connectors.Binding) { b.Caps = before })
			full, err := st.GetBinding(ctx, r.binding.ID)
			Expect(err).NotTo(HaveOccurred())
			// The first turn ends its grant, and the reply to its message clears
			// the chat once more when it is done: hold nothing before that.
			waitFor("the reply to the first message to end", func() bool {
				return !r.conns.RepliesActiveForTest() && len(r.svc.GrantCapsForTest(parent)) == 0
			})
			r.svc.HoldDirectSenderForTest(parent, full, "11", true, sh.clock.Now())
			held := r.svc.GrantCapsForTest(parent)
			Expect(held).To(ContainElement("tools.write"))
			Expect(tools(r, parent, j.WorkerChat)).NotTo(ContainElement(write))
			Expect(r.svc.GrantCapsForTest(parent)).To(Equal(held), "a job writes no grant of the parent")
		})

		Describe("during a turn that runs", func() {
			run := func(edit func(*connectors.Binding)) (*handoverRig, string, handover.Job) {
				on(task, block())
				r, parent, j := rig(edit)
				Expect(r.handoff.Pass(ctx)).To(Succeed())
				running(r, j.WorkerChat)
				Expect(r.handoff.Pass(ctx)).To(Succeed())
				return r, parent, j
			}

			It("are renewed after the grant ended, so a long turn keeps its tools", func() {
				r, _, j := run(nil)
				Expect(r.svc.GrantCapsForTest(j.WorkerChat)).To(ContainElement("tools.write"))
				r.svc.ExpireGrantForTest(j.WorkerChat)
				Expect(r.svc.GrantCapsForTest(j.WorkerChat)).To(BeEmpty())
				Expect(r.handoff.Pass(ctx)).To(Succeed())
				Expect(r.svc.GrantCapsForTest(j.WorkerChat)).To(ContainElement("tools.write"))
			})

			It("shrink when the connection is narrowed during the turn", func() {
				r, _, j := run(nil)
				change(r, noWrite)
				Expect(r.handoff.Pass(ctx)).To(Succeed())
				Expect(r.svc.GrantCapsForTest(j.WorkerChat)).NotTo(ContainElement("tools.write"))
			})

			It("end when the rights cannot be told", func() {
				r, parent, j := run(nil)
				_, err := hs.Update(ctx, r.job(parent).ID, func(cur *handover.Job) error {
					cur.Grant = []byte(`"not a grant"`)
					return nil
				})
				Expect(err).NotTo(HaveOccurred())
				Expect(r.handoff.Pass(ctx)).To(Succeed())
				Expect(r.svc.GrantCapsForTest(j.WorkerChat)).To(BeEmpty())
			})

			It("do not grow with a later sender of the parent chat", func() {
				r, parent, j := run(noWrite)
				full, err := st.GetBinding(ctx, r.binding.ID)
				Expect(err).NotTo(HaveOccurred())
				full.Caps = append(full.Caps, "tools.write")
				Expect(st.PutBinding(ctx, full)).To(Succeed())
				r.svc.HoldDirectSenderForTest(parent, full, "11", true, sh.clock.Now())
				Expect(r.handoff.Pass(ctx)).To(Succeed())
				Expect(r.svc.GrantCapsForTest(j.WorkerChat)).NotTo(ContainElement("tools.write"))
			})
		})

		It("hold in a turn that the worker starts itself, and end with the job", func() {
			on("wake", studiotest.ToolStep{Say: "awake"})
			r, parent, j := rig(nil)
			wake := func() []string {
				Expect(r.svc.WakeForTest(ctx, alice, j.WorkerChat, "wake")).To(Succeed())
				idle(r.svc, alice, j.WorkerChat)
				return r.h.ToolNames(j.WorkerChat)
			}
			Expect(wake()).To(ContainElement(write))
			Expect(r.svc.StopSubAgent(ctx, alice, parent, j.WorkerChat)).To(Succeed())
			Expect(wake()).NotTo(ContainElement(write))
		})
	})

	It("never lets a worker hand over", func() {
		gate := make(chan struct{})
		on(task, studiotest.ToolStep{Tool: "spawn_agent", Args: `{"agent":"Researcher","task":"again"}`}, studiotest.ToolStep{Block: gate}, studiotest.ToolStep{Say: "found it"})
		r, parent, j := start()
		Expect(r.handoff.Pass(ctx)).To(Succeed())
		running(r, j.WorkerChat)
		Expect(r.svc.MayHandOverForTest(ctx, alice, j.WorkerChat)).To(BeFalse())
		close(gate)
		Expect(r.drive(parent).State).To(Equal(handover.StateDone))
		Expect(r.h.ToolNames(j.WorkerChat)).NotTo(ContainElement("spawn_agent"))
		Expect(r.jobs(j.WorkerChat)).To(BeEmpty())
		Expect(r.kids(j.WorkerChat)).To(BeEmpty())
	})

	It("takes a handover start for the chat of a sub-agent", func() {
		r, _, j := start()
		req := workerctl.ChatStartRequest{Principal: alice, ChatID: j.WorkerChat, Text: task}
		Expect(r.svc.ServeStart(ctx, req).Error).To(Equal(studio.ErrSubAgentReadOnly.Error()))
		req.Handover = true
		reply := r.svc.ServeStart(ctx, req)
		Expect(reply.Error).To(BeEmpty())
		Expect(reply.Started).To(BeTrue())
		idle(r.svc, alice, j.WorkerChat)
		// A start that arrives again begins nothing.
		Expect(r.svc.ServeStart(ctx, req).Started).To(BeFalse())
		Expect(r.words(j.WorkerChat)).To(Equal([]string{task}))
	})

	Describe("with chat workers", func() {
		var workers *chatWorkers
		BeforeEach(func() {
			workers = &chatWorkers{reply: workerctl.ChatStartReply{Started: true}}
		})
		remote := func() (*handoverRig, string, handover.Job) {
			r, parent, j := start()
			sh.deps = func(d *studio.Deps) { d.Workers = workers }
			return r.frontend(script), parent, j
		}

		It("sends the start with the rights of the job and no sender", func() {
			b, _, j := remote()
			Expect(b.handoff.Pass(ctx)).To(Succeed())
			Expect(workers.starts()).To(HaveLen(1))
			req := workers.starts()[0]
			Expect(req.ChatID).To(Equal(j.WorkerChat))
			Expect(req.Text).To(Equal(task))
			Expect(req.Handover).To(BeTrue())
			Expect(req.Sender).To(BeNil())
			Expect(req.Grant).NotTo(BeNil())
			Expect(req.Grant.Senders).To(Equal([]string{"11"}))
		})

		It("waits for a worker with room", func() {
			workers.reply = workerctl.ChatStartReply{Error: "full", Full: true}
			b, parent, _ := remote()
			Expect(b.handoff.Pass(ctx)).To(Succeed())
			sh.clock.Advance(time.Hour)
			Expect(b.handoff.Pass(ctx)).To(Succeed())
			Expect(b.job(parent).State).To(Equal(handover.StateRunning))
		})

		It("gives up on a worker that cannot start for ten minutes", func() {
			workers.reply = workerctl.ChatStartReply{Error: "no folder"}
			b, parent, _ := remote()
			Expect(b.handoff.Pass(ctx)).To(MatchError(studio.ErrWorkerRefused))
			sh.clock.Advance(9 * time.Minute)
			Expect(b.handoff.Pass(ctx)).To(Succeed())
			Expect(b.job(parent).State).To(Equal(handover.StateRunning))
			sh.clock.Advance(2 * time.Minute)
			Expect(b.handoff.Pass(ctx)).To(Succeed())
			got := b.job(parent)
			Expect(got.State).To(Equal(handover.StateFailed))
			Expect(got.Reason).To(Equal("error"))
		})
	})

	It("forgets a finished job after 30 days, once its notices are sent", func() {
		r, parent, _ := start()
		done := r.drive(parent)
		// The pass that ended the job sent its notice. Put it back as a notice
		// that another pass is sending now: it is claimed and not marked.
		sh.clock.Advance(31 * 24 * time.Hour)
		_, err := hs.Update(ctx, done.ID, func(j *handover.Job) error {
			j.Notices[0].Sent = time.Time{}
			j.Notices[0].Claimed = sh.clock.Now()
			return nil
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(r.handoff.Pass(ctx)).To(Succeed())
		Expect(r.jobs(parent)).To(HaveLen(1), "a notice is not sent yet")
		_, err = hs.Update(ctx, done.ID, func(j *handover.Job) error {
			j.Notices[0].Sent = j.Ended
			return nil
		})
		Expect(err).NotTo(HaveOccurred())
		// Old jobs are forgotten once an hour.
		sh.clock.Advance(time.Hour)
		Expect(r.handoff.Pass(ctx)).To(Succeed())
		Expect(r.jobs(parent)).To(BeEmpty())
	})
})
