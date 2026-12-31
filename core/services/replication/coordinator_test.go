// SPDX-License-Identifier: MIT

package replication

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type flakyTarget struct {
	Target
	rejectPoints, rejectSets              bool
	wrongCounts, wrongLatest, wrongVerify bool
}

func (f *flakyTarget) Commit(ctx context.Context, m Manifest) (Receipt, error) {
	if f.rejectPoints {
		return Receipt{}, errors.New("a private DSN must not escape")
	}
	r, err := f.Target.Commit(ctx, m)
	if f.wrongCounts {
		r.Bytes++
	}
	return r, err
}
func (f *flakyTarget) Latest(ctx context.Context, id string) (Receipt, error) {
	r, err := f.Target.Latest(ctx, id)
	if f.wrongLatest {
		r.Verified = time.Time{}
	}
	return r, err
}
func (f *flakyTarget) Verify(ctx context.Context, dataset, id string) (Receipt, error) {
	r, err := f.Target.Verify(ctx, dataset, id)
	if f.wrongVerify {
		r.ManifestSHA256 = digest([]byte("wrong"))
	}
	return r, err
}
func (f *flakyTarget) Activate(ctx context.Context, set RecoverySet) error {
	if f.rejectSets {
		return ErrMissing
	}
	return f.Target.Activate(ctx, set)
}

type testStandby struct {
	*Postgres
	checkErr error
}

func (s *testStandby) Check(context.Context) (string, error) {
	return "0/42", s.checkErr
}

type signalledSource struct {
	*Tree
	notify chan struct{}
	runs   atomic.Int64
}

func (t *signalledSource) Subscribe(ctx context.Context, publish func()) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.notify:
			publish()
		}
	}
}
func (t *signalledSource) Capture(ctx context.Context, p Policy, w Writer) error {
	t.runs.Add(1)
	return t.Tree.Capture(ctx, p, w)
}

