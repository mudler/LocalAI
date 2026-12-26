package promptcache_test

import (
	"os"
	"path/filepath"
	"runtime"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/pkg/promptcache"
)

const gib = uint64(1) << 30

// fakeStats gives fixed numbers per path prefix; free follows the files the
// janitor deletes under the cache root, like a real disk.
type fakeStats struct {
	root      string
	total     uint64
	baseFree  uint64 // free space with an empty cache
	rootDev   uint64
	modelsDev uint64
}

func (f *fakeStats) Stat(path string) (promptcache.FSStats, error) {
	u, _ := promptcache.NewDiskStore(f.root).Stat(ctx)
	dev := f.rootDev
	if filepath.Base(path) == "models" {
		dev = f.modelsDev
	}
	return promptcache.FSStats{Free: f.baseFree - uint64(u.Bytes), Total: f.total, Device: dev}, nil
}

var _ = Describe("the free-space watermarks", func() {
	It("clamps 15% of the disk between 10 GiB and 50 GiB, and 5% of the disk to at most 10 GiB", func() {
		Expect(promptcache.LowWatermark(1000 * gib)).To(Equal(50 * gib))
		Expect(promptcache.LowWatermark(1900*gib)).To(Equal(50*gib), "a 1.9 TB disk no longer asks for 285 GiB")
		Expect(promptcache.LowWatermark(200 * gib)).To(Equal(30 * gib))
		Expect(promptcache.LowWatermark(20 * gib)).To(Equal(10 * gib))
		Expect(promptcache.CriticalWatermark(1000 * gib)).To(Equal(10 * gib))
		Expect(promptcache.CriticalWatermark(100 * gib)).To(Equal(5 * gib))
		Expect(promptcache.CriticalWatermark(20 * gib)).To(Equal(20 * gib / 100 * 5))
	})

	It("keeps the critical watermark under the low one whatever the disk", func() {
		for _, total := range []uint64{gib, 10 * gib, 40 * gib, 200 * gib, 5000 * gib} {
			low, critical := promptcache.Watermarks(total, 0, 0)
			Expect(critical).To(BeNumerically("<=", low), "disk of %d GiB", total/gib)
			Expect(low).To(BeNumerically("<=", 50*gib))
		}
	})

	It("takes overrides of the watermarks, the critical one never above the low one", func() {
		low, critical := promptcache.Watermarks(1000*gib, 2*gib, 0)
		Expect(low).To(Equal(2 * gib))
		Expect(critical).To(Equal(2*gib), "5% of 1000 GiB is clamped to the low watermark")
		low, critical = promptcache.Watermarks(1000*gib, 0, gib)
		Expect(low).To(Equal(50 * gib))
		Expect(critical).To(Equal(gib))
	})

	var (
		root string
		fs   *fakeStats
		j    *promptcache.Janitor
	)
	clock := func() time.Time { return now }

	BeforeEach(func() {
		root = filepath.Join(GinkgoT().TempDir(), "prompt-cache")
		Expect(os.MkdirAll(root, 0o700)).To(Succeed())
		// A 100 GiB disk: low watermark 15 GiB, critical 5 GiB.
		fs = &fakeStats{root: root, total: 100 * gib, rootDev: 1, modelsDev: 2}
		j = &promptcache.Janitor{Root: root, Stats: fs}
	})

	It("is on with room on the disk, and the effective cap is the configured cap", func() {
		fs.baseFree = 50 * gib
		st, err := j.Sweep(ctx, promptcache.Policy{MaxBytes: 1 << 30, Now: clock})
		Expect(err).ToNot(HaveOccurred())
		Expect(st.State).To(Equal(promptcache.StateOn))
		Expect(st.EffectiveCapBytes).To(Equal(int64(1 << 30)))
		Expect(st.LowWatermarkBytes).To(Equal(15 * gib))
		Expect(st.CriticalWatermarkBytes).To(Equal(5 * gib))
	})

	It("shrinks the effective cap to the free space over the low watermark", func() {
		fs.baseFree = 15*gib + 300
		put(root, modelA, nsX, "1", 100, 3*time.Minute, false)
		st, err := j.Sweep(ctx, promptcache.Policy{MaxBytes: 1 << 30, Now: clock})
		Expect(err).ToNot(HaveOccurred())
		Expect(st.State).To(Equal(promptcache.StateOn))
		// cache 100 + free (15 GiB + 200) - low (15 GiB)
		Expect(st.EffectiveCapBytes).To(Equal(int64(300)))
		Expect(st.Removed.Files).To(BeZero())
	})

	It("pauses under the low watermark and evicts the oldest files only until it is met", func() {
		// Free with an empty cache: low watermark + 150 bytes. Three files
		// of 100 bytes leave 150 bytes too few: two of them must go, the
		// newest stays.
		fs.baseFree = 15*gib + 150
		a := put(root, modelA, nsX, "1", 100, 5*time.Minute, false)
		b := put(root, modelB, nsY, "2", 100, 4*time.Minute, false)
		c := put(root, modelA, nsY, "3", 100, 3*time.Minute, false)
		st, err := j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(err).ToNot(HaveOccurred())
		Expect(st.State).To(Equal(promptcache.StatePaused))
		Expect(st.Removed.Files).To(Equal(2))
		Expect(exists(a)).To(BeFalse())
		Expect(exists(b)).To(BeFalse())
		Expect(exists(c)).To(BeTrue())
		Expect(st.CacheBytes).To(Equal(int64(100)))
	})

	It("counts what the time to live freed before it evicts for the watermark", func() {
		// 150 bytes short of the low mark with all files. The expired file
		// frees 100, so one more file of 100 must go, not two.
		fs.baseFree = 15*gib + 250
		expired := put(root, modelA, nsX, "1", 100, 30*24*time.Hour, false)
		a := put(root, modelA, nsX, "2", 100, 5*time.Minute, false)
		b := put(root, modelB, nsY, "3", 100, 4*time.Minute, false)
		c := put(root, modelA, nsY, "4", 100, 3*time.Minute, false)
		st, err := j.Sweep(ctx, promptcache.Policy{TTL: 24 * time.Hour, Now: func() time.Time { return now }})
		Expect(err).ToNot(HaveOccurred())
		Expect(exists(expired)).To(BeFalse())
		Expect(exists(a)).To(BeFalse())
		Expect(exists(b)).To(BeTrue())
		Expect(exists(c)).To(BeTrue())
		Expect(st.Removed.Files).To(Equal(2))
		Expect(st.FreeBytes).To(Equal(15*gib + 50))
	})

	It("stays on for a node with more than the ceiling free, on a very large disk", func() {
		fs.total = 1900 * gib
		fs.baseFree = 195 * gib // 15% of the disk would be 285 GiB
		st, err := j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(err).ToNot(HaveOccurred())
		Expect(st.State).To(Equal(promptcache.StateOn))
		Expect(st.LowWatermarkBytes).To(Equal(50 * gib))
		Expect(st.CriticalWatermarkBytes).To(Equal(10 * gib))
		Expect(st.EffectiveCapBytes).To(BeNumerically(">", 100*gib), "the cap shrinks only by what is needed over the low watermark")
	})

	It("dates a change of state and says how long the bad period lasted", func() {
		t := time.Unix(1_000_000, 0)
		j.Now = func() time.Time { return t }
		fs.baseFree = 50 * gib
		st, _ := j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(st.Since).To(BeZero(), "a node that starts on has no change to report")

		t = t.Add(time.Minute)
		fs.baseFree = 10 * gib
		st, _ = j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(st.State).To(Equal(promptcache.StatePaused))
		Expect(st.Since).To(Equal(t.Unix()))
		paused := t

		t = t.Add(10 * time.Minute)
		fs.baseFree = 3 * gib
		st, _ = j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(st.State).To(Equal(promptcache.StateDisabled))
		Expect(st.Since).To(Equal(t.Unix()), "paused to disabled is a change")

		t = t.Add(10 * time.Minute)
		fs.baseFree = 50 * gib
		st, _ = j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(st.State).To(Equal(promptcache.StateOn))
		Expect(st.Since).To(Equal(t.Unix()))
		Expect(st.PreviousBadSeconds).To(Equal(int64(t.Sub(paused) / time.Second)))
	})

	It("reports what the reclaimer freed", func() {
		fs.baseFree = 50 * gib
		j.NoteReclaim(promptcache.Reclaimed{At: 5, Files: 3, Bytes: 42})
		st, _ := j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(st.Reclaimed).ToNot(BeNil())
		Expect(st.Reclaimed.Bytes).To(Equal(int64(42)))
	})

	It("keeps what was already freed when a later run finds nothing, until the disk recovers", func() {
		fs.baseFree = 10 * gib
		j.NoteReclaim(promptcache.Reclaimed{At: 1, Files: 3, Bytes: 42, Short: true})
		j.NoteReclaim(promptcache.Reclaimed{At: 2, Short: true})
		st, _ := j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(*st.Reclaimed).To(Equal(promptcache.Reclaimed{At: 2, Files: 3, Bytes: 42, Short: true}))

		fs.baseFree = 50 * gib
		st, _ = j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(st.Reclaimed.Short).To(BeFalse())
		j.NoteReclaim(promptcache.Reclaimed{At: 3, Short: true})
		Expect(j.Last().Reclaimed.Files).To(BeZero())
	})

	It("asks for what is missing to the low mark, in the paused and disabled states only", func() {
		st := promptcache.Status{State: promptcache.StateDisabled, FreeBytes: 4 * gib, LowWatermarkBytes: 10 * gib, CriticalWatermarkBytes: 5 * gib}
		Expect(st.ShortBytes()).To(Equal(uint64(6 * gib)))
		st.State = promptcache.StateOn
		Expect(st.ShortBytes()).To(BeZero())
		st.State, st.FreeBytes = promptcache.StatePaused, 11*gib
		Expect(st.ShortBytes()).To(BeZero())
	})

	It("empties the cache when even an empty cache leaves too little free space", func() {
		fs.baseFree = 10 * gib
		put(root, modelA, nsX, "1", 100, time.Minute, false)
		st, err := j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(err).ToNot(HaveOccurred())
		Expect(st.State).To(Equal(promptcache.StatePaused))
		Expect(st.EffectiveCapBytes).To(BeZero())
		Expect(st.CacheBytes).To(BeZero())
	})

	It("disables under the critical watermark and comes back only above the low one", func() {
		fs.baseFree = 4 * gib
		st, _ := j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(st.State).To(Equal(promptcache.StateDisabled))

		fs.baseFree = 10 * gib // out of the critical zone, still under low
		st, _ = j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(st.State).To(Equal(promptcache.StateDisabled), "hysteresis")

		fs.baseFree = 20 * gib
		st, _ = j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(st.State).To(Equal(promptcache.StateOn))

		fs.baseFree = 10 * gib
		st, _ = j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(st.State).To(Equal(promptcache.StatePaused), "from on, the low watermark only pauses")
	})

	It("applies the watermark overrides of the policy", func() {
		fs.baseFree = 3 * gib
		st, _ := j.Sweep(ctx, promptcache.Policy{Now: clock, LowFreeBytes: 2 * gib, CriticalFreeBytes: gib})
		Expect(st.State).To(Equal(promptcache.StateOn))
		Expect(st.LowWatermarkBytes).To(Equal(2 * gib))
		Expect(st.CriticalWatermarkBytes).To(Equal(gib))
	})

	It("uses the numbers of the models filesystem when the models share it", func() {
		fs.baseFree = 50 * gib
		j.ModelsPath = filepath.Join(filepath.Dir(root), "models")
		Expect(os.MkdirAll(j.ModelsPath, 0o700)).To(Succeed())
		st, _ := j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(st.SharesModelsDisk).To(BeFalse())

		fs.modelsDev = fs.rootDev
		st, _ = j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(st.SharesModelsDisk).To(BeTrue())
	})

	It("reports the usage with the status of the last sweep", func() {
		fs.baseFree = 50 * gib
		put(root, modelA, nsX, "1", 100, time.Minute, false)
		_, err := j.Sweep(ctx, promptcache.Policy{Now: clock})
		Expect(err).ToNot(HaveOccurred())
		u, err := j.Usage(ctx)
		Expect(err).ToNot(HaveOccurred())
		Expect(u.Bytes).To(Equal(int64(100)))
		Expect(u.Status.State).To(Equal(promptcache.StateOn))
		Expect(u.Status.FreeBytes).To(Equal(50*gib - 100))
	})

	It("runs without watermarks when the filesystem cannot be read", func() {
		j.Stats = nil
		st, err := j.Sweep(ctx, promptcache.Policy{MaxBytes: 10, Now: clock})
		Expect(err).ToNot(HaveOccurred())
		Expect(st.State).To(Equal(promptcache.StateUnknown))
		Expect(st.EffectiveCapBytes).To(Equal(int64(10)))
	})

	It("reads a real filesystem", func() {
		s, err := promptcache.OSStats{}.Stat(root)
		if err != nil {
			Skip("no filesystem stats on this platform")
		}
		Expect(s.Total).To(BeNumerically(">", 0))
	})

	It("names the type of a real filesystem and does not call a temporary directory remote", func() {
		s, err := promptcache.OSStats{}.Stat(root)
		if err != nil {
			Skip("no filesystem stats on this platform")
		}
		if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
			Expect(s.FSType).ToNot(BeEmpty())
		}
		if s.FSType != "fuse" && s.FSType != "nfs" {
			Expect(s.Network).To(BeFalse())
		}
	})
})

