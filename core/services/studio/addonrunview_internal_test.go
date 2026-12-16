package studio

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the cache of the lists of tools of a delegated agent", func() {
	ctx := context.Background()
	var (
		s      *Service
		builds atomic.Int64
	)
	build := func(context.Context) ([]string, error) {
		builds.Add(1)
		return []string{"a"}, nil
	}
	read := func(key string) []string {
		GinkgoHelper()
		got, err := addonRunView(ctx, s, key, false, build, func(l []string) []string { return append([]string(nil), l...) })
		Expect(err).NotTo(HaveOccurred())
		return got
	}
	BeforeEach(func() {
		builds.Store(0)
		s = &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	})

	It("keeps an answer, then builds again when it is older than the time limit", func() {
		read("k")
		read("k")
		Expect(builds.Load()).To(Equal(int64(1)))
		s.addonViews.mu.Lock()
		e := s.addonViews.m["k"]
		e.at = time.Now().Add(-addonRunViewTTL - time.Second)
		s.addonViews.m["k"] = e
		s.addonViews.mu.Unlock()
		read("k")
		Expect(builds.Load()).To(Equal(int64(2)))
	})

	It("keeps a key apart from every other", func() {
		read("one")
		read("two")
		Expect(builds.Load()).To(Equal(int64(2)))
	})

	It("does not keep an answer that an invalidation overtook, and does not keep an error", func() {
		slow := func(context.Context) ([]string, error) {
			builds.Add(1)
			s.InvalidateAddonRunTools() // while it builds
			return []string{"old"}, nil
		}
		clone := func(l []string) []string { return l }
		got, err := addonRunView(ctx, s, "k", false, slow, clone)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal([]string{"old"}), "the caller who asked gets it")
		read("k")
		Expect(builds.Load()).To(Equal(int64(2)), "it was not kept")

		boom := errors.New("boom")
		fail := func(context.Context) ([]string, error) { builds.Add(1); return nil, boom }
		_, err = addonRunView(ctx, s, "e", false, fail, clone)
		Expect(err).To(MatchError(boom))
		_, err = addonRunView(ctx, s, "e", false, fail, clone)
		Expect(err).To(MatchError(boom))
		Expect(builds.Load()).To(Equal(int64(4)))
	})

	It("lets the first reader's cancellation not fail the others", func() {
		release := make(chan struct{})
		var wg sync.WaitGroup
		slow := func(c context.Context) ([]string, error) {
			<-release
			return []string{"ok"}, c.Err()
		}
		clone := func(l []string) []string { return l }
		cctx, cancel := context.WithCancel(ctx)
		results := make(chan error, 2)
		for _, c := range []context.Context{cctx, ctx} {
			wg.Go(func() {
				_, err := addonRunView(c, s, "k", false, slow, clone)
				results <- err
			})
		}
		time.Sleep(50 * time.Millisecond)
		cancel()
		close(release)
		wg.Wait()
		Expect(<-results).NotTo(HaveOccurred())
		Expect(<-results).NotTo(HaveOccurred())
	})

	It("is emptied when it is full", func() {
		for i := range addonRunViewMax + 5 {
			read(string(rune('a'+i%26)) + string(rune('A'+i/26)) + "x")
		}
		s.addonViews.mu.Lock()
		defer s.addonViews.mu.Unlock()
		Expect(len(s.addonViews.m)).To(BeNumerically("<=", addonRunViewMax))
	})
})
