package worker

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	"github.com/mudler/LocalAI/core/services/workerctl"
)

type flushFunc func(ctx context.Context) (int, error)

func (f flushFunc) Flush(ctx context.Context) (int, error) { return f(ctx) }

var _ = Describe("the cluster copy at the shutdown of a worker", func() {
	It("uploads after the backends stop and before the file server stops", func() {
		var order []string
		note := func(s string) func() { return func() { order = append(order, s) } }
		stopAndFlush(note("backends"), flushFunc(func(context.Context) (int, error) {
			note("flush")()
			return 0, nil
		}), time.Minute, note("files"))
		Expect(order).To(Equal([]string{"backends", "flush", "files"}))
	})

	It("ends within its window when the store hangs, also one that ignores its context", func() {
		release := make(chan struct{})
		defer close(release)
		stopped := false
		start := time.Now()
		stopAndFlush(func() {}, flushFunc(func(context.Context) (int, error) {
			<-release
			return 1, errors.New("late")
		}), 100*time.Millisecond, func() { stopped = true })
		Expect(time.Since(start)).To(BeNumerically("<", 5*time.Second))
		Expect(stopped).To(BeTrue())
	})

	It("gives the worker an agent that does nothing until the cluster turns the copy on", func() {
		half := promptcachesvc.NewWorker(false, workerIncarnation)
		node := promptcachesvc.NewNode(filepath.Join(GinkgoT().TempDir(), "c"), "", half.Settings, promptcachesvc.WithStats(cacheStats{}))
		half.Attach(node)
		c := newPromptCacheCopier(node, half, nil, nil)
		pull := func() workerctl.PromptCachePullReply {
			return c.Pull(context.Background(), workerctl.PromptCachePullRequest{})
		}
		Expect(pull().Reason).To(Equal("off"))
		Expect(half.Usage(context.Background()).Cluster).ToNot(BeNil(), "the frontend sees a version with the cluster copy")

		s := config.DefaultPromptCacheConfig()
		s.Cluster = true
		wire := promptcachesvc.WireSettings(s, false, 0)
		Expect(half.Sync(context.Background(), workerctl.PromptCacheSyncRequest{Settings: &wire}).Success).To(BeTrue())
		Eventually(func() string { return pull().Reason }).ShouldNot(Or(Equal("off"), Equal("unknown"), Equal("purges_pending")))
	})
})
