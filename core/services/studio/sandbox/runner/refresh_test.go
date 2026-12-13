//go:build linux || darwin

package runner_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/sandbox/runner"
	"github.com/mudler/LocalAI/core/services/studio/sandbox/sbtest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// countStore counts how much of the view the sandboxes read.
type countStore struct {
	workspace.DeltaStore
	whole, partial atomic.Int32
	// slowWhole, when set, is how long a read of the whole view takes after
	// the first one; it ends early with the context. deltas counts ViewDelta
	// calls; from blockDeltaFrom on (when not zero) they wait for the context.
	slowWhole      time.Duration
	deltas         atomic.Int32
	blockDeltaFrom int32
	forceFull      atomic.Bool
}

func (s *countStore) Materialize(ctx context.Context, v workspace.View, dir string) (int64, error) {
	if s.whole.Add(1) > 1 && s.slowWhole > 0 {
		select {
		case <-time.After(s.slowWhole):
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return s.DeltaStore.Materialize(ctx, v, dir)
}

func (s *countStore) ViewDelta(ctx context.Context, v workspace.View, since int64, limit int) (workspace.Delta, error) {
	n := s.deltas.Add(1)
	if s.blockDeltaFrom > 0 && n >= s.blockDeltaFrom {
		<-ctx.Done()
		return workspace.Delta{}, ctx.Err()
	}
	d, err := s.DeltaStore.ViewDelta(ctx, v, since, limit)
	if s.forceFull.Load() && n > 1 {
		d.Truncated = true // the sync asks for the whole view
	}
	return d, err
}

func (s *countStore) MaterializePaths(ctx context.Context, v workspace.View, dir string, paths []string) (int64, error) {
	s.partial.Add(1)
	return s.DeltaStore.MaterializePaths(ctx, v, dir, paths)
}

// hookBackend wraps the fake backend. A hook runs at the start of Create or
// Refresh and may block until its context ends.
type hookBackend struct {
	sandbox.Backend
	create, refresh, resume func(ctx context.Context) error
	// created runs after the sandbox has read the files, before Create returns.
	created   func(ctx context.Context) error
	refreshes atomic.Int32
}

func (b *hookBackend) Create(ctx context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	if b.create != nil {
		if err := b.create(ctx); err != nil {
			return nil, err
		}
	}
	sb, err := b.Backend.Create(ctx, spec)
	if err != nil {
		return nil, err
	}
	if b.created != nil {
		if err := b.created(ctx); err != nil {
			_ = sb.Destroy(context.Background())
			return nil, err
		}
	}
	return &hookSandbox{Sandbox: sb, b: b}, nil
}

func (b *hookBackend) Resume(ctx context.Context, snap sandbox.SnapshotRef, env sandbox.Env) (sandbox.Sandbox, error) {
	if b.resume != nil {
		if err := b.resume(ctx); err != nil {
			return nil, err
		}
	}
	sb, err := b.Backend.Resume(ctx, snap, env)
	if err != nil {
		return nil, err
	}
	return &hookSandbox{Sandbox: sb, b: b}, nil
}

type hookSandbox struct {
	sandbox.Sandbox
	b *hookBackend
}

func (s *hookSandbox) Refresh(ctx context.Context) error {
	s.b.refreshes.Add(1)
	if s.b.refresh != nil {
		if err := s.b.refresh(ctx); err != nil {
			return err
		}
	}
	return s.Sandbox.Refresh(ctx)
}

// untilDone blocks until ctx ends and returns its error, as a copy that is
// too slow does.
func untilDone(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }

var _ = Describe("a call that finds the files changed elsewhere", func() {
	var (
		ctx context.Context
		st  *countStore
		be  *hookBackend
		opt runner.Options
		n   int
	)
	newManager := func() *runner.Manager {
		opt.Backend = func() (sandbox.Backend, error) { return be, nil }
		opt.Store = st
		opt.Actor = func(_ context.Context, user, conv string) (workspace.Actor, error) {
			return workspace.Actor{Principal: user, ChatID: conv}, nil
		}
		opt.View = func(ctx context.Context, a workspace.Actor) (workspace.View, error) {
			return st.View(ctx, a, []workspace.MountRequest{{Path: "/users/alice/Proj", At: "home", Mode: workspace.ModeWrite}})
		}
		m, err := runner.New(opt)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = m.Close(context.Background()) })
		return m
	}
	put := func(p, body string) {
		GinkgoHelper()
		_, err := st.Put(ctx, admin, p, strings.NewReader(body), workspace.PutOptions{Overwrite: true})
		Expect(err).NotTo(HaveOccurred())
	}
	run := func(m *runner.Manager, c context.Context, cmd string) (string, error) {
		n++
		raw, _ := json.Marshal(map[string]any{"command": cmd})
		return m.Run(c, runner.Request{User: "alice", Conversation: "c1", Operation: fmt.Sprintf("op%d", n), Tool: "bash", Args: raw})
	}
	BeforeEach(func() {
		ctx = context.Background()
		raw := sbtest.OpenStore()
		var ok bool
		ds, ok := raw.(workspace.DeltaStore)
		Expect(ok).To(BeTrue())
		st = &countStore{DeltaStore: ds}
		put("/users/alice/Proj/in.txt", "inside\n")
		put("/users/alice/Other/x.txt", "elsewhere\n")
		Expect(st.Grant(ctx, admin, "alice", "/users/alice", workspace.ModeWrite)).To(Succeed())
		be = &hookBackend{Backend: sbtest.NewFakeBackend(GinkgoT().TempDir())}
		opt = runner.Options{}
		n = 0
	})

	It("does not refresh for a change outside every folder of the view", func() {
		m := newManager()
		_, err := run(m, ctx, "true")
		Expect(err).NotTo(HaveOccurred())
		put("/users/alice/Other/y.txt", "new\n")
		out, err := run(m, ctx, "cat in.txt")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring("inside"))
		Expect(be.refreshes.Load()).To(BeZero())
	})

	It("reads only the changed paths when a file of the view changed", func() {
		m := newManager()
		_, err := run(m, ctx, "true")
		Expect(err).NotTo(HaveOccurred())
		put("/users/alice/Proj/in.txt", "newer\n")
		out, err := run(m, ctx, "cat in.txt")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring("newer"))
		Expect(be.refreshes.Load()).To(BeEquivalentTo(1))
		Expect(st.whole.Load()).To(BeEquivalentTo(1), "only the first sandbox read the whole view")
		Expect(st.partial.Load()).To(BeEquivalentTo(1))
		// What the call itself saved does not make the next call refresh.
		_, err = run(m, ctx, "echo mine > mine.txt")
		Expect(err).NotTo(HaveOccurred())
		_, err = run(m, ctx, "true")
		Expect(err).NotTo(HaveOccurred())
		Expect(be.refreshes.Load()).To(BeEquivalentTo(1))
	})

	It("runs on the files it has and says so when the refresh runs out of time, and waits before it tries again", func() {
		opt.RefreshBudget, opt.FullRefreshBudget, opt.RefreshBackoff = 80*time.Millisecond, 80*time.Millisecond, time.Hour
		be.refresh = untilDone
		m := newManager()
		_, err := run(m, ctx, "true")
		Expect(err).NotTo(HaveOccurred())
		put("/users/alice/Proj/in.txt", "newer\n")
		out, err := run(m, ctx, "cat in.txt")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring("inside"), "the command ran on the old files")
		Expect(out).To(ContainSubstring(runner.OutOfDateNote))
		_, err = run(m, ctx, "true")
		Expect(err).NotTo(HaveOccurred())
		Expect(be.refreshes.Load()).To(BeEquivalentTo(1), "no second try within the wait")
	})

	It("tells the real cause when the refresh fails for another reason than time", func() {
		be.refresh = func(context.Context) error { return errors.New("no room left on the disk") }
		m := newManager()
		_, err := run(m, ctx, "true")
		Expect(err).NotTo(HaveOccurred())
		put("/users/alice/Proj/in.txt", "newer\n")
		out, err := run(m, ctx, "cat in.txt")
		Expect(err).To(HaveOccurred(), "out: %q", out)
		Expect(err.Error()).To(ContainSubstring("no room left on the disk"))
		Expect(err.Error()).NotTo(ContainSubstring("in time"))
		Expect(out).NotTo(ContainSubstring(runner.OutOfDateNote))
		// A failure that is not a timeout does not block the next try.
		_, _ = run(m, ctx, "true")
		Expect(be.refreshes.Load()).To(BeEquivalentTo(2))
	})

	It("tells the real cause when a host call of the refresh had its own deadline error", func() {
		be.refresh = func(context.Context) error {
			return fmt.Errorf("the host did not answer: %w", context.DeadlineExceeded)
		}
		m := newManager()
		_, err := run(m, ctx, "true")
		Expect(err).NotTo(HaveOccurred())
		put("/users/alice/Proj/in.txt", "newer\n")
		out, err := run(m, ctx, "cat in.txt")
		Expect(err).To(HaveOccurred(), "out: %q", out)
		Expect(err.Error()).To(ContainSubstring("the host did not answer"))
		Expect(out).NotTo(ContainSubstring(runner.OutOfDateNote))
	})

	It("gives a read of the whole view more time than a sync of the changed paths", func() {
		opt.RefreshBudget, opt.FullRefreshBudget = 60*time.Millisecond, 5*time.Second
		st.slowWhole = 300 * time.Millisecond
		m := newManager()
		_, err := run(m, ctx, "true")
		Expect(err).NotTo(HaveOccurred())
		put("/users/alice/Proj/in.txt", "newer\n")
		st.forceFull.Store(true) // as for a host that cannot list the changes
		out, err := run(m, ctx, "cat in.txt")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring("newer"), "the whole view was read in the end")
		Expect(out).NotTo(ContainSubstring(runner.OutOfDateNote))
		Expect(st.whole.Load()).To(BeEquivalentTo(2))
	})

	It("stops a sync of the changed paths at its own budget, and does not read the whole view instead", func() {
		opt.RefreshBudget, opt.FullRefreshBudget = 80*time.Millisecond, 20*time.Second
		st.blockDeltaFrom = 2 // the first call is the check for changes
		m := newManager()
		_, err := run(m, ctx, "true")
		Expect(err).NotTo(HaveOccurred())
		put("/users/alice/Proj/in.txt", "newer\n")
		start := time.Now()
		out, err := run(m, ctx, "cat in.txt")
		Expect(err).NotTo(HaveOccurred())
		Expect(time.Since(start)).To(BeNumerically("<", 5*time.Second))
		Expect(out).To(ContainSubstring("inside"))
		Expect(out).To(ContainSubstring(runner.OutOfDateNote))
		Expect(st.whole.Load()).To(BeEquivalentTo(1), "no full copy after a sync that ran out of time")
	})

	It("says so when it could not check whether the files changed", func() {
		opt.CheckBudget = 80 * time.Millisecond
		st.blockDeltaFrom = 1 // the first call to the store is the check of the second run
		m := newManager()
		_, err := run(m, ctx, "true")
		Expect(err).NotTo(HaveOccurred())
		put("/users/alice/Proj/in.txt", "newer\n")
		out, err := run(m, ctx, "cat in.txt")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring("inside"), "the command ran on the files it has")
		Expect(out).To(ContainSubstring(runner.UncheckedNote))
		Expect(be.refreshes.Load()).To(BeZero())
	})

	It("does not make every call wait for a check that keeps failing", func() {
		opt.CheckBudget, opt.CheckBackoff = 80*time.Millisecond, time.Hour
		st.blockDeltaFrom = 1
		m := newManager()
		_, err := run(m, ctx, "true")
		Expect(err).NotTo(HaveOccurred())
		put("/users/alice/Proj/in.txt", "newer\n")
		out, err := run(m, ctx, "true")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring(runner.UncheckedNote))
		asked := st.deltas.Load()
		out, err = run(m, ctx, "true")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring(runner.UncheckedNote), "the model is still told")
		Expect(st.deltas.Load()).To(Equal(asked), "no new check within the wait")
	})

	It("fails with words when the sandbox is not ready in time", func() {
		opt.PrepareBudget = 100 * time.Millisecond
		be.create = untilDone
		m := newManager()
		_, err := run(m, ctx, "true")
		var pe *runner.PrepareError
		Expect(errors.As(err, &pe)).To(BeTrue(), "%v", err)
		Expect(errors.Is(err, context.Canceled)).To(BeFalse())
		Expect(errors.Is(err, context.DeadlineExceeded)).To(BeFalse())
		text := err.Error()
		for _, want := range []string{"still being prepared", "starting the sandbox", "the limit is", "run the command again", "without the sandbox"} {
			Expect(text).To(ContainSubstring(want))
		}
		Expect(text).NotTo(ContainSubstring("context"))
	})

	It("asks for the limit at every call, and names the limit in effect", func() {
		limit := 100 * time.Millisecond
		opt.PrepareBudget = time.Hour
		opt.PrepareLimit = func() time.Duration { return limit }
		be.create = untilDone
		m := newManager()
		_, err := run(m, ctx, "true")
		Expect(err).To(MatchError(ContainSubstring("(the limit is 100ms)")))
		limit = 200 * time.Millisecond
		_, err = run(m, ctx, "true")
		Expect(err).To(MatchError(ContainSubstring("(the limit is 200ms)")))
	})

	It("waits ten minutes by default", func() {
		Expect(runner.DefaultPrepareBudget).To(Equal(10 * time.Minute))
	})

	It("ends a read of the whole view early enough to run the command within a short limit", func() {
		opt.PrepareLimit = func() time.Duration { return 800 * time.Millisecond }
		opt.RefreshBudget = 100 * time.Millisecond
		be.refresh = untilDone
		m := newManager()
		_, err := run(m, ctx, "true")
		Expect(err).NotTo(HaveOccurred())
		put("/users/alice/Proj/in.txt", "newer\n")
		out, err := run(m, ctx, "cat in.txt")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring(runner.OutOfDateNote))
	})

	It("names the stage and the cause when the sandbox cannot be made", func() {
		be.create = func(context.Context) error { return errors.New("no room for a disk") }
		m := newManager()
		_, err := run(m, ctx, "true")
		var pe *runner.PrepareError
		Expect(errors.As(err, &pe)).To(BeTrue(), "%v", err)
		Expect(err.Error()).To(ContainSubstring("starting the sandbox"))
		Expect(err.Error()).To(ContainSubstring("no room for a disk"))
	})

	It("says it waits for the previous command, and stops waiting after the limit", func() {
		opt.LockBudget = 100 * time.Millisecond
		m := newManager()
		var wg sync.WaitGroup
		wg.Go(func() { _, _ = run(m, ctx, "sleep 1") })
		DeferCleanup(wg.Wait)
		Eventually(func() int { return m.Running() }, 2*time.Second).Should(Equal(1))
		time.Sleep(100 * time.Millisecond)
		_, err := run(m, ctx, "true")
		var pe *runner.PrepareError
		Expect(errors.As(err, &pe)).To(BeTrue(), "%v", err)
		Expect(err.Error()).To(ContainSubstring("waiting for the previous command of this chat"))
	})

	It("tells the stages to the caller, with the time, and ends with the command", func() {
		old := sandbox.StageTick
		sandbox.StageTick = 15 * time.Millisecond
		DeferCleanup(func() { sandbox.StageTick = old })
		be.refresh = func(ctx context.Context) error {
			select {
			case <-time.After(120 * time.Millisecond):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		m := newManager()
		_, err := run(m, ctx, "true")
		Expect(err).NotTo(HaveOccurred())
		put("/users/alice/Proj/in.txt", "newer\n")
		var mu sync.Mutex
		var got []string
		pctx := runner.WithProgress(ctx, func(msg string) {
			mu.Lock()
			got = append(got, msg)
			mu.Unlock()
		})
		_, err = run(m, pctx, "true")
		Expect(err).NotTo(HaveOccurred())
		mu.Lock()
		defer mu.Unlock()
		Expect(got).NotTo(BeEmpty())
		var syncing []string
		for _, g := range got {
			if strings.HasPrefix(g, "Syncing your files") {
				syncing = append(syncing, g)
			}
		}
		Expect(len(syncing)).To(BeNumerically(">=", 2), "got %v", got)
		Expect(syncing[len(syncing)-1]).To(MatchRegexp(`\(\d+(ms|s)\)$`))
		Expect(got[len(got)-1]).To(Equal("Running the command"))
	})

	It("tells of a conflict that the refresh found in what an earlier command left", func() {
		m := newManager()
		dir := GinkgoT().TempDir()
		_, err := run(m, ctx, leftover(dir, "echo mine > in.txt"))
		Expect(err).NotTo(HaveOccurred())
		letWrite(dir)
		put("/users/alice/Proj/in.txt", "theirs\n")
		out, err := run(m, ctx, "cat in.txt")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring("theirs"))
		Expect(out).To(ContainSubstring("/workspace/home/in.txt changed in the user's files"))
		Expect(out).To(ContainSubstring("was saved as /workspace/home/"))
		out, err = run(m, ctx, "true")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).NotTo(ContainSubstring("was saved as"), "told once")
	})

	Describe("in a sandbox that was put to sleep", func() {
		var now time.Time
		asleep := func(m *runner.Manager) {
			GinkgoHelper()
			now = now.Add(runner.DefaultIdleAfter + time.Minute)
			m.Sweep(ctx)
			Expect(m.Running()).To(BeZero())
		}
		read := func(p string) string {
			GinkgoHelper()
			rc, _, err := st.Open(ctx, admin, p)
			Expect(err).NotTo(HaveOccurred())
			defer func() { _ = rc.Close() }()
			b, err := io.ReadAll(rc)
			Expect(err).NotTo(HaveOccurred())
			return string(b)
		}
		BeforeEach(func() {
			now = time.Now()
			opt.Now = func() time.Time { return now }
		})

		It("refreshes the sandbox it wakes before the command runs", func() {
			m := newManager()
			_, err := run(m, ctx, "cat in.txt")
			Expect(err).NotTo(HaveOccurred())
			asleep(m)
			put("/users/alice/Proj/in.txt", "newer\n")
			out, err := run(m, ctx, "cat in.txt; cp in.txt derived.txt")
			Expect(err).NotTo(HaveOccurred())
			Expect(out).To(Equal("newer\n"))
			Expect(read("/users/alice/Proj/derived.txt")).To(Equal("newer\n"))
			Expect(be.refreshes.Load()).To(BeEquivalentTo(1))
		})

		It("keeps what was written in the sandbox while it slept", func() {
			m := newManager()
			dir := GinkgoT().TempDir()
			// The fake backend keeps processes running over a suspend, so this
			// one leaves a change that no checkpoint has seen.
			_, err := run(m, ctx, leftover(dir, "echo late > late.txt"))
			Expect(err).NotTo(HaveOccurred())
			asleep(m)
			letWrite(dir)
			put("/users/alice/Proj/in.txt", "newer\n")
			out, err := run(m, ctx, "cat in.txt late.txt")
			Expect(err).NotTo(HaveOccurred())
			Expect(out).To(Equal("newer\nlate\n"))
			Expect(read("/users/alice/Proj/late.txt")).To(Equal("late\n"))
		})

		It("tells the next call of a conflict that the suspend found", func() {
			m := newManager()
			dir := GinkgoT().TempDir()
			_, err := run(m, ctx, leftover(dir, "echo mine > in.txt"))
			Expect(err).NotTo(HaveOccurred())
			letWrite(dir)
			put("/users/alice/Proj/in.txt", "theirs\n")
			asleep(m)
			out, err := run(m, ctx, "cat in.txt")
			Expect(err).NotTo(HaveOccurred())
			Expect(out).To(ContainSubstring("theirs"))
			Expect(out).To(ContainSubstring("/workspace/home/in.txt changed in the user's files"))
			Expect(out).To(ContainSubstring("was saved as /workspace/home/"))
			out, err = run(m, ctx, "true")
			Expect(err).NotTo(HaveOccurred())
			Expect(out).NotTo(ContainSubstring("was saved as"), "told once")
		})

		It("says so when it could not check whether the files changed", func() {
			opt.CheckBudget = 80 * time.Millisecond
			st.blockDeltaFrom = 1
			m := newManager()
			_, err := run(m, ctx, "true")
			Expect(err).NotTo(HaveOccurred())
			asleep(m)
			put("/users/alice/Proj/in.txt", "newer\n")
			out, err := run(m, ctx, "cat in.txt")
			Expect(err).NotTo(HaveOccurred())
			Expect(out).To(ContainSubstring("inside"))
			Expect(out).To(ContainSubstring(runner.UncheckedNote))
		})

		It("counts the time of the wake against the limit of the refresh", func() {
			opt.PrepareLimit = func() time.Duration { return 2 * time.Second }
			be.refresh = untilDone
			be.resume = func(context.Context) error { time.Sleep(time.Second); return nil }
			m := newManager()
			_, err := run(m, ctx, "true")
			Expect(err).NotTo(HaveOccurred())
			asleep(m)
			put("/users/alice/Proj/in.txt", "newer\n")
			out, err := run(m, ctx, "cat in.txt")
			Expect(err).NotTo(HaveOccurred())
			Expect(out).To(ContainSubstring("inside"))
			Expect(out).To(ContainSubstring(runner.OutOfDateNote))
		})
	})
})

// leftover is a command that leaves a process behind which runs write once
// letWrite is called for dir.
func leftover(dir, write string) string {
	return fmt.Sprintf("(while [ ! -e '%[1]s/go' ]; do sleep 0.02; done; %[2]s; touch '%[1]s/done') >/dev/null 2>&1 &", dir, write)
}

// letWrite lets the process of leftover write, and waits until it did.
func letWrite(dir string) {
	GinkgoHelper()
	Expect(os.WriteFile(filepath.Join(dir, "go"), nil, 0o600)).To(Succeed())
	Eventually(filepath.Join(dir, "done"), 5*time.Second).Should(BeAnExistingFile())
}
