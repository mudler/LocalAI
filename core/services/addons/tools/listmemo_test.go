// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/core/services/buildtrace"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// countingBackend counts the requests for the apps list, which on a frontend
// each cross the cluster.
type countingBackend struct {
	*actFake
	lists atomic.Int64
	delay time.Duration
	err   atomic.Value
}

func (b *countingBackend) Apps(ctx context.Context, a contract.Actor) (apps.List, error) {
	b.lists.Add(1)
	time.Sleep(b.delay)
	if err, _ := b.err.Load().(error); err != nil {
		return apps.List{}, err
	}
	return b.actFake.Apps(ctx, a)
}

var _ = Describe("The apps list of one build of tools", func() {
	ctx := context.Background()
	var (
		b *countingBackend
		a *tools.ToolAdapter
	)
	BeforeEach(func() {
		b = &countingBackend{actFake: &actFake{fake: &fake{list: apps.List{Apps: []apps.App{scopedNotesApp(false)}}}, result: contract.Result{Payload: json.RawMessage(`{"ok":true}`)}}}
		a = tools.NewChatToolAdapter(b)
	})
	listAll := func(ctx context.Context) {
		GinkgoHelper()
		_, err := a.Discover(ctx, member)
		Expect(err).NotTo(HaveOccurred())
		_, err = a.Listings(ctx, member)
		Expect(err).NotTo(HaveOccurred())
		_, err = a.Skills(ctx, member)
		Expect(err).NotTo(HaveOccurred())
		_, err = a.Providers(ctx, member)
		Expect(err).NotTo(HaveOccurred())
		_, err = a.ContextFiles(ctx, member)
		Expect(err).NotTo(HaveOccurred())
		_, err = a.Shadowers(ctx, member)
		Expect(err).NotTo(HaveOccurred())
		_, err = a.UserSettings(ctx, member)
		Expect(err).NotTo(HaveOccurred())
	}
	call := func(ctx context.Context) {
		GinkgoHelper()
		_, err := a.ExecuteChat(ctx, member, tools.NewChatCall("bob", "conv1"), tools.ToolName("notes", "status"), args(`{}`))
		Expect(err).NotTo(HaveOccurred())
	}

	It("is asked once, and again by the next build", func() {
		listAll(ctx)
		Expect(b.lists.Load()).To(Equal(int64(7)), "without a memo each listing asks")
		for range 2 {
			b.lists.Store(0)
			shared, done := tools.WithListMemo(ctx)
			nested, noop := tools.WithListMemo(shared)
			listAll(nested)
			noop()
			listAll(shared)
			done()
			Expect(b.lists.Load()).To(Equal(int64(1)))
		}
	})

	It("is never what a tool call is checked against", func() {
		shared, done := tools.WithListMemo(ctx)
		defer done()
		listAll(shared)
		before := b.lists.Load()
		call(shared)
		Expect(b.lists.Load()).To(Equal(before+1), "the call asked the owner")
		// The owner stops listing the add-on: the build still has it, a call does not.
		b.list = apps.List{}
		found, err := a.Discover(shared, member)
		Expect(err).NotTo(HaveOccurred())
		Expect(found).NotTo(BeEmpty())
		_, err = a.ExecuteChat(shared, member, tools.NewChatCall("bob", "conv1"), tools.ToolName("notes", "status"), args(`{}`))
		Expect(err).To(MatchError(tools.ErrUnknownTool))
	})

	It("is not read after the build ended", func() {
		shared, done := tools.WithListMemo(ctx)
		listAll(shared)
		done()
		b.lists.Store(0)
		listAll(shared)
		Expect(b.lists.Load()).To(Equal(int64(7)))
	})

	It("asks an owner that cannot answer once for the whole build", func() {
		b.err.Store(errors.New("owner is busy"))
		shared, done := tools.WithListMemo(ctx)
		defer done()
		_, err := a.Discover(shared, member)
		Expect(err).To(HaveOccurred())
		_, err = a.Listings(shared, member)
		Expect(err).To(HaveOccurred())
		Expect(b.lists.Load()).To(Equal(int64(1)))
	})

	It("is asked once by readers that ask together, and timed", func() {
		b.delay = 30 * time.Millisecond
		shared, done := tools.WithListMemo(ctx)
		defer done()
		traced, trace := buildtrace.With(shared)
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() {
				defer GinkgoRecover()
				_, err := a.Listings(traced, member)
				Expect(err).NotTo(HaveOccurred())
			})
		}
		wg.Wait()
		Expect(b.lists.Load()).To(Equal(int64(1)))
		Expect(trace.String()).To(MatchRegexp(`^addons:list=\d+ms$`))
	})
})
