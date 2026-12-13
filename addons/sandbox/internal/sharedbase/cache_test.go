// SPDX-License-Identifier: MIT

package sharedbase_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/sandbox/internal/sharedbase"
	"github.com/mudler/LocalAI/core/services/studio/sandbox/sbtest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// plainStore hides what a store can do besides the store itself.
type plainStore struct{ workspace.Store }

// counting counts the trees a store built, and can change the answers.
type counting struct {
	sbtest.KeyedStore
	builds *atomic.Int32
	key    func(string) string
	fail   error
}

func (c counting) MaterializeKeyed(ctx context.Context, v workspace.View, dir string) (int64, string, error) {
	c.builds.Add(1)
	if c.fail != nil {
		return 0, "", c.fail
	}
	rev, key, err := c.KeyedStore.MaterializeKeyed(ctx, v, dir)
	if c.key != nil {
		key = c.key(key)
	}
	return rev, key, err
}

var _ = Describe("Cache", func() {
	var (
		p    proj
		st   counting
		dir  string
		now  time.Time
		opts sharedbase.Options
	)
	holder := func() string { return GinkgoT().TempDir() }
	open := func() *sharedbase.Cache {
		c, err := sharedbase.Open(dir, opts)
		Expect(err).ToNot(HaveOccurred())
		return c
	}
	BeforeEach(func() {
		p = newProj("a.txt", "dir/b.txt")
		st = counting{KeyedStore: p.st, builds: &atomic.Int32{}}
		dir = filepath.Join(GinkgoT().TempDir(), "bases")
		now = time.Now()
		opts = sharedbase.Options{Now: func() time.Time { return now }}
	})

	It("builds one base for holders that start together", func() {
		c := open()
		var wg sync.WaitGroup
		got := make([]sharedbase.Base, 8)
		for i := range got {
			h := holder()
			wg.Go(func() {
				defer GinkgoRecover()
				b, err := c.Acquire(bg(), st, p.v, h, -1)
				Expect(err).ToNot(HaveOccurred())
				got[i] = b
			})
		}
		wg.Wait()
		Expect(st.builds.Load()).To(Equal(int32(1)))
		for _, b := range got {
			Expect(b).To(Equal(got[0]))
		}
		Expect(listing(got[0].Tree)).To(HaveKeyWithValue("proj/dir/b.txt", "f content of dir/b.txt"))
	})

	It("keeps a replaced base while a holder exists, and removes it after", func() {
		c := open()
		old, new := holder(), holder()
		first, err := c.Acquire(bg(), st, p.v, old, -1)
		Expect(err).ToNot(HaveOccurred())
		p.put("a.txt", "changed")
		second, err := c.Acquire(bg(), st, p.v, new, first.Rev)
		Expect(err).ToNot(HaveOccurred())
		Expect(second.Rev).To(BeNumerically(">", first.Rev))
		c.Collect()
		Expect(first.Tree).To(BeADirectory())
		// The next sandbox takes the newest.
		third, err := c.Acquire(bg(), st, p.v, holder(), -1)
		Expect(err).ToNot(HaveOccurred())
		Expect(third).To(Equal(second))
		// A holder that is destroyed needs no release.
		Expect(os.RemoveAll(old)).To(Succeed())
		c.Collect()
		Expect(first.Dir).ToNot(BeADirectory())
		Expect(second.Tree).To(BeADirectory())
	})

	It("removes a base nothing used for long, and keeps a used one", func() {
		c := open()
		used, idle := holder(), holder()
		a, err := c.Acquire(bg(), st, p.v, used, -1)
		Expect(err).ToNot(HaveOccurred())
		c.Release(a.Dir, used)
		c.Collect()
		Expect(a.Tree).To(BeADirectory(), "the newest base waits for the next sandbox")
		now = now.Add(sharedbase.DefaultMaxIdle + time.Minute)
		c.Collect()
		Expect(a.Dir).ToNot(BeADirectory())
		b, err := c.Acquire(bg(), st, p.v, idle, -1)
		Expect(err).ToNot(HaveOccurred())
		now = now.Add(100 * sharedbase.DefaultMaxIdle)
		c.Collect()
		Expect(b.Tree).To(BeADirectory())
	})

	// oneBase is a bound that fits one base of p and not two.
	oneBase := func() int64 {
		c, err := sharedbase.Open(filepath.Join(GinkgoT().TempDir(), "probe"), sharedbase.Options{})
		Expect(err).ToNot(HaveOccurred())
		b, err := c.Acquire(bg(), p.st, p.v, holder(), -1)
		Expect(err).ToNot(HaveOccurred())
		return b.Bytes + b.Bytes/2
	}

	It("publishes no base that would pass the bound, and does not build it again", func() {
		opts.MaxBytes = 1
		c := open()
		for range 2 {
			_, err := c.Acquire(bg(), st, p.v, holder(), -1)
			Expect(err).To(MatchError(sharedbase.ErrFull))
		}
		Expect(st.builds.Load()).To(Equal(int32(1)))
		left, err := os.ReadDir(dir)
		Expect(err).ToNot(HaveOccurred())
		Expect(left).To(BeEmpty())
	})

	It("keeps builds that run together within the bound", func() {
		opts.MaxBytes = oneBase()
		other, err := p.st.View(bg(), sbtest.Admin, []workspace.MountRequest{{Path: "/proj", At: "other", Mode: workspace.ModeRead}})
		Expect(err).ToNot(HaveOccurred())
		c := open()
		views := []workspace.View{p.v, other}
		errs := make([]error, len(views))
		holders := []string{holder(), holder()}
		var wg sync.WaitGroup
		for i := range views {
			wg.Go(func() {
				defer GinkgoRecover()
				_, errs[i] = c.Acquire(bg(), st, views[i], holders[i], -1)
			})
		}
		wg.Wait()
		Expect(errs).To(ContainElement(BeNil()))
		Expect(errs).To(ContainElement(MatchError(sharedbase.ErrFull)))
	})

	It("removes the bases of before a purge, once nothing uses them", func() {
		c := open()
		used, idle, elsewhere := holder(), holder(), holder()
		held, err := c.Acquire(bg(), st, p.v, used, -1)
		Expect(err).ToNot(HaveOccurred())
		p.put("dir/b.txt", "changed")
		free, err := c.Acquire(bg(), st, p.v, idle, held.Rev)
		Expect(err).ToNot(HaveOccurred())
		c.Release(free.Dir, idle)
		sub, err := p.st.View(bg(), sbtest.Admin, []workspace.MountRequest{{Path: "/proj/dir", At: "dir", Mode: workspace.ModeRead}})
		Expect(err).ToNot(HaveOccurred())
		other, err := c.Acquire(bg(), st, sub, elsewhere, -1)
		Expect(err).ToNot(HaveOccurred())
		c.Release(other.Dir, elsewhere)
		Expect(free.Tree).To(BeADirectory())

		p.rm("a.txt")
		_, err = p.st.DeltaStore.(workspace.Purger).PurgeAll(bg(), sbtest.Admin, "/proj", false)
		Expect(err).ToNot(HaveOccurred())
		now, err := p.st.View(bg(), sbtest.Admin, []workspace.MountRequest{{Path: "/proj", At: "proj", Mode: workspace.ModeWrite}})
		Expect(err).ToNot(HaveOccurred())
		after, err := c.Acquire(bg(), st, now, holder(), -1)
		Expect(err).ToNot(HaveOccurred())
		Expect(after.Dir).ToNot(Equal(held.Dir))
		Expect(listing(after.Tree)).ToNot(HaveKey("proj/a.txt"))
		Expect(free.Dir).ToNot(BeADirectory())
		Expect(other.Tree).To(BeADirectory(), "the purged file was never in this view")
		Expect(held.Tree).To(BeADirectory(), "a sandbox uses it")
		c.Release(held.Dir, used)
		Expect(held.Dir).ToNot(BeADirectory())
	})

	It("removes old bases on its own, with no sandbox asking", func() {
		var late atomic.Bool
		opts.Now = func() time.Time {
			if late.Load() {
				return now.Add(2 * sharedbase.DefaultMaxIdle)
			}
			return now
		}
		opts.SweepEvery = 10 * time.Millisecond
		c := open()
		defer c.Close()
		h := holder()
		b, err := c.Acquire(bg(), st, p.v, h, -1)
		Expect(err).ToNot(HaveOccurred())
		c.Release(b.Dir, h)
		Expect(b.Tree).To(BeADirectory())
		late.Store(true)
		Eventually(func() error { _, err := os.Stat(b.Dir); return err }).Should(MatchError(os.ErrNotExist))
	})

	It("builds nothing when the bases in use reach the bound", func() {
		opts.MaxBytes = oneBase()
		c := open()
		h := holder()
		first, err := c.Acquire(bg(), st, p.v, h, -1)
		Expect(err).ToNot(HaveOccurred())
		p.put("a.txt", "changed")
		_, err = c.Acquire(bg(), st, p.v, holder(), first.Rev)
		Expect(err).To(MatchError(sharedbase.ErrFull))
		Expect(first.Tree).To(BeADirectory())
		// Over the bound, a base goes as soon as nothing uses it.
		c.Release(first.Dir, h)
		c.Collect()
		Expect(first.Tree).To(BeADirectory())
	})

	It("keeps after a restart only what a holder references", func() {
		c := open()
		used, gone := holder(), holder()
		a, err := c.Acquire(bg(), st, p.v, used, -1)
		Expect(err).ToNot(HaveOccurred())
		p.put("a.txt", "changed")
		b, err := c.Acquire(bg(), st, p.v, gone, a.Rev)
		Expect(err).ToNot(HaveOccurred())
		Expect(os.Mkdir(filepath.Join(dir, "tmp-half"), 0o700)).To(Succeed())
		Expect(os.RemoveAll(gone)).To(Succeed())
		open()
		Expect(a.Tree).To(BeADirectory())
		Expect(b.Dir).ToNot(BeADirectory())
		Expect(filepath.Join(dir, "tmp-half")).ToNot(BeADirectory())
	})

	DescribeTable("builds no base it cannot file under the right key",
		func(change func(*counting), want error) {
			c := open()
			change(&st)
			_, err := c.Acquire(bg(), st, p.v, holder(), -1)
			Expect(err).To(HaveOccurred())
			if want != nil {
				Expect(err).To(MatchError(want))
			}
			left, err := os.ReadDir(dir)
			Expect(err).ToNot(HaveOccurred())
			Expect(left).To(BeEmpty())
		},
		Entry("the view changed while it was built", func(c *counting) {
			c.key = func(string) string { return strings.Repeat("0", 64) }
		}, nil),
		Entry("the build fails", func(c *counting) { c.fail = os.ErrPermission }, os.ErrPermission),
	)

	It("does not share through a store without view keys", func() {
		_, err := open().Acquire(bg(), plainStore{p.st}, p.v, holder(), -1)
		Expect(err).To(MatchError(sharedbase.ErrNotShareable))
	})

	It("never uses a key as a path", func() {
		bad := badKey{p.st}
		_, err := open().Acquire(bg(), bad, p.v, holder(), -1)
		Expect(err).To(MatchError(sharedbase.ErrNotShareable))
	})
})

type badKey struct{ sbtest.KeyedStore }

func (badKey) ViewKey(context.Context, workspace.View) (string, error) { return "../../etc", nil }
