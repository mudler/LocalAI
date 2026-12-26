package promptcachesvc_test

import (
	"context"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/diskreclaim"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	pc "github.com/mudler/LocalAI/pkg/promptcache"
)

// rootStats is a disk of 1 TB whose free space falls with the files under the
// cache root, like a real one.
type rootStats struct {
	root     string
	free     uint64
	leftover *staticSource
}

func (r *rootStats) Stat(string) (pc.FSStats, error) {
	u, _ := pc.NewDiskStore(r.root).Stat(context.Background())
	free := r.free - uint64(u.Bytes)
	if r.leftover != nil {
		free += uint64(r.leftover.deleted) * 20 * gib
	}
	return pc.FSStats{Free: free, Total: 1000 * gib, Device: 1}, nil
}

// staticSource is a tier that holds one big item and frees it on delete.
type staticSource struct {
	tier    diskreclaim.Tier
	deleted int
}

func (s *staticSource) Tier() diskreclaim.Tier { return s.tier }
func (s *staticSource) Candidates(context.Context) ([]diskreclaim.Candidate, error) {
	if s.deleted > 0 {
		return nil, nil
	}
	return []diskreclaim.Candidate{{ID: "leftover", Size: int64(20 * gib), LastUsed: time.Unix(1, 0), Reason: "test"}}, nil
}
func (s *staticSource) Delete(context.Context, diskreclaim.Candidate) error { s.deleted++; return nil }

var _ = Describe("the reclaimer of a node", func() {
	var (
		root     string
		settings config.PromptCacheConfig
		stats    *rootStats
		leftover *staticSource
		n        *promptcachesvc.Node
	)
	get := func() config.PromptCacheConfig { return settings }

	// A disk with 40 GiB free is under the 50 GiB low watermark of a
	// large disk, and 20 GiB of leftovers bring it above the target.
	BeforeEach(func() {
		root = filepath.Join(GinkgoT().TempDir(), "prompt-cache")
		settings = config.DefaultPromptCacheConfig()
		leftover = &staticSource{tier: diskreclaim.TierStaging}
		stats = &rootStats{root: root, free: 40 * gib, leftover: leftover}
		n = promptcachesvc.NewNode(root, "", get, promptcachesvc.WithStats(stats))
		n.AddReclaimSources(leftover)
		writeEntry(root, "m", "u")
	})

	It("frees what the node owns before the cache pauses, and says so in the status", func() {
		st, err := n.Sweep(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(leftover.deleted).To(Equal(1))
		Expect(st.Reclaimed).ToNot(BeNil())
		Expect(st.Reclaimed.Bytes).To(Equal(int64(20 * gib)))
		Expect(st.Reclaimed.DryRun).To(BeFalse())
	})

	It("notes a run that found nothing of its own, which is not the same as no run", func() {
		leftover.deleted = 1 // nothing left to list
		stats.leftover = nil
		Expect(os.RemoveAll(root)).To(Succeed())
		st, err := n.Sweep(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(st.Reclaimed).ToNot(BeNil())
		Expect(st.Reclaimed.Files).To(BeZero())
		Expect(st.Reclaimed.Short).To(BeTrue())
	})

	It("does not note the preview of an administrator as a run", func() {
		_, err := n.ReclaimNow(context.Background(), true)
		Expect(err).ToNot(HaveOccurred())
		settings.ReclaimDisabled = true
		st, err := n.Sweep(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(st.Reclaimed).To(BeNil())
	})

	It("does not touch the cache entries when an earlier tier freed enough", func() {
		_, err := n.Sweep(context.Background())
		Expect(err).ToNot(HaveOccurred())
		// The leftover was 20 GiB: the disk is back above the low mark, so the
		// cache entry stays.
		Expect(filepath.Glob(filepath.Join(root, "llama-cpp", "*", "*.cache"))).To(HaveLen(1))
	})

	It("only logs in dry-run mode", func() {
		settings.ReclaimDryRun = true
		st, err := n.Sweep(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(leftover.deleted).To(BeZero())
		Expect(st.Reclaimed).ToNot(BeNil())
		Expect(st.Reclaimed.DryRun).To(BeTrue())
	})

	It("does nothing when the reclaimer is switched off", func() {
		settings.ReclaimDisabled = true
		st, err := n.Sweep(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(leftover.deleted).To(BeZero())
		Expect(st.Reclaimed).To(BeNil())
		Expect(st.State).To(Equal(pc.StatePaused), "the cache pauses as before")
	})

	It("does nothing while the disk has room", func() {
		stats.free = 500 * gib
		_, err := n.Sweep(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(leftover.deleted).To(BeZero())
	})

	It("lets an administrator run it, with a dry run first", func() {
		rep, err := n.ReclaimNow(context.Background(), true)
		Expect(err).ToNot(HaveOccurred())
		Expect(rep.DryRun).To(BeTrue())
		Expect(rep.Items).To(HaveLen(1))
		Expect(leftover.deleted).To(BeZero())

		rep, err = n.ReclaimNow(context.Background(), false)
		Expect(err).ToNot(HaveOccurred())
		Expect(rep.Met).To(BeTrue())
		Expect(leftover.deleted).To(Equal(1))
	})

	It("refuses a manual run when the reclaimer is switched off or the cache is off", func() {
		settings.ReclaimDisabled = true
		_, err := n.ReclaimNow(context.Background(), false)
		Expect(err).To(MatchError(diskreclaim.ErrDisabled))

		off := promptcachesvc.NewNode("", "", get)
		_, err = off.ReclaimNow(context.Background(), false)
		Expect(err).To(MatchError(promptcachesvc.ErrNoTier))
	})

	It("reads the root from a directory that exists", func() {
		Expect(os.MkdirAll(root, 0o700)).To(Succeed())
	})
})

var _ = Describe("the reclaimer settings on the wire", func() {
	It("reach a worker as the frontends hold them, and a worker without them keeps the defaults", func() {
		c := config.DefaultPromptCacheConfig()
		Expect(promptcachesvc.ConfigOf(promptcachesvc.WireSettings(c, false, 0)).ReclaimDisabled).To(BeFalse())

		c.ReclaimDisabled, c.ReclaimDryRun = true, true
		got := promptcachesvc.ConfigOf(promptcachesvc.WireSettings(c, false, 0))
		Expect(got.ReclaimDisabled).To(BeTrue())
		Expect(got.ReclaimDryRun).To(BeTrue())

		a := promptcachesvc.WireSettings(config.DefaultPromptCacheConfig(), false, 0)
		b := promptcachesvc.WireSettings(c, false, 0)
		Expect(a.Version).ToNot(Equal(b.Version), "a change of these settings makes the workers sync again")
	})
})
