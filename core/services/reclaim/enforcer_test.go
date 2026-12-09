package reclaim_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/reclaim"
)

type fakeSource struct {
	mu       sync.Mutex
	interval time.Duration
	cats     map[reclaim.Category]reclaim.Settings
}

func (f *fakeSource) Interval() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.interval
}

func (f *fakeSource) Settings(c reclaim.Category) reclaim.Settings {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cats[c]
}

func (f *fakeSource) set(c reclaim.Category, s reclaim.Settings) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cats[c] = s
}

type fakeCollector struct {
	cat     reclaim.Category
	mu      sync.Mutex
	items   []reclaim.Item
	deleted []string
	failOn  string
	onDel   func()
	listed  int
}

func (f *fakeCollector) Category() reclaim.Category { return f.cat }
func (f *fakeCollector) DiskPath() string           { return "/disk" }
func (f *fakeCollector) Items(context.Context) ([]reclaim.Item, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listed++
	return append([]reclaim.Item(nil), f.items...), nil
}

func (f *fakeCollector) Delete(_ context.Context, it reclaim.Item) error {
	if f.onDel != nil {
		f.onDel()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if it.ID == f.failOn {
		return errors.New("disk on fire")
	}
	f.deleted = append(f.deleted, it.ID)
	for i, x := range f.items {
		if x.ID == it.ID {
			f.items = append(f.items[:i], f.items[i+1:]...)
			break
		}
	}
	return nil
}

func (f *fakeCollector) deletedIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.deleted...)
}

