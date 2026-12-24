package studio_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/acts"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type actResult struct {
	out string
	err error
}

var _ = Describe("the approve cards of an action", func() {
	ctx := context.Background()
	const bob = "bob"
	var (
		svc     *studio.Service
		st      store.Store
		ag      agents.Agent
		agents0 agents.Store
		id      string
		ran     atomic.Int32
	)
	spend := builtins.ActTool{Name: "mcp_search", Class: builtins.ClassSpend}
	run := func(context.Context, json.RawMessage) (string, error) { ran.Add(1); return "ran", nil }
	call := func(req builtins.ActTool, args string) <-chan actResult {
		out := make(chan actResult, 1)
		gated := svc.GateAttendedActForTest(ctx, alice, id, req, run)
		go func() {
			defer GinkgoRecover()
			o, err := gated(ctx, json.RawMessage(args))
			out <- actResult{o, err}
		}()
		return out
	}
	acts0 := func() acts.ChatState {
		rec, err := st.GetChat(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		return rec.Acts
	}
	pending := func() acts.Request {
		var r acts.Request
		Eventually(func() bool {
			p := acts0().Pending()
			if len(p) == 0 {
				return false
			}
			r = p[0]
			return true
		}, 5*time.Second, 10*time.Millisecond).Should(BeTrue(), "a request")
		return r
	}
	newSvc := func(wait time.Duration) {
		var err error
		st, err = store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		agents0, err = agents.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		svc = newServiceOn(st, studiotest.NewGateHarness(), func(d *studio.Deps) {
			d.Agents = agents0
			d.AttendedActCards = true
			d.ActCardWait = wait
		})
		ag, err = svc.SaveAgent(ctx, alice, agents.Agent{Name: "Worker", Model: "m"})
		Expect(err).NotTo(HaveOccurred())
		rec, err := svc.Create(ctx, alice, studio.CreateInput{Model: "m", AgentID: ag.ID})
		Expect(err).NotTo(HaveOccurred())
		id = rec.ID
		ran.Store(0)
	}

	Describe("with a person at the chat", func() {
		BeforeEach(func() { newSvc(5 * time.Second) })

		It("asks, publishes the card, keeps only a redacted summary, and goes on after once", func() {
			events, cancel, err := svc.Events(ctx, alice, id)
			Expect(err).NotTo(HaveOccurred())
			defer cancel()
			secret := strings.Repeat("S", 500)
			res := call(spend, `{"query":"`+secret+`","path":"/a.txt"}`)
			r := pending()
			Expect(r.Tool).To(Equal("mcp_search"))
			Expect(r.Missing).To(Equal([]string{"act.spend"}))
			Expect(r.ArgsHash).NotTo(BeEmpty())
			Expect(r.Owner).To(Equal(alice))
			Expect(r.ChatID).To(Equal(id))
			Expect(r.Summary).To(ContainSubstring(`path="/a.txt"`))
			Expect(r.Summary).To(ContainSubstring("query=<500 chars>"))
			Expect(r.Summary).NotTo(ContainSubstring("SSS"))
			Expect(r.Text).To(ContainSubstring("mcp_search"))
			Eventually(events, 5*time.Second).Should(Receive(WithTransform(func(e session.Event) session.EventKind { return e.Kind }, Equal(session.KindActConsent))))

			Expect(svc.ActDecide(ctx, alice, id, r.ID, studio.ActOnce)).To(Succeed())
			Eventually(res, 5*time.Second).Should(Receive(Equal(actResult{out: "ran"})))
			Expect(acts0().Once).To(BeEmpty(), "the waiting call used the grant up")
			Expect(ran.Load()).To(Equal(int32(1)))
		})

		It("ties a once answer to the arguments and uses it once, even when it comes late", func() {
			newSvc(250 * time.Millisecond)
			first := <-call(spend, `{"q":"a"}`)
			Expect(first.out).To(ContainSubstring("I asked the owner"))
			Expect(ran.Load()).To(BeZero())
			r := pending0(acts0(), "mcp_search")
			Expect(svc.ActDecide(ctx, alice, id, r.ID, studio.ActOnce)).To(Succeed(), "a late answer still counts")
			Expect(acts0().Once).To(HaveLen(1))

			other := <-call(spend, `{"q":"b"}`)
			Expect(other.out).To(ContainSubstring("I asked the owner"), "other arguments need their own answer")
			Expect(ran.Load()).To(BeZero())
			Expect(acts0().Once).To(HaveLen(1), "the grant was not used by other arguments")

			same := <-call(spend, "{ \"q\" : \"a\" }")
			Expect(same.out).To(Equal("ran"), "the same arguments, spaced differently")
			Expect(acts0().Once).To(BeEmpty())
			again := <-call(spend, `{"q":"a"}`)
			Expect(again.out).To(ContainSubstring("I asked the owner"))
			Expect(ran.Load()).To(Equal(int32(1)))
		})

		It("lets only one of many concurrent calls take a one-use grant", func() {
			newSvc(400 * time.Millisecond)
			<-call(spend, `{"q":"x"}`)
			r := pending0(acts0(), "mcp_search")
			Expect(svc.ActDecide(ctx, alice, id, r.ID, studio.ActOnce)).To(Succeed())
			var wg sync.WaitGroup
			for range 8 {
				wg.Add(1)
				go func() {
					defer GinkgoRecover()
					defer wg.Done()
					_, _ = svc.GateAttendedActForTest(ctx, alice, id, spend, run)(ctx, json.RawMessage(`{"q":"x"}`))
				}()
			}
			wg.Wait()
			Expect(ran.Load()).To(Equal(int32(1)))
		})

		It("gives run grants to the chat only, never to the agent", func() {
			res := call(spend, `{"q":"1"}`)
			r := pending()
			Expect(svc.ActDecide(ctx, alice, id, r.ID, studio.ActRun)).To(Succeed())
			Eventually(res, 5*time.Second).Should(Receive(Equal(actResult{out: "ran"})))
			Expect(acts0().Run).To(Equal([]string{"act.spend"}))
			Expect((<-call(spend, `{"q":"2"}`)).out).To(Equal("ran"), "other arguments run too")
			stored, err := agents0.Get(ctx, alice, ag.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(stored.Builtins).NotTo(ContainElement("act.spend"))
		})

		It("saves a permanent answer on the agent and audits it", func() {
			res := call(spend, `{"q":"1"}`)
			r := pending()
			Expect(svc.ActDecide(ctx, alice, id, r.ID, studio.ActPermanent)).To(Succeed())
			Eventually(res, 5*time.Second).Should(Receive(Equal(actResult{out: "ran"})))
			stored, err := agents0.Get(ctx, alice, ag.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(stored.Builtins).To(ContainElement("act.spend"))
			got, _ := acts0().Request(r.ID)
			Expect(got.State).To(Equal(acts.StatePermanent))
			Expect(got.AnsweredBy).To(Equal(alice))
			Expect((<-call(spend, `{"q":"2"}`)).out).To(Equal("ran"))
		})

		It("tells the model no after a deny, and answers the same click twice", func() {
			res := call(spend, `{"q":"1"}`)
			r := pending()
			Expect(svc.ActDecide(ctx, alice, id, r.ID, studio.ActDeny)).To(Succeed())
			Eventually(res, 5*time.Second).Should(Receive(WithTransform(func(a actResult) string { return a.out }, ContainSubstring("said no"))))
			Expect(svc.ActDecide(ctx, alice, id, r.ID, studio.ActDeny)).To(Succeed(), "the same answer again changes nothing")
			Expect(svc.ActDecide(ctx, alice, id, r.ID, studio.ActOnce)).To(MatchError(studio.ErrActAnswered))
			Expect(acts0().Once).To(BeEmpty())
			Expect(ran.Load()).To(BeZero())
		})

		It("is the owner's alone and checks the answer", func() {
			res := call(spend, `{"q":"1"}`)
			r := pending()
			Expect(svc.ActDecide(ctx, bob, id, r.ID, studio.ActOnce)).To(MatchError(session.ErrNotFound))
			Expect(svc.ActDecide(ctx, alice, id, r.ID, "maybe")).To(MatchError(studio.ErrActBadDecision))
			Expect(svc.ActDecide(ctx, alice, id, "nope", studio.ActOnce)).To(MatchError(studio.ErrActNoRequest))
			Expect(svc.ActDecide(ctx, alice, id, r.ID, studio.ActDeny)).To(Succeed())
			<-res
		})

		It("does not ask when the ceiling would not give the permission", func() {
			unknown := builtins.ActTool{Name: "mystery", Class: "act.other"}
			out := <-call(unknown, `{}`)
			Expect(out.out).To(ContainSubstring("I did not run mystery"))
			Expect(out.out).NotTo(ContainSubstring("I asked the owner"))
			Expect(acts0().Requests).To(BeEmpty(), "no card for what nobody can grant")
		})

		It("does not use a stored grant that the ceiling no longer admits", func() {
			unknown := builtins.ActTool{Name: "mystery", Class: "act.other"}
			hash := acts.Hash(json.RawMessage(`{}`))
			Expect(st.UpdateActs(ctx, alice, id, func(s *acts.ChatState) error {
				s.AddGrant(acts.Grant{RequestID: "g", Tool: "mystery", ArgsHash: hash, Missing: []string{"act.unclassified"}, ExpiresAt: time.Now().Add(time.Minute)}, time.Now())
				return nil
			})).To(Succeed())
			out := <-call(unknown, `{}`)
			Expect(out.out).To(ContainSubstring("I did not run mystery"))
			Expect(ran.Load()).To(BeZero())
		})

		It("keeps at most MaxPending requests waiting", func() {
			for i := range acts.MaxPending + 1 {
				call(spend, `{"q":"`+string(rune('a'+i))+`"}`)
			}
			Eventually(func() int { return len(acts0().Pending()) }, 5*time.Second).Should(Equal(acts.MaxPending))
			Consistently(func() int { return len(acts0().Pending()) }, 300*time.Millisecond).Should(Equal(acts.MaxPending))
		})

		It("expires a request when the turn ends, and still takes a late answer", func() {
			res := call(spend, `{"q":"1"}`)
			r := pending()
			svc.SettleActCardsForTest(ctx, alice, id)
			got, _ := acts0().Request(r.ID)
			Expect(got.State).To(Equal(acts.StateExpired))
			Eventually(res, 5*time.Second).Should(Receive(WithTransform(func(a actResult) string { return a.out }, ContainSubstring("I asked the owner"))))
			Expect(svc.ActDecide(ctx, alice, id, r.ID, studio.ActOnce)).To(Succeed())
			Expect(acts0().Once).To(HaveLen(1))
		})
	})

	Describe("with nobody at the run", func() {
		BeforeEach(func() { newSvc(5 * time.Second) })

		It("ends as before without waiting, and keeps the request pending for the host", func() {
			t0 := time.Now()
			out, err := svc.GateUnattendedActForTest(ctx, alice, id, spend, run)(ctx, json.RawMessage(`{"q":"1"}`))
			Expect(err).NotTo(HaveOccurred())
			Expect(time.Since(t0)).To(BeNumerically("<", 2*time.Second))
			Expect(out).To(ContainSubstring("nobody is here to approve it"))
			Expect(ran.Load()).To(BeZero())
			p := acts0().Pending()
			Expect(p).To(HaveLen(1))
			Expect(p[0].Origin).To(Equal(session.OriginTrigger))
			svc.SettleActCardsForTest(ctx, alice, id)
			Expect(acts0().Pending()).To(HaveLen(1), "a run nobody watched keeps its request")
			Expect(svc.ActDecide(ctx, alice, id, p[0].ID, studio.ActOnce)).To(MatchError(studio.ErrActNotAttended))
		})
	})
})

var _ = Describe("the action requests of a run that ended", func() {
	ctx := context.Background()
	var (
		svc     *studio.Service
		st      store.Store
		ns      notify.Store
		agents0 agents.Store
		ag      agents.Agent
		ran     atomic.Int32
		starts  []string
		mu      sync.Mutex
	)
	spend := builtins.ActTool{Name: "mcp_search", Class: builtins.ClassSpend}
	run := func(context.Context, json.RawMessage) (string, error) { ran.Add(1); return "ran", nil }
	const chat, bob = "run1", "bob"
	stored := func() acts.ChatState {
		rec, err := st.GetChat(ctx, alice, chat)
		Expect(err).NotTo(HaveOccurred())
		return rec.Acts
	}
	refuse := func(args string) string {
		out, err := svc.GateUnattendedActForTest(ctx, alice, chat, spend, run)(ctx, json.RawMessage(args))
		Expect(err).NotTo(HaveOccurred())
		return out
	}
	rows := func() []notify.Notification {
		l, err := ns.List(ctx, alice, false, 0)
		Expect(err).NotTo(HaveOccurred())
		return l
	}
	BeforeEach(func() {
		var err error
		st, err = store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		agents0, err = agents.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		ns, err = notify.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		svc = newServiceOn(st, studiotest.NewGateHarness(), func(d *studio.Deps) {
			d.Agents = agents0
			d.Notify = notify.NewService(notify.Options{Store: ns})
		})
		ag, err = svc.SaveAgent(ctx, alice, agents.Agent{Name: "Worker", Model: "m"})
		Expect(err).NotTo(HaveOccurred())
		now := time.Now()
		Expect(st.CreateChat(ctx, session.ChatRecord{ID: chat, Principal: alice, Model: "m", AgentID: ag.ID, Created: now, Updated: now,
			Origin: session.OriginJob, OriginID: "task1"})).To(Succeed())
		ran.Store(0)
		mu.Lock()
		starts = nil
		mu.Unlock()
		svc.SetProposeRunForTest(func(key string) error {
			mu.Lock()
			defer mu.Unlock()
			if !slices.Contains(starts, key) { // the claim of the real path: once for a key
				starts = append(starts, key)
			}
			return nil
		})
	})

	It("keeps the refusal as one pending request, tells the inbox once, and batches the next calls", func() {
		Expect(refuse(`{"q":"1"}`)).To(ContainSubstring("nobody is here to approve it"))
		Expect(refuse(`{"q":"2"}`)).To(ContainSubstring("nobody is here to approve it"))
		Expect(ran.Load()).To(BeZero())
		p := stored().Pending()
		Expect(p).To(HaveLen(1), "the same tool and grant is one request for the run")
		Expect(p[0].Summary).NotTo(BeEmpty())
		Expect(p[0].OriginID).To(Equal("task1"))
		got := rows()
		Expect(got).To(HaveLen(1), "one inbox row for the run, not one for each call")
		Expect(got[0].Link).To(Equal(notify.ChatLink(chat)))
		Expect(got[0].Body).To(ContainSubstring("mcp_search"))
		Expect(got[0].Body).NotTo(ContainSubstring("q="))
	})

	It("lists the request after the run ended, and the inbox row goes when it is denied", func() {
		refuse(`{"q":"1"}`)
		svc.SettleActCardsForTest(ctx, alice, chat)
		list, err := svc.ActRequests(ctx, alice, chat)
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(1))
		Expect(list[0].State).To(Equal(acts.StatePending))
		Expect(svc.ActDecide(ctx, alice, chat, list[0].ID, studio.ActDeny)).To(Succeed())
		Expect(rows()).To(BeEmpty())
	})

	It("proposes the run again once after the permission was made permanent", func() {
		refuse(`{"q":"1"}`)
		r := stored().Pending()[0]
		Expect(svc.ActRepropose(ctx, alice, chat, r.ID)).To(MatchError(studio.ErrActNotProposable), "not before the answer")
		Expect(svc.ActDecide(ctx, alice, chat, r.ID, studio.ActPermanent)).To(Succeed())
		Expect(rows()).To(HaveLen(1), "a permanent request not proposed again still waits")
		Expect(svc.ActRepropose(ctx, alice, chat, r.ID)).To(Succeed())
		Expect(svc.ActRepropose(ctx, alice, chat, r.ID)).To(Succeed(), "asking again is the same answer")
		var wg sync.WaitGroup
		for range 5 {
			wg.Add(1)
			go func() { defer GinkgoRecover(); defer wg.Done(); _ = svc.ActRepropose(ctx, alice, chat, r.ID) }()
		}
		wg.Wait()
		mu.Lock()
		Expect(starts).To(Equal([]string{r.ProposalKey()}), "the call is claimed once for its key")
		mu.Unlock()
		got, _ := stored().Request(r.ID)
		Expect(got.ReproposedAt).NotTo(BeZero())
		Expect(rows()).To(BeEmpty(), "the inbox row goes with the proposal")
		Expect(ran.Load()).To(BeZero(), "the host runs nothing itself")
		Expect(svc.ActRepropose(ctx, bob, chat, r.ID)).To(MatchError(session.ErrNotFound))
	})

	It("refuses to propose again when the ceiling went down after the answer", func() {
		refuse(`{"q":"1"}`)
		r := stored().Pending()[0]
		Expect(svc.ActDecide(ctx, alice, chat, r.ID, studio.ActPermanent)).To(Succeed())
		cur, err := agents0.Get(ctx, alice, ag.ID)
		Expect(err).NotTo(HaveOccurred())
		cur.Builtins = slices.DeleteFunc(slices.Clone(cur.Builtins), func(n string) bool { return n == "act.spend" })
		_, err = svc.SaveAgent(ctx, alice, cur)
		Expect(err).NotTo(HaveOccurred())
		Expect(svc.ActRepropose(ctx, alice, chat, r.ID)).To(MatchError(studio.ErrActAboveCeiling))
		Expect(svc.ActRepropose(ctx, alice, chat, r.ID)).To(MatchError(studio.ErrActAboveCeiling), "refused for good")
		got, _ := stored().Request(r.ID)
		Expect(got.State).To(Equal(acts.StateRefused))
		mu.Lock()
		Expect(starts).To(BeEmpty())
		mu.Unlock()
	})

	It("says so when this kind of run cannot start again, and keeps the request", func() {
		svc.ClearProposeRunForTest() // a job cannot be started again from the request
		refuse(`{"q":"1"}`)
		r := stored().Pending()[0]
		Expect(svc.ActDecide(ctx, alice, chat, r.ID, studio.ActPermanent)).To(Succeed())
		Expect(svc.ActRepropose(ctx, alice, chat, r.ID)).To(MatchError(studio.ErrActNoRepropose))
		got, _ := stored().Request(r.ID)
		Expect(got.ReproposedAt).To(BeZero(), "a failed proposal is not recorded")
		Expect(got.State).To(Equal(acts.StatePermanent))
	})
})

func pending0(s acts.ChatState, tool string) acts.Request {
	for _, r := range s.Requests {
		if r.Tool == tool {
			return r
		}
	}
	Fail("no request for " + tool)
	return acts.Request{}
}
