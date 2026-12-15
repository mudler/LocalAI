//go:build linux || darwin

package runner_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/sandbox/runner"
	"github.com/mudler/LocalAI/core/services/studio/sandbox/sbtest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// gate holds a create until it is opened. It counts the creates that reached
// it and those whose context ended.
type gate struct {
	started, cancelled atomic.Int32
	mu                 sync.Mutex
	ch                 chan struct{}
}

func newGate() *gate { return &gate{ch: make(chan struct{})} }

func (g *gate) wait(ctx context.Context) error {
	g.started.Add(1)
	g.mu.Lock()
	ch := g.ch
	g.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		g.cancelled.Add(1)
		return ctx.Err()
	}
}

func (g *gate) open() {
	g.mu.Lock()
	defer g.mu.Unlock()
	select {
	case <-g.ch:
	default:
		close(g.ch)
	}
}

var _ = Describe("a sandbox that takes longer to make than a call waits", func() {
	var (
		ctx    context.Context
		st     *countStore
		be     *hookBackend
		root   string
		opt    runner.Options
		g      *gate
		budget atomic.Int64
		folder atomic.Value
		n      atomic.Int32
	)
	newManager := func() *runner.Manager {
		opt.Backend = func() (sandbox.Backend, error) { return be, nil }
		opt.Store = st
		opt.Actor = func(_ context.Context, user, conv string) (workspace.Actor, error) {
			return workspace.Actor{Principal: user, ChatID: conv}, nil
		}
		opt.View = func(ctx context.Context, a workspace.Actor) (workspace.View, error) {
			return st.View(ctx, a, []workspace.MountRequest{{Path: folder.Load().(string), At: "home", Mode: workspace.ModeWrite}})
		}
		opt.PrepareLimit = func() time.Duration { return time.Duration(budget.Load()) }
		m, err := runner.New(opt)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { g.open(); _ = m.Close(context.Background()) })
		return m
	}
	put := func(p, body string) {
		GinkgoHelper()
		_, err := st.Put(ctx, admin, p, strings.NewReader(body), workspace.PutOptions{Overwrite: true})
		Expect(err).NotTo(HaveOccurred())
	}
	runAs := func(m *runner.Manager, c context.Context, conv, cmd string) (string, error) {
		raw, _ := json.Marshal(map[string]any{"command": cmd})
		return m.Run(c, runner.Request{User: "alice", Conversation: conv, Operation: fmt.Sprintf("op%d", n.Add(1)), Tool: "bash", Args: raw})
	}
	run := func(m *runner.Manager, cmd string) (string, error) { return runAs(m, ctx, "c1", cmd) }
	short := func() { budget.Store(int64(100 * time.Millisecond)) }
	long := func() { budget.Store(int64(20 * time.Second)) }
	folders := func() int {
		l, err := os.ReadDir(root)
		Expect(err).NotTo(HaveOccurred())
		return len(l)
	}
	stillPreparing := func(err error) {
		GinkgoHelper()
		var pe *runner.PrepareError
		Expect(errors.As(err, &pe)).To(BeTrue(), "got %v", err)
		Expect(pe.Preparing).To(BeTrue())
		Expect(errors.Is(err, context.Canceled)).To(BeFalse())
		Expect(err.Error()).To(ContainSubstring("still being prepared"))
		Expect(err.Error()).To(ContainSubstring("run the command again"))
	}
	BeforeEach(func() {
		ctx = context.Background()
		ds, ok := sbtest.OpenStore().(workspace.DeltaStore)
		Expect(ok).To(BeTrue())
		st = &countStore{DeltaStore: ds}
		put("/users/alice/Proj/in.txt", "inside\n")
		put("/users/alice/Other/in.txt", "other folder\n")
		Expect(st.Grant(ctx, admin, "alice", "/users/alice", workspace.ModeWrite)).To(Succeed())
		root = GinkgoT().TempDir()
		g = newGate()
		be = &hookBackend{Backend: sbtest.NewFakeBackend(root), create: g.wait}
		opt = runner.Options{}
		folder.Store("/users/alice/Proj")
		short()
	})

	It("answers within its limit, carries on, and gives the sandbox to the next call", func() {
		m := newManager()
		_, err := run(m, "cat in.txt")
		stillPreparing(err)
		Expect(g.cancelled.Load()).To(BeZero())
		Expect(m.Running()).To(Equal(1), "a sandbox that is being made counts")
		g.open()
		long()
		out, err := run(m, "cat in.txt")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring("inside"))
		Expect(g.started.Load()).To(BeEquivalentTo(1))
		Expect(st.whole.Load()).To(BeEquivalentTo(1))
	})

	It("makes one sandbox however many calls wait for it", func() {
		m := newManager()
		_, err := run(m, "true")
		stillPreparing(err)
		_, err = run(m, "true")
		stillPreparing(err)
		long()
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				defer GinkgoRecover()
				_, err := run(m, "true")
				Expect(err).NotTo(HaveOccurred())
			})
		}
		g.open()
		wg.Wait()
		Expect(g.started.Load()).To(BeEquivalentTo(1))
	})

	It("carries on when the user stops the call that started it", func() {
		long()
		m := newManager()
		c, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { _, err := runAs(m, c, "c1", "true"); done <- err }()
		Eventually(g.started.Load).Should(BeEquivalentTo(1))
		cancel()
		var err error
		Eventually(done).Should(Receive(&err))
		Expect(err).To(MatchError(context.Canceled))
		Expect(g.cancelled.Load()).To(BeZero())
		g.open()
		_, err = run(m, "true")
		Expect(err).NotTo(HaveOccurred())
		Expect(g.started.Load()).To(BeEquivalentTo(1))
	})

	It("brings the sandbox up to date with files that changed while it was made", func() {
		late := newGate()
		be.create, be.created = nil, late.wait
		g = late
		m := newManager()
		_, err := run(m, "true")
		stillPreparing(err)
		put("/users/alice/Proj/in.txt", "newer\n")
		late.open()
		long()
		out, err := run(m, "cat in.txt")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring("newer"))
		Expect(be.refreshes.Load()).To(BeEquivalentTo(1))
	})

	It("does not hold back the next refresh when a creation left no time for one", func() {
		late := newGate()
		be.create, be.created = nil, late.wait
		g = late
		m := newManager()
		_, err := run(m, "true")
		stillPreparing(err)
		put("/users/alice/Proj/in.txt", "newer\n")
		// The creation ends in the last eighth of this call's limit, which a
		// refresh leaves to the command.
		budget.Store(int64(4 * time.Second))
		time.AfterFunc(3700*time.Millisecond, late.open)
		out, err := run(m, "cat in.txt")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring(runner.OutOfDateNote))
		long()
		out, err = run(m, "cat in.txt")
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(ContainSubstring("newer"))
		Expect(out).NotTo(ContainSubstring(runner.OutOfDateNote))
	})

	It("does not send progress to a call that has returned", func() {
		var mu sync.Mutex
		var first []string
		tick := sandbox.StageTick
		sandbox.StageTick = 10 * time.Millisecond
		DeferCleanup(func() { sandbox.StageTick = tick })
		be.create = func(c context.Context) error {
			for {
				select {
				case <-g.ch:
					return nil
				case <-c.Done():
					return c.Err()
				case <-time.After(10 * time.Millisecond):
					runner.ReportProgress(c, "from the create")
				}
			}
		}
		m := newManager()
		_, err := runAs(m, runner.WithProgress(ctx, func(s string) { mu.Lock(); first = append(first, s); mu.Unlock() }), "c1", "true")
		stillPreparing(err)
		mu.Lock()
		seen := len(first)
		Expect(first).NotTo(ContainElement("from the create"))
		mu.Unlock()
		var second []string
		long()
		time.AfterFunc(200*time.Millisecond, g.open)
		_, err = runAs(m, runner.WithProgress(ctx, func(s string) { mu.Lock(); second = append(second, s); mu.Unlock() }), "c1", "true")
		Expect(err).NotTo(HaveOccurred())
		mu.Lock()
		defer mu.Unlock()
		Expect(first).To(HaveLen(seen))
		Expect(second).To(ContainElement(ContainSubstring("Still preparing the sandbox")))
	})

	It("tells the next call why the creation failed, and the one after starts again", func() {
		var fail atomic.Bool
		fail.Store(true)
		be.create = func(c context.Context) error {
			if err := g.wait(c); err != nil {
				return err
			}
			if fail.Load() {
				return errors.New("no room left on the disk")
			}
			return nil
		}
		m := newManager()
		_, err := run(m, "true")
		stillPreparing(err)
		g.open()
		long()
		_, err = run(m, "true")
		Expect(err).To(MatchError(ContainSubstring("no room left on the disk")))
		Expect(g.started.Load()).To(BeEquivalentTo(1))
		fail.Store(false)
		_, err = run(m, "true")
		Expect(err).NotTo(HaveOccurred())
		Expect(g.started.Load()).To(BeEquivalentTo(2))
	})

	It("keeps the error of a custom profile hidden", func() {
		opt.Profile = func(context.Context, runner.Request) (runner.Choice, error) {
			return runner.Choice{ID: "mine", Image: "img", FailText: "could not start"}, nil
		}
		be.create = func(c context.Context) error {
			if err := g.wait(c); err != nil {
				return err
			}
			return errors.New("registry.invalid/secret: denied")
		}
		m := newManager()
		_, err := run(m, "true")
		stillPreparing(err)
		g.open()
		long()
		_, err = run(m, "true")
		Expect(err).To(MatchError(ContainSubstring("could not start")))
		Expect(err.Error()).NotTo(ContainSubstring("secret"))
	})

	It("starts again, without an error, when the host refused the files because the first call was over", func() {
		var tries atomic.Int32
		be.create = func(c context.Context) error {
			if err := g.wait(c); err != nil {
				return err
			}
			if tries.Add(1) == 1 {
				return fmt.Errorf("copy: %w", sandbox.ErrCallEnded)
			}
			return nil
		}
		m := newManager()
		_, err := run(m, "true")
		stillPreparing(err)
		g.open()
		long()
		_, err = run(m, "true")
		Expect(err).NotTo(HaveOccurred())
		Expect(g.started.Load()).To(BeEquivalentTo(2))
	})

	It("ends a creation at its own bound", func() {
		opt.CreateBudget = 200 * time.Millisecond
		m := newManager()
		_, err := run(m, "true")
		stillPreparing(err)
		Eventually(g.cancelled.Load).Should(BeEquivalentTo(1))
		long()
		_, err = run(m, "true")
		Expect(err).To(MatchError(ContainSubstring("did not finish")))
		Expect(folders()).To(BeZero())
	})

	DescribeTable("throws away a sandbox made for another access or profile",
		func(after bool, change func()) {
			var profile atomic.Value
			profile.Store("base")
			opt.Profile = func(context.Context, runner.Request) (runner.Choice, error) {
				p := profile.Load().(string)
				return runner.Choice{ID: p, Image: p}, nil
			}
			if after { // the change comes when the sandbox is made already
				be.create, be.created = nil, g.wait
			}
			m := newManager()
			_, err := run(m, "true")
			stillPreparing(err)
			if change == nil {
				profile.Store("media")
			} else {
				change()
			}
			long()
			done := make(chan error, 1)
			go func() { _, err := run(m, "true"); done <- err }()
			Eventually(g.started.Load).Should(BeEquivalentTo(2))
			Expect(g.cancelled.Load()).To(BeEquivalentTo(1))
			g.open()
			Eventually(done, 10*time.Second).Should(Receive(BeNil()))
			Expect(folders()).To(Equal(1))
		},
		Entry("the folders of the chat changed", false, func() { folder.Store("/users/alice/Other") }),
		Entry("the profile changed", false, nil),
		Entry("the profile changed after the files were read", true, nil),
	)

	It("stops the creation when the manager closes, and leaves nothing behind", func() {
		be.create, be.created = nil, g.wait
		m := newManager()
		_, err := run(m, "true")
		stillPreparing(err)
		Expect(folders()).To(Equal(1))
		Expect(m.Close(ctx)).To(Succeed())
		Expect(g.cancelled.Load()).To(BeEquivalentTo(1))
		Expect(folders()).To(BeZero())
	})

	It("closes while a call waits for the creation", func() {
		long()
		m := newManager()
		done := make(chan error, 1)
		go func() { _, err := run(m, "true"); done <- err }()
		Eventually(g.started.Load).Should(BeEquivalentTo(1))
		Expect(m.Close(ctx)).To(Succeed())
		Eventually(done).Should(Receive(MatchError(runner.ErrBusy)))
		Expect(folders()).To(BeZero())
	})

	It("destroys a sandbox that arrives after it was given up", func() {
		release := make(chan struct{})
		be.create = nil
		be.created = func(context.Context) error { <-release; return nil } // ignores its context
		m := newManager()
		_, err := run(m, "true")
		stillPreparing(err)
		c, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		Expect(m.Close(c)).To(MatchError(context.DeadlineExceeded))
		close(release)
		Eventually(folders).Should(BeZero())
	})

	It("keeps a preparing sandbox within the limits", func() {
		opt.PerUser = 1
		m := newManager()
		_, err := run(m, "true")
		stillPreparing(err)
		Expect(folders()).To(BeZero())
		// The same user's other chat takes its place, and the first creation
		// is stopped.
		_, err = runAs(m, ctx, "c2", "true")
		stillPreparing(err)
		Eventually(g.cancelled.Load).Should(BeEquivalentTo(1))
	})

	It("does not give up a preparing sandbox of one user for another user", func() {
		opt.Total = 1
		m := newManager()
		_, err := run(m, "true")
		stillPreparing(err)
		raw, _ := json.Marshal(map[string]any{"command": "true"})
		_, err = m.Run(ctx, runner.Request{User: "bob", Conversation: "c9", Operation: "opb", Tool: "bash", Args: raw})
		Expect(err).To(MatchError(runner.ErrBusyTotal))
		Expect(g.cancelled.Load()).To(BeZero())
	})

	It("lets the sweep take over a sandbox that nobody came back for", func() {
		var now atomic.Int64
		opt.Now = func() time.Time { return time.Unix(1000, 0).Add(time.Duration(now.Load())) }
		opt.IdleAfter = time.Minute
		opt.Profile = func(context.Context, runner.Request) (runner.Choice, error) {
			return runner.Choice{ID: "base", Image: "img"}, nil
		}
		m := newManager()
		_, err := run(m, "true")
		stillPreparing(err)
		m.Sweep(ctx) // still being made: left alone
		Expect(g.cancelled.Load()).To(BeZero())
		g.open()
		Eventually(func() bool { m.Sweep(ctx); _, _, ok := m.Info("alice", "c1"); return ok }).Should(BeTrue())
		now.Store(int64(2 * time.Minute))
		m.Sweep(ctx)
		Expect(m.Running()).To(BeZero(), "suspended")
		long()
		_, err = run(m, "true")
		Expect(err).NotTo(HaveOccurred())
		Expect(g.started.Load()).To(BeEquivalentTo(1))
	})

	It("stops a creation that is past the age of a sandbox", func() {
		var now atomic.Int64
		opt.Now = func() time.Time { return time.Unix(1000, 0).Add(time.Duration(now.Load())) }
		opt.MaxAge = time.Hour
		m := newManager()
		_, err := run(m, "true")
		stillPreparing(err)
		now.Store(int64(2 * time.Hour))
		m.Sweep(ctx)
		Eventually(g.cancelled.Load).Should(BeEquivalentTo(1))
		Expect(m.Count("")).To(BeZero())
	})

	It("counts the image of a sandbox that is being made as in use", func() {
		opt.Profile = func(context.Context, runner.Request) (runner.Choice, error) {
			return runner.Choice{ID: "base", Image: "img"}, nil
		}
		m := newManager()
		_, err := run(m, "true")
		stillPreparing(err)
		Expect(m.ImagesInUse()).To(HaveKey("img"))
	})
})