var _ = Describe("the eviction order", func() {
	It("lists stale partial writes, then expired entries, then the others by last use, and never a write in progress", func() {
		root := filepath.Join(GinkgoT().TempDir(), "prompt-cache")
		Expect(os.MkdirAll(root, 0o700)).To(Succeed())
		put(root, modelA, nsX, "1", 10, 2*time.Hour, false)     // live, older
		put(root, modelA, nsX, "2", 10, time.Minute, false)     // live, newer
		put(root, modelA, nsX, "3", 10, 30*24*time.Hour, false) // expired
		put(root, modelA, nsX, "4", 10, 3*time.Hour, true)      // stale partial
		put(root, modelA, nsX, "5", 10, time.Minute, true)      // write in progress
		order, err := promptcache.EvictionOrder(ctx, promptcache.NewDiskStore(root), promptcache.Policy{TTL: 24 * time.Hour, Now: func() time.Time { return now }})
		Expect(err).ToNot(HaveOccurred())
		var reasons []string
		for _, e := range order {
			reasons = append(reasons, e.Reason)
		}
		Expect(reasons).To(Equal([]string{promptcache.EvictStalePartial, promptcache.EvictExpired, promptcache.EvictLRU, promptcache.EvictLRU}))
		Expect(order[2].LastUse.Before(order[3].LastUse)).To(BeTrue())
	})
})