var _ = Describe("Replication coordinator", func() {
	var store *Store
	var peer *flakyTarget
	var c *Coordinator
	var tree *Tree
	var state, src string
	var now time.Time
	var providers []Provider
	var discoveryErr error
	ctx := context.Background()
	open := func() {
		GinkgoHelper()
		var err error
		c, err = New(state, peer, func(context.Context) ([]Provider, error) { return providers, discoveryErr })
		Expect(err).NotTo(HaveOccurred())
		c.now = func() time.Time { return now }
	}
	change := func(edit func(*Settings)) {
		GinkgoHelper()
		st := c.Status()
		edit(&st.Settings)
		Expect(c.Configure(st.Settings, st.Revision)).To(Succeed())
	}
	enable := func() {
		GinkgoHelper()
		change(func(s *Settings) { s.Enabled = true; s.ProtectWrites = true; s.GraceSeconds = 8 })
	}
	BeforeEach(func() {
		var err error
		state = GinkgoT().TempDir()
		src = GinkgoT().TempDir()
		store, err = OpenStore(GinkgoT().TempDir(), 1)
		Expect(err).NotTo(HaveOccurred())
		peer = &flakyTarget{Target: store}
		now = time.Now().UTC()
		discoveryErr = nil
		tree = testTree(src)
		tree.Info.Default.Required = true
		providers = []Provider{tree}
		writeTest(filepath.Join(src, "greeting"), []byte("hello"))
		open()
	})
	It("rejects stale changes, validates policies and does not mutate the saved settings through a map alias", func() {
		initial := c.Status()
		Expect(initial.Settings.Enabled).To(BeFalse())
		Expect(c.Trigger("sync")).To(HaveOccurred())
		Expect(c.Trigger("unknown")).To(MatchError(ErrInvalid))
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(store.History(ctx, "")).To(BeEmpty())
		for _, p := range []Policy{{Mode: Full}, {Mode: External, IntervalSeconds: 5}, {Mode: Selected, IntervalSeconds: 5}, {Mode: Selected, Paths: []string{"../"}, IntervalSeconds: 5}, {Mode: Inventory, Required: true, IntervalSeconds: 5}} {
			initial.Settings.Policies["test"] = p
			Expect(c.Configure(initial.Settings, initial.Revision)).To(HaveOccurred())
		}
		Expect(c.Status().Settings.Policies["test"].Mode).To(Equal(Full))
		enable()
		Expect(c.Configure(initial.Settings, initial.Revision)).To(MatchError(ErrConflict))
		_, err := c.History(ctx, "../")
		Expect(err).To(MatchError(ErrInvalid))
	})
	It("preserves the first failure across retries and restarts, gates all new writes and recovers", func() {
		enable()
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(c.Blocked()).To(BeFalse())
		now = now.Add(5 * time.Second)
		peer.rejectPoints = true
		Expect(c.Sync(ctx)).To(HaveOccurred())
		Expect(c.Status().Datasets[0].LastError).To(Equal("replication failed"))
		b, err := os.ReadFile(c.path)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(b)).NotTo(ContainSubstring("private DSN"))
		now = now.Add(7 * time.Second)
		Expect(c.Sync(ctx)).To(HaveOccurred())
		Expect(c.Blocked()).To(BeFalse())
		open()
		now = now.Add(time.Second)
		Expect(c.Status().WriteBlocked).To(BeTrue())
		peer.rejectPoints = false
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(c.Blocked()).To(BeFalse())
		Expect(c.Status().Datasets[0].LastError).To(BeEmpty())
	})
	It("does not report success if the receiver cannot publish the set", func() {
		enable()
		peer.rejectSets = true
		Expect(c.Sync(ctx)).To(HaveOccurred())
		now = now.Add(8 * time.Second)
		Expect(c.Blocked()).To(BeTrue())
		Expect(c.Status().Error).NotTo(BeEmpty())
		peer.rejectSets = false
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(c.Blocked()).To(BeFalse())
		Expect(c.Status().Error).To(BeEmpty())
	})
	It("keeps a missing provider visible until explicitly retired, and excludes retired points from default recovery", func() {
		other := testTree(GinkgoT().TempDir())
		other.Info.ID = "other"
		other.Roots[0].Prefix = "secondary"
		providers = append(providers, other)
		enable()
		Expect(c.Sync(ctx)).To(Succeed())
		old, err := store.Current(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(old.Points).To(HaveLen(2))
		providers = []Provider{other}
		Expect(c.Sync(ctx)).To(MatchError(ContainSubstring(fs.ErrNotExist.Error())))
		now = now.Add(9 * time.Second)
		Expect(c.Blocked()).To(BeTrue())
		change(func(s *Settings) {
			p := s.Policies["test"]
			p.Required = false
			p.Mode = Off
			s.Policies["test"] = p
		})
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(c.Blocked()).To(BeFalse())
		active, err := store.Current(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(active.Points).To(HaveLen(1))
		Expect(active.Points).To(HaveKey("other"))
		dst := filepath.Join(GinkgoT().TempDir(), "drill")
		Expect(store.Restore(ctx, dst, nil)).To(Succeed())
		Expect(filepath.Join(dst, "data/greeting")).NotTo(BeAnExistingFile())
		Expect(store.History(ctx, "test")).To(HaveLen(1))
	})
	It("does not publish an incomplete first set and never retires data on discovery failure", func() {
		enable()
		peer.rejectPoints = true
		Expect(c.Sync(ctx)).To(HaveOccurred())
		_, err := store.Current(ctx)
		Expect(err).To(MatchError(ErrMissing))
		peer.rejectPoints = false
		Expect(c.Sync(ctx)).To(Succeed())
		first, err := store.Current(ctx)
		Expect(err).NotTo(HaveOccurred())
		discoveryErr = fs.ErrPermission
		Expect(c.Sync(ctx)).To(HaveOccurred())
		now = now.Add(20 * time.Second)
		Expect(c.Blocked()).To(BeTrue())
		Expect(store.Current(ctx)).To(Equal(first))
		discoveryErr = nil
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(c.Blocked()).To(BeFalse())
	})
	It("ignores optional failures for admission, and immediate protection releases after the first copy", func() {
		enable()
		change(func(s *Settings) { s.GraceSeconds = 0 })
		Expect(c.Blocked()).To(BeTrue())
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(c.Blocked()).To(BeFalse())
		change(func(s *Settings) { p := s.Policies["test"]; p.Required = false; s.Policies["test"] = p })
		peer.rejectPoints = true
		Expect(c.Sync(ctx)).To(HaveOccurred())
		now = now.Add(time.Hour)
		Expect(c.Blocked()).To(BeFalse())
	})
	It("runs provider callbacks, checks unchanged points remotely, and stops its background work", func() {
		source := &signalledSource{Tree: tree, notify: make(chan struct{}, 3)}
		providers = []Provider{source}
		open()
		enable()
		run, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); c.Run(run) }()
		DeferCleanup(func() { cancel(); Eventually(done, 3*time.Second).Should(BeClosed()) })
		Eventually(func() int { h, _ := store.History(ctx, "test"); return len(h) }, 4*time.Second).Should(Equal(1))
		Eventually(func() bool { return c.Status().Datasets[0].Running }).Should(BeFalse())
		source.notify <- struct{}{}
		time.Sleep(100 * time.Millisecond)
		Expect(source.runs.Load()).To(Equal(int64(1)))
		writeTest(filepath.Join(src, "greeting"), []byte("changed"))
		source.notify <- struct{}{}
		Eventually(func() int { h, _ := store.History(ctx, "test"); return len(h) }, 4*time.Second).Should(Equal(2))
		Expect(c.Trigger("verify")).To(Succeed())
		Eventually(source.runs.Load, 4*time.Second).Should(BeNumerically(">=", 3))
	})
	It("rejects corrupt saved policy instead of reverting to an unprotected default", func() {
		writeTest(c.path, []byte(strings.Repeat("broken", 3)))
		_, err := New(state, peer, c.discover)
		Expect(err).To(HaveOccurred())
	})

	It("does not release admission between the first receipt and activation, including across restart", func() {
		enable()
		change(func(s *Settings) { s.GraceSeconds = 0 })
		for _, run := range c.jobs("sync") {
			Expect(run(ctx)).To(Succeed())
		}
		Expect(c.Status().Datasets[0].Receipt).NotTo(BeNil())
		Expect(c.Blocked()).To(BeTrue())
		open()
		Expect(c.Blocked()).To(BeTrue())
		Expect(c.publishSet(ctx)).To(Succeed())
		Expect(c.Blocked()).To(BeFalse())
	})
	It("retains the previous offline set after any copy fails, including an optional dataset", func() {
		second := testTree(GinkgoT().TempDir())
		second.Info.ID = "second"
		second.Roots[0].Prefix = "optional"
		providers = append(providers, second)
		enable()
		Expect(c.Sync(ctx)).To(Succeed())
		active, err := store.Current(ctx)
		Expect(err).NotTo(HaveOccurred())
		writeTest(filepath.Join(src, "greeting"), []byte("updated"))
		writeTest(filepath.Join(second.Roots[0].Dir, "invalid.json"), []byte("not JSON"))
		Expect(c.Sync(ctx)).To(HaveOccurred())
		Expect(store.Current(ctx)).To(Equal(active))
		Expect(store.Latest(ctx, "test")).NotTo(HaveField("ID", active.Points["test"]))
		writeTest(filepath.Join(second.Roots[0].Dir, "invalid.json"), []byte("{}"))
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(store.Current(ctx)).NotTo(Equal(active))
	})
	It("keeps an opt-out across removal, partial policy edits, discovery of children and restart", func() {
		enable()
		change(func(s *Settings) { s.Policies["test"] = Policy{Mode: Off, IntervalSeconds: 10} })
		providers = nil
		Expect(c.refresh(ctx)).To(Succeed())
		change(func(s *Settings) { delete(s.Policies, "test") })
		child := testTree(GinkgoT().TempDir())
		child.Info.ID = "child"
		child.Info.Dependencies = []string{"test"}
		grandchild := testTree(GinkgoT().TempDir())
		grandchild.Info.ID = "company"
		grandchild.Info.Dependencies = []string{"child"}
		providers = []Provider{grandchild, child, tree}
		open()
		Expect(c.Status().Datasets).To(HaveLen(3))
		for _, p := range c.Status().Settings.Policies {
			Expect(p.Mode).To(Equal(Off))
		}
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(store.History(ctx, "")).To(BeEmpty())
		child.Info.Dependencies = []string{"company"}
		Expect(c.refresh(ctx)).To(HaveOccurred())
	})
	It("does not replace the previous complete set while its only optional copy is starting", func() {
		enable()
		Expect(c.Sync(ctx)).To(Succeed())
		first, err := store.Current(ctx)
		Expect(err).NotTo(HaveOccurred())
		change(func(s *Settings) {
			s.Policies["test"] = Policy{Mode: Selected, Paths: []string{"greeting"}, IntervalSeconds: 1}
		})
		Expect(c.publishSet(ctx)).To(Succeed())
		Expect(store.Current(ctx)).To(Equal(first))
		peer.rejectSets = true
		Expect(c.Sync(ctx)).To(HaveOccurred())
		now = now.Add(time.Hour)
		Expect(c.Blocked()).To(BeFalse())
	})
	It("validates saved time limits even if the file is syntactically correct", func() {
		c.state.Settings.GraceSeconds = -1
		Expect(c.save()).To(Succeed())
		_, err := New(state, store, c.discover)
		Expect(err).To(HaveOccurred())
	})
	It("removes aliases from the status snapshot", func() {
		enable()
		Expect(c.Sync(ctx)).To(Succeed())
		row := c.Status().Datasets[0]
		row.Modes[0] = "changed"
		row.Receipt.ID = "changed"
		Expect(c.Status().Datasets[0].Modes[0]).To(Equal(Off))
		Expect(c.Status().Datasets[0].Receipt.ID).NotTo(Equal("changed"))
	})

	It("preserves the discovery deadline while restarting without access to a source", func() {
		enable()
		Expect(c.Sync(ctx)).To(Succeed())
		prior, err := store.Current(ctx)
		Expect(err).NotTo(HaveOccurred())
		discoveryErr = fs.ErrPermission
		Expect(c.refresh(ctx)).To(HaveOccurred())
		now = now.Add(9 * time.Second)
		open()
		Expect(c.Blocked()).To(BeTrue())
		Expect(c.Status().Error).NotTo(BeEmpty())
		Expect(c.jobs("sync")).To(BeEmpty())
		Expect(store.Current(ctx)).To(Equal(prior))
		discoveryErr = nil
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(c.Blocked()).To(BeFalse())
		Expect(c.Status().Error).To(BeEmpty())
	})
	It("does not start change subscriptions for disabled datasets", func() {
		source := &signalledSource{Tree: tree, notify: make(chan struct{}, 1)}
		providers = []Provider{source}
		open()
		run, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); c.Run(run) }()
		DeferCleanup(func() { cancel(); Eventually(done, 3*time.Second).Should(BeClosed()) })
		source.notify <- struct{}{}
		Consistently(func() int { return len(source.notify) }, 150*time.Millisecond).Should(Equal(1))
		enable()
		Eventually(func() int { return len(source.notify) }, 3*time.Second).Should(BeZero())
		Eventually(func() bool { return !c.Status().LastActivation.IsZero() }, 3*time.Second).Should(BeTrue())
		change(func(s *Settings) { s.Enabled = false })
		Consistently(func() bool { return c.Status().Settings.Enabled }, 150*time.Millisecond).Should(BeFalse())
		source.notify <- struct{}{}
		Consistently(func() int { return len(source.notify) }, 150*time.Millisecond).Should(Equal(1))
	})

	It("requires a real external confirmation and pauses again if that standby stops reporting", func() {
		external := &testStandby{Postgres: &Postgres{Standby: "secondary"}, checkErr: context.DeadlineExceeded}
		providers = append(providers, external)
		open()
		enable()
		for _, run := range c.jobs("sync") {
			err := run(ctx)
			Expect(err == nil || errors.Is(err, context.DeadlineExceeded)).To(BeTrue())
		}
		Expect(c.publishSet(ctx)).To(Succeed())
		_, err := store.Current(ctx)
		Expect(err).To(MatchError(ErrMissing))
		now = now.Add(10 * time.Second)
		Expect(c.Blocked()).To(BeTrue())
		external.checkErr = nil
		Expect(c.Sync(ctx)).To(Succeed())
		current, err := store.Current(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(current.External).To(Equal([]string{"core.postgres"}))
		Expect(current.Points).NotTo(HaveKey("core.postgres"))
		Expect(c.Blocked()).To(BeFalse())
		external.checkErr = context.DeadlineExceeded
		Expect(c.Sync(ctx)).To(HaveOccurred())
		// Simulate another dataset successfully publishing during the outage.
		Expect(c.publishSet(ctx)).To(Succeed())
		now = now.Add(10 * time.Second)
		Expect(c.Blocked()).To(BeTrue())
		external.checkErr = nil
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(c.Blocked()).To(BeFalse())
	})
	It("reports the new selection as pending until its recovery set has been published", func() {
		enable()
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(c.Status().LastActivation).NotTo(BeZero())
		change(func(s *Settings) {
			s.Policies["test"] = Policy{Mode: Selected, Paths: []string{"greeting"}, IntervalSeconds: 1, Required: true}
		})
		Expect(c.Status().LastActivation).To(BeZero())
		Expect(c.publishSet(ctx)).To(Succeed())
		Expect(c.Status().LastActivation).To(BeZero())
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(c.Status().LastActivation).NotTo(BeZero())
	})

	It("refuses false progress from inconsistent commit, poll or verification receipts", func() {
		enable()
		peer.wrongCounts = true
		Expect(errors.Is(c.Sync(ctx), ErrCorrupt)).To(BeTrue())
		_, err := store.Current(ctx)
		Expect(err).To(MatchError(ErrMissing))
		peer.wrongCounts = false
		Expect(c.Sync(ctx)).To(Succeed())
		initial := c.Status().Datasets[0].LastSuccess
		now = now.Add(6 * time.Second)
		peer.wrongLatest = true
		jobs := c.jobs("schedule")
		Expect(jobs).To(HaveLen(1))
		Expect(jobs[0](ctx)).To(MatchError(ErrCorrupt))
		Expect(c.Status().Datasets[0].LastSuccess).To(Equal(initial))
		peer.wrongLatest = false
		peer.wrongVerify = true
		jobs = c.jobs("verify")
		Expect(jobs).To(HaveLen(1))
		Expect(jobs[0](ctx)).To(MatchError(ErrCorrupt))
		Expect(c.Status().Datasets[0].LastSuccess).To(Equal(initial))
		now = now.Add(8 * time.Second)
		Expect(c.Blocked()).To(BeTrue())
		peer.wrongVerify = false
		Expect(c.Sync(ctx)).To(Succeed())
		Expect(c.Blocked()).To(BeFalse())
	})
})