var _ = Describe("Enforcer", func() {
	var (
		base = time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
		src  *fakeSource
		col  *fakeCollector
		enf  *reclaim.Enforcer
		ctx  = context.Background()
		free int64
	)

	item := func(id string, size int64, ageHours int, protected bool) reclaim.Item {
		return reclaim.Item{ID: id, Size: size, LastUsed: base.Add(-time.Duration(ageHours) * time.Hour), Protected: protected}
	}

	BeforeEach(func() {
		free = 1000
		src = &fakeSource{interval: time.Minute, cats: map[reclaim.Category]reclaim.Settings{
			reclaim.CategoryModels: {Enabled: true, MaxSize: "100", MinFree: "0"},
		}}
		col = &fakeCollector{cat: reclaim.CategoryModels, items: []reclaim.Item{
			item("old", 60, 30, false),
			item("mid", 40, 20, false),
			item("new", 50, 10, false),
		}}
		enf = reclaim.NewEnforcer(src,
			reclaim.WithClock(func() time.Time { return base }),
			reclaim.WithDiskStat(func(string) (int64, int64, error) { return free, 10000, nil }))
		enf.Register(col)
	})

	Describe("a category that is switched off", func() {
		It("does not list items or read the disk", func() {
			src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: false, MaxSize: "100"})
			statCalls := 0
			enf = reclaim.NewEnforcer(src, reclaim.WithClock(func() time.Time { return base }),
				reclaim.WithDiskStat(func(string) (int64, int64, error) { statCalls++; return 0, 0, errors.New("statfs failed") }))
			enf.Register(col)

			res, err := enf.Reclaim(ctx, reclaim.CategoryModels, 500)
			Expect(err).ToNot(HaveOccurred())
			Expect(res.Enabled).To(BeFalse())
			Expect(res.Deleted).To(BeEmpty())
			Expect(col.listed).To(BeZero())
			Expect(statCalls).To(BeZero())
			Expect(enf.Enabled(reclaim.CategoryModels)).To(BeFalse())
		})

		It("does not fail on a bad setting", func() {
			src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: false, MaxSize: "lots"})
			_, err := enf.Reclaim(ctx, reclaim.CategoryModels, 10)
			Expect(err).ToNot(HaveOccurred())
			Expect(col.listed).To(BeZero())
		})
	})

	It("counts shared bytes once in the space used", func() {
		shared := []reclaim.SharedPart{{Key: "w.gguf", Size: 30}}
		a, b := item("a", 10, 30, false), item("b", 10, 20, false)
		a.Shared, b.Shared = shared, shared
		col.items = []reclaim.Item{a, b}
		rep, err := enf.Plan(ctx, reclaim.CategoryModels, 0)
		Expect(err).ToNot(HaveOccurred())
		Expect(rep.Used).To(Equal(int64(50))) // 10 + 10 + 30, not 10 + 10 + 60
	})

	Describe("a write that can never fit", func() {
		It("fails at once when it is larger than the cap, and deletes nothing", func() {
			res, err := enf.Reclaim(ctx, reclaim.CategoryModels, 101)
			var le *reclaim.StorageLimitError
			Expect(errors.As(err, &le)).To(BeTrue())
			Expect(le.LimitKind).To(Equal("max_size"))
			Expect(le.Limit).To(Equal(int64(100)))
			Expect(le.Needed).To(Equal(int64(101)))
			Expect(le.Shortfall).To(Equal(int64(1)))
			Expect(le.Error()).To(ContainSubstring("storage limit of models"))
			Expect(res.Plan.Evict).To(BeEmpty())
			Expect(col.deletedIDs()).To(BeEmpty())
		})

		It("fails at once when it is larger than the disk, and deletes nothing", func() {
			// The cap is above the disk size, so only the disk can refuse.
			src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MaxSize: "50000", MinFree: "0"})
			_, err := enf.Reclaim(ctx, reclaim.CategoryModels, 10001) // the disk has 10000
			var le *reclaim.StorageLimitError
			Expect(errors.As(err, &le)).To(BeTrue())
			Expect(le.LimitKind).To(Equal("disk_total"))
			Expect(le.Limit).To(Equal(int64(10000)))
			Expect(col.deletedIDs()).To(BeEmpty())
		})

		It("does not wrap around for a size near the largest number", func() {
			_, err := enf.Reclaim(ctx, reclaim.CategoryModels, math.MaxInt64)
			var le *reclaim.StorageLimitError
			Expect(errors.As(err, &le)).To(BeTrue())
			Expect(col.deletedIDs()).To(BeEmpty())
		})
	})

	It("warns once when the disk reports a total of 0 and min_free is a percentage", func() {
		var warnings []string
		src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: false, MinFree: "10%"})
		enf = reclaim.NewEnforcer(src, reclaim.WithClock(func() time.Time { return base }),
			reclaim.WithDiskStat(func(string) (int64, int64, error) { return 0, 0, nil }),
			reclaim.WithWarn(func(msg string, _ ...any) { warnings = append(warnings, msg) }))
		enf.Register(col)

		_, err := enf.Plan(ctx, reclaim.CategoryModels, 0)
		Expect(err).ToNot(HaveOccurred())
		_, err = enf.Plan(ctx, reclaim.CategoryModels, 0)
		Expect(err).ToNot(HaveOccurred())
		Expect(warnings).To(HaveLen(1))
		Expect(warnings[0]).To(ContainSubstring("total size of 0"))
	})

	It("plans what the planner plans and deletes nothing", func() {
		rep, err := enf.Plan(ctx, reclaim.CategoryModels, 0)
		Expect(err).ToNot(HaveOccurred())

		want, err := reclaim.BuildPlan(reclaim.Input{
			Items: col.items, Limits: reclaim.Limits{MaxSize: 100}, Used: -1,
			DiskFree: 1000, DiskTotal: 10000, Now: base,
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(rep.Plan.IDs()).To(Equal(want.IDs()))
		Expect(rep.Plan.IDs()).To(Equal([]string{"old"}))
		Expect(rep.Used).To(Equal(int64(150)))
		Expect(rep.DiskFree).To(Equal(int64(1000)))
		Expect(rep.DiskTotal).To(Equal(int64(10000)))
		Expect(col.deletedIDs()).To(BeEmpty())
		Expect(enf.Recent()).To(BeEmpty())
	})

	It("makes room for an incoming write", func() {
		res, err := enf.Reclaim(ctx, reclaim.CategoryModels, 40)
		Expect(err).ToNot(HaveOccurred())
		// 150 + 40 - 100 = 90 to free: old (60) then mid (40).
		Expect(col.deletedIDs()).To(Equal([]string{"old", "mid"}))
		Expect(res.BytesFreed).To(Equal(int64(100)))
		Expect(res.Deleted).To(HaveLen(2))
	})

	It("records one event per deletion, newest first", func() {
		_, err := enf.Reclaim(ctx, reclaim.CategoryModels, 40)
		Expect(err).ToNot(HaveOccurred())
		ev := enf.Recent()
		Expect(ev).To(HaveLen(2))
		Expect(ev[0].Item.ID).To(Equal("mid"))
		Expect(ev[1].Item.ID).To(Equal("old"))
		Expect(ev[1].Reason).To(Equal(reclaim.ReasonSizeCap))
		Expect(ev[1].Category).To(Equal(reclaim.CategoryModels))
		Expect(ev[1].Time).To(Equal(base))
	})

	It("deletes nothing and returns a typed error when the plan is not sufficient", func() {
		col.items = []reclaim.Item{item("busy", 90, 30, true), item("a", 5, 20, false)}
		res, err := enf.Reclaim(ctx, reclaim.CategoryModels, 30)

		var le *reclaim.StorageLimitError
		Expect(errors.As(err, &le)).To(BeTrue())
		Expect(le.Category).To(Equal(reclaim.CategoryModels))
		Expect(le.Needed).To(Equal(int64(30)))
		Expect(le.LimitKind).To(Equal("max_size"))
		Expect(le.Limit).To(Equal(int64(100)))
		Expect(le.Shortfall).To(Equal(int64(20))) // 95 + 30 - 100 = 25, minus 5 freeable
		Expect(le.Freeable).To(Equal(int64(5)))
		Expect(col.deletedIDs()).To(BeEmpty())
		Expect(res.Deleted).To(BeEmpty())
		Expect(enf.Recent()).To(BeEmpty())
	})

	It("reports the free-space floor when that is what fails", func() {
		src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MinFree: "500"})
		free = 100
		col.items = []reclaim.Item{item("busy", 90, 30, true)}
		_, err := enf.Reclaim(ctx, reclaim.CategoryModels, 0)
		var le *reclaim.StorageLimitError
		Expect(errors.As(err, &le)).To(BeTrue())
		Expect(le.LimitKind).To(Equal("min_free"))
		Expect(le.Limit).To(Equal(int64(500)))
		Expect(le.Shortfall).To(Equal(int64(400)))
	})

	It("never deletes a protected item", func() {
		col.items = []reclaim.Item{item("loaded", 80, 90, true), item("a", 60, 20, false)}
		res, err := enf.Reclaim(ctx, reclaim.CategoryModels, 0)
		Expect(err).ToNot(HaveOccurred())
		Expect(col.deletedIDs()).To(Equal([]string{"a"}))
		Expect(res.Protected).To(HaveLen(1))
		Expect(res.Protected[0].ID).To(Equal("loaded"))
	})

	It("never touches a category that is not enabled", func() {
		src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: false, MaxSize: "10"})
		res, err := enf.Reclaim(ctx, reclaim.CategoryModels, 1000)
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Enabled).To(BeFalse())
		Expect(col.deletedIDs()).To(BeEmpty())

		enf.RunOnce(ctx)
		Expect(col.deletedIDs()).To(BeEmpty())
	})

	It("deletes nothing when no limit is set", func() {
		src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MinFree: "0"})
		_, err := enf.Reclaim(ctx, reclaim.CategoryModels, 0)
		Expect(err).ToNot(HaveOccurred())
		Expect(col.deletedIDs()).To(BeEmpty())
	})

	It("applies a settings change on the next call", func() {
		rep, err := enf.Plan(ctx, reclaim.CategoryModels, 0)
		Expect(err).ToNot(HaveOccurred())
		Expect(rep.Plan.IDs()).To(Equal([]string{"old"}))

		src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MaxSize: "1000", MinFree: "0"})
		rep, err = enf.Plan(ctx, reclaim.CategoryModels, 0)
		Expect(err).ToNot(HaveOccurred())
		Expect(rep.Plan.Evict).To(BeEmpty())

		src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MaxSize: "50", MinFree: "0"})
		_, err = enf.Reclaim(ctx, reclaim.CategoryModels, 0)
		Expect(err).ToNot(HaveOccurred())
		Expect(col.deletedIDs()).To(Equal([]string{"old", "mid"}))
	})

	It("applies the time to live when the timer runs", func() {
		src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, TTL: "25h", MinFree: "0"})
		enf.RunOnce(ctx)
		Expect(col.deletedIDs()).To(Equal([]string{"old"}))
		Expect(enf.Recent()[0].Reason).To(Equal(reclaim.ReasonTTL))
	})

	Describe("an insufficient plan", func() {
		BeforeEach(func() {
			// A protected item keeps the category over its cap, so no plan can
			// meet it. "stale" is past the time to live and independent of it.
			src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MaxSize: "50", TTL: "25h", MinFree: "0"})
			col.items = []reclaim.Item{item("busy", 90, 5, true), item("stale", 5, 30, false), item("fresh", 5, 2, false)}
		})

		It("still deletes the items past their time to live on the timer", func() {
			enf.RunOnce(ctx)
			Expect(col.deletedIDs()).To(Equal([]string{"stale"}))
			Expect(enf.Recent()[0].Reason).To(Equal(reclaim.ReasonTTL))
		})

		It("deletes nothing for a write, as before", func() {
			_, err := enf.Reclaim(ctx, reclaim.CategoryModels, 10)
			var le *reclaim.StorageLimitError
			Expect(errors.As(err, &le)).To(BeTrue())
			Expect(col.deletedIDs()).To(BeEmpty())
		})
	})

	It("rejects settings that do not validate", func() {
		src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MaxSize: "lots"})
		_, err := enf.Reclaim(ctx, reclaim.CategoryModels, 0)
		Expect(err).To(HaveOccurred())
		Expect(col.deletedIDs()).To(BeEmpty())
	})

	It("fails for a category without a collector", func() {
		_, err := enf.Reclaim(ctx, reclaim.CategoryOutputs, 0)
		Expect(err).To(MatchError(reclaim.ErrNoCollector))
	})

	It("keeps going after one delete fails and reports it", func() {
		col.failOn = "old"
		src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MaxSize: "10", MinFree: "0"})
		res, err := enf.Reclaim(ctx, reclaim.CategoryModels, 0)
		Expect(err).To(HaveOccurred())
		Expect(res.Failed).To(HaveLen(1))
		Expect(col.deletedIDs()).To(Equal([]string{"mid", "new"}))
	})

	It("keeps only the last 100 events", func() {
		var items []reclaim.Item
		for i := range 130 {
			items = append(items, item(fmt.Sprintf("i%03d", i), 1, 200-i, false))
		}
		col.items = items
		src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MaxSize: "10", MinFree: "0"})
		_, err := enf.Reclaim(ctx, reclaim.CategoryModels, 0)
		Expect(err).ToNot(HaveOccurred())
		ev := enf.Recent()
		Expect(ev).To(HaveLen(reclaim.RecentEvents))
		Expect(ev[0].Item.ID).To(Equal("i119")) // 120 deletions: i000 to i119
		Expect(ev[len(ev)-1].Item.ID).To(Equal("i020"))
	})

	It("runs one reclaim of a category at a time", func() {
		var mu sync.Mutex
		active, peak := 0, 0
		col.onDel = func() {
			mu.Lock()
			active++
			peak = max(peak, active)
			mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			active--
			mu.Unlock()
		}
		src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MaxSize: "10", MinFree: "0"})
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer GinkgoRecover()
				_, err := enf.Reclaim(ctx, reclaim.CategoryModels, 0)
				Expect(err).ToNot(HaveOccurred())
			}()
		}
		wg.Wait()
		Expect(peak).To(Equal(1))
		Expect(col.deletedIDs()).To(HaveLen(3)) // each item once
	})

	It("lets the timer skip a category that is busy", func() {
		entered := make(chan struct{})
		release := make(chan struct{})
		col.onDel = func() {
			close(entered)
			<-release
			col.onDel = nil
		}
		src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MaxSize: "10", MinFree: "0"})
		done := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(done)
			_, err := enf.Reclaim(ctx, reclaim.CategoryModels, 0)
			Expect(err).ToNot(HaveOccurred())
		}()
		<-entered
		enf.RunOnce(ctx) // returns at once, does not wait or delete
		close(release)
		<-done
		Expect(col.deletedIDs()).To(HaveLen(3))
	})

	It("stops waiting for the slot when the context ends", func() {
		entered := make(chan struct{})
		release := make(chan struct{})
		col.onDel = func() {
			close(entered)
			<-release
			col.onDel = nil
		}
		src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MaxSize: "10", MinFree: "0"})
		done := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(done)
			_, _ = enf.Reclaim(ctx, reclaim.CategoryModels, 0)
		}()
		<-entered
		cctx, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
		defer cancel()
		_, err := enf.Reclaim(cctx, reclaim.CategoryModels, 0)
		Expect(err).To(MatchError(context.DeadlineExceeded))
		close(release)
		<-done
	})

	It("runs the background loop at the interval of the settings", func() {
		src.interval = 20 * time.Millisecond
		src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MaxSize: "10", MinFree: "0"})
		enf.Start(ctx)
		defer enf.Stop()
		Eventually(col.deletedIDs, 2*time.Second, 10*time.Millisecond).Should(HaveLen(3))
	})

	It("applies a changed interval at once, not after the old one", func() {
		src.interval = time.Hour
		src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MaxSize: "10", MinFree: "0"})
		enf = reclaim.NewEnforcer(src, reclaim.WithClock(func() time.Time { return base }),
			reclaim.WithDiskStat(func(string) (int64, int64, error) { return free, 10000, nil }),
			reclaim.WithIntervalPoll(5*time.Millisecond))
		enf.Register(col)
		enf.Start(ctx)
		defer enf.Stop()
		Consistently(col.deletedIDs, 100*time.Millisecond, 10*time.Millisecond).Should(BeEmpty())

		src.mu.Lock()
		src.interval = 20 * time.Millisecond
		src.mu.Unlock()
		Eventually(col.deletedIDs, 2*time.Second, 10*time.Millisecond).Should(HaveLen(3))
	})

	It("stops the loop", func() {
		src.interval = 10 * time.Millisecond
		enf.Start(ctx)
		enf.Stop()
		enf.Stop() // safe twice
		src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MaxSize: "10", MinFree: "0"})
		Consistently(col.deletedIDs, 100*time.Millisecond, 10*time.Millisecond).Should(BeEmpty())
	})
})
