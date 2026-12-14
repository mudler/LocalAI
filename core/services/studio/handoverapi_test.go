package studio_test

import (
	"context"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	addontools "github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/handover"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var _ = Describe("answering and approving a job from the web", func() {
	const spawn = `{"agent":"Researcher","task":"research","wait":false}`
	ctx := context.Background()
	person := contract.Actor{UserID: alice, CredentialID: "session:s1", Mode: "named-user"}
	atPage := studio.WithPersonConfirm(ctx, person)

	var (
		sh *shared
		hs handover.Store
	)
	script := func(_ workspace.Actor, text string) []studiotest.ToolStep {
		if text == "go" {
			return []studiotest.ToolStep{{Tool: "spawn_agent", Args: spawn}, {Say: "handed"}}
		}
		return []studiotest.ToolStep{{Say: "ok"}}
	}

	BeforeEach(func() {
		sh = newShared()
		var err error
		hs, err = handover.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		sh.addons.held = &addontools.HeldProposal{ID: "op1", Digest: "digest-1", AddonID: "office", Tool: "addon__office__write-doc",
			Title: "Write a doc", Hold: "always", ExpiresAt: sh.clock.Now().Add(48 * time.Hour), Resource: "acme/docs", Connection: "Team notes",
			Facts: []contract.Fact{{Key: "title", Value: "Q3 plan"}}}
	})

	// job is a web chat with one job, and the job.
	job := func() (*webRig, string, handover.Job) {
		r := newWebRig(sh, hs, script)
		parent := r.hand()
		return r, parent, r.job(parent)
	}
	ask := func(r *webRig, parent string) string {
		_, err := r.handoff.AskForTest(ctx, r.job(parent).ID, "only 2025?")
		Expect(err).NotTo(HaveOccurred())
		return r.job(parent).Requests[0].Code
	}
	hold := func(r *webRig, parent string) string {
		_, err := r.handoff.HoldForTest(ctx, r.job(parent).ID, *sh.addons.held)
		Expect(err).NotTo(HaveOccurred())
		return r.job(parent).Requests[0].Code
	}
	confirmed := func() []string {
		sh.addons.mu.Lock()
		defer sh.addons.mu.Unlock()
		return append([]string(nil), sh.addons.confirmed...)
	}

	It("lists the job with the run", func() {
		r, parent, j := job()
		code := ask(r, parent)
		runs, err := r.svc.SubAgents(ctx, alice, parent)
		Expect(err).NotTo(HaveOccurred())
		Expect(runs).To(HaveLen(1))
		Expect(runs[0].Handover).NotTo(BeNil())
		Expect(runs[0].Handover.Code).To(Equal(j.Code))
		Expect(runs[0].Handover.Requests).To(HaveLen(1))
		Expect(runs[0].Handover.Requests[0].Code).To(Equal(code))
	})

	It("keeps the connection that a change runs on", func() {
		r, parent, _ := job()
		hold(r, parent)
		Expect(r.job(parent).Requests[0].Connection).To(Equal("Team notes"))
	})

	It("answers a question once", func() {
		r, parent, j := job()
		code := ask(r, parent)
		Expect(r.svc.AnswerSubAgent(ctx, alice, parent, j.WorkerChat, code, "yes")).To(Succeed())
		got := r.job(parent).Requests[0]
		Expect(got.Status).To(Equal(handover.RequestAnswered))
		Expect(got.Answer).To(Equal("yes"))
		Expect(got.By).To(Equal(alice))
		Expect(r.svc.AnswerSubAgent(ctx, alice, parent, j.WorkerChat, code, "no")).To(MatchError(studio.ErrRequestClosed))
		Expect(r.svc.AnswerSubAgent(ctx, alice, parent, j.WorkerChat, "ZZZZ", "no")).To(MatchError(studio.ErrRequestClosed))
	})

	It("refuses an empty answer", func() {
		r, parent, j := job()
		code := ask(r, parent)
		Expect(r.svc.AnswerSubAgent(ctx, alice, parent, j.WorkerChat, code, "  ")).To(MatchError(session.ErrInvalid))
	})

	It("finds nothing for another user, another chat or a child without a job", func() {
		r, parent, j := job()
		code := hold(r, parent)
		other := r.chat(ctx)
		for _, call := range []func(user, parent, child string) error{
			func(u, p, c string) error { return r.svc.AnswerSubAgent(ctx, u, p, c, code, "x") },
			func(u, p, c string) error {
				return r.svc.ApproveSubAgent(studio.WithPersonConfirm(ctx, person), u, p, c, code, true)
			},
		} {
			Expect(call(bob, parent, j.WorkerChat)).To(MatchError(session.ErrNotFound))
			Expect(call(alice, other, j.WorkerChat)).To(MatchError(session.ErrNotFound))
			Expect(call(alice, parent, parent)).To(MatchError(session.ErrNotFound))
		}
		Expect(confirmed()).To(BeEmpty())
	})

	It("approves a held write once, as the person at the page", func() {
		r, parent, j := job()
		code := hold(r, parent)
		var wg sync.WaitGroup
		errs := make([]error, 3)
		for i := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer GinkgoRecover()
				errs[i] = r.svc.ApproveSubAgent(atPage, alice, parent, j.WorkerChat, code, true)
			}()
		}
		wg.Wait()
		Expect(confirmed()).To(Equal([]string{"op1"}))
		ok := 0
		for _, err := range errs {
			if err == nil {
				ok++
				continue
			}
			Expect(err).To(MatchError(studio.ErrRequestClosed))
		}
		Expect(ok).To(Equal(1))
		sh.addons.mu.Lock()
		Expect(sh.addons.confirmedBy).To(Equal(person))
		Expect(sh.addons.confirmedAs.ChatID).To(Equal(j.WorkerChat))
		sh.addons.mu.Unlock()
		Expect(r.job(parent).Requests[0].Status).To(Equal(handover.RequestAnswered))
	})

	It("approves nothing without a person at the page", func() {
		r, parent, j := job()
		code := hold(r, parent)
		Expect(r.svc.ApproveSubAgent(ctx, alice, parent, j.WorkerChat, code, true)).To(MatchError(studio.ErrNotAtPage))
		Expect(confirmed()).To(BeEmpty())
	})

	It("denies a held write", func() {
		r, parent, j := job()
		code := hold(r, parent)
		Expect(r.svc.ApproveSubAgent(atPage, alice, parent, j.WorkerChat, code, false)).To(Succeed())
		Expect(confirmed()).To(BeEmpty())
		sh.addons.mu.Lock()
		defer sh.addons.mu.Unlock()
		Expect(sh.addons.cancelled).To(Equal([]string{"op1"}))
	})

	It("approves no question, and nothing that is closed", func() {
		r, parent, j := job()
		code := ask(r, parent)
		Expect(r.svc.ApproveSubAgent(atPage, alice, parent, j.WorkerChat, code, true)).To(MatchError(studio.ErrRequestClosed))
		Expect(confirmed()).To(BeEmpty())
	})

	It("says so when the change was not applied", func() {
		r, parent, j := job()
		code := hold(r, parent)
		sh.addons.mu.Lock()
		sh.addons.heldRefused = true
		sh.addons.mu.Unlock()
		err := r.svc.ApproveSubAgent(atPage, alice, parent, j.WorkerChat, code, true)
		Expect(err).To(MatchError(studio.ErrApprovalFailed))
		Expect(err.Error()).To(ContainSubstring("not applied"))
	})

	It("says to try again when the add-on cannot be read, and keeps the request open", func() {
		r, parent, j := job()
		code := hold(r, parent)
		sh.addons.mu.Lock()
		sh.addons.heldStateErr = context.DeadlineExceeded
		sh.addons.mu.Unlock()
		Expect(r.svc.ApproveSubAgent(atPage, alice, parent, j.WorkerChat, code, true)).To(MatchError(studio.ErrApprovalRetry))
		Expect(r.job(parent).Requests[0].Status).To(Equal(handover.RequestOpen))
	})
})
