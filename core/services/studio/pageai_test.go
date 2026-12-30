// SPDX-License-Identifier: MIT
package studio_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// A page's message runs as a normal turn of a normal chat: what the page SDK
// adds is the line of callers, the time limit, the token budget and the abort.
var _ = Describe("RunPageConversation", func() {
	ctx := context.Background()
	var (
		svc     *studio.Service
		h       *studiotest.ToolHarness
		mu      sync.Mutex
		scripts map[string][]studiotest.ToolStep
	)
	script := func(text string, steps ...studiotest.ToolStep) {
		mu.Lock()
		defer mu.Unlock()
		scripts[text] = steps
	}
	BeforeEach(func() {
		scripts = map[string][]studiotest.ToolStep{}
		svc, h = newToolService(func(_ workspace.Actor, text string) []studiotest.ToolStep {
			mu.Lock()
			defer mu.Unlock()
			for k, steps := range scripts {
				if strings.Contains(text, k) {
					return steps
				}
			}
			return []studiotest.ToolStep{{Say: "ok"}}
		})
	})
	run := func(in studio.PageRun) ([]studio.PageRunEvent, studio.PageRunEnd, error) {
		var mu sync.Mutex
		var evs []studio.PageRunEvent
		end, err := svc.RunPageConversation(ctx, in, func(ev studio.PageRunEvent) {
			mu.Lock()
			evs = append(evs, ev)
			mu.Unlock()
		})
		return evs, end, err
	}
	page := func(text string) studio.PageRun {
		return studio.PageRun{User: alice, Viewer: alice, OriginID: "sdk/1/chat/", Title: "Page: Todo", Model: "m", Text: text}
	}
	pageChat := func() session.ChatRecord {
		GinkgoHelper()
		all, err := svc.ListChats(ctx, alice, 50)
		Expect(err).NotTo(HaveOccurred())
		for _, r := range all {
			if r.OriginID == "sdk/1/chat/" {
				return r
			}
		}
		Fail("no page chat")
		return session.ChatRecord{}
	}

	It("runs the turn in a normal chat with the tools of a chat the person opens", func() {
		script("find it", studiotest.ToolStep{Tool: "search", Args: `{}`}, studiotest.ToolStep{Say: "found it"})
		evs, end, err := run(page("find it"))
		Expect(err).NotTo(HaveOccurred())
		Expect(end.Failed).To(BeEmpty())
		Expect(evs).To(ContainElement(studio.PageRunEvent{Tool: "search"}), "the page hears the tool")
		Expect(evs).To(ContainElement(studio.PageRunEvent{Text: "found it"}))
		Expect(h.ResultsFor("search")).To(HaveLen(1))
		Expect(h.ResultsFor("search")[0].Err).NotTo(HaveOccurred(), "the tool ran")

		rec := pageChat()
		Expect(rec.Origin).To(BeEmpty(), "a normal chat of the person")
		Expect(rec.Kind).To(Equal(session.KindChat))
		pageTools := h.ToolNames(rec.ID)
		Expect(pageTools).To(ContainElement("search"))

		id := create(svc, alice)
		sent(svc, alice, id, "hello")
		idle(svc, alice, id)
		Expect(pageTools).To(ConsistOf(h.ToolNames(id)), "the same tools as a chat the person opens")

		_, _, err = run(page("again"))
		Expect(err).NotTo(HaveOccurred())
		Expect(pageChat().ID).To(Equal(rec.ID), "the page keeps its one chat")
	})

	It("stops the turn at its time limit", func() {
		script("slow", studiotest.ToolStep{Block: make(chan struct{})})
		in := page("slow")
		in.Limit = 100 * time.Millisecond
		_, _, err := run(in)
		Expect(err).To(MatchError(studio.ErrPageRunTimeout))
		until("the turn to stop", func() bool { return !turn(svc, alice, pageChat().ID).Running })
	})

	It("stops the turn when the page aborts, and refuses a second call of the same viewer meanwhile", func() {
		script("wait", studiotest.ToolStep{Say: "started"}, studiotest.ToolStep{Block: make(chan struct{})})
		cctx, cancel := context.WithCancel(ctx)
		defer cancel()
		started := make(chan struct{})
		var once sync.Once
		type result struct {
			end studio.PageRunEnd
			err error
		}
		done := make(chan result, 1)
		go func() {
			defer GinkgoRecover()
			end, err := svc.RunPageConversation(cctx, page("wait"), func(ev studio.PageRunEvent) {
				if ev.Text == "started" {
					once.Do(func() { close(started) })
				}
			})
			done <- result{end, err}
		}()
		Eventually(started, 10*time.Second).Should(BeClosed())

		_, _, err := run(page("again"))
		Expect(errors.Is(err, studio.ErrPageRunBusy)).To(BeTrue(), "one call of a viewer at a time: %v", err)

		cancel()
		var r result
		Eventually(done, 10*time.Second).Should(Receive(&r))
		Expect(r.err).NotTo(HaveOccurred())
		Expect(r.end.Aborted).To(BeTrue())
		Expect(r.end.Tokens).To(BeNumerically(">", 0), "an abort charges an estimate")
		until("the turn to stop", func() bool { return !turn(svc, alice, pageChat().ID).Running })
	})

	It("refuses an incognito call and makes no chat", func() {
		_, err := svc.RunPageConversation(privacy.WithLevel(ctx, privacy.ZeroRetention), page("secret"), func(studio.PageRunEvent) {})
		Expect(err).To(MatchError(studio.ErrIncognito))
		all, err := svc.ListChats(ctx, alice, 50)
		Expect(err).NotTo(HaveOccurred())
		Expect(all).To(BeEmpty())
	})
})
