package reclaim_test

import (
	"math"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/reclaim"
)

const (
	gb = int64(1000 * 1000 * 1000)
	// 100 GB disk keeps the percent arithmetic easy to read.
	disk = 100 * gb
)

var now = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// item is used n days before now.
func item(id string, size int64, daysAgo float64) reclaim.Item {
	return reclaim.Item{ID: id, Size: size, LastUsed: now.Add(-time.Duration(daysAgo * 24 * float64(time.Hour)))}
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilReasons(s []reclaim.Reason) []reclaim.Reason {
	if s == nil {
		return []reclaim.Reason{}
	}
	return s
}

func protect(it reclaim.Item) reclaim.Item { it.Protected = true; return it }

var _ = Describe("BuildPlan", func() {
	type tc struct {
		in         reclaim.Input
		ids        []string
		reasons    []reclaim.Reason
		freed      int64
		sufficient bool
		shortfall  int64
	}

	DescribeTable("computes the plan",
		func(c tc) {
			c.in.Now = now
			if c.in.Used == 0 {
				c.in.Used = -1
			}
			p, err := reclaim.BuildPlan(c.in)
			Expect(err).NotTo(HaveOccurred())
			Expect(p.IDs()).To(Equal(nonNil(c.ids)))
			reasons := []reclaim.Reason{}
			for _, e := range p.Evict {
				reasons = append(reasons, e.Reason)
			}
			Expect(reasons).To(Equal(nonNilReasons(c.reasons)))
			Expect(p.BytesFreed).To(Equal(c.freed))
			Expect(p.Sufficient).To(Equal(c.sufficient))
			Expect(p.Shortfall).To(Equal(c.shortfall))
		},
		Entry("no limit never evicts", tc{
			in:         reclaim.Input{Items: []reclaim.Item{item("a", 50*gb, 900)}, DiskFree: 0, DiskTotal: disk},
			sufficient: true,
		}),
		Entry("under the cap evicts nothing", tc{
			in: reclaim.Input{
				Items:  []reclaim.Item{item("a", 10*gb, 1), item("b", 10*gb, 2)},
				Limits: reclaim.Limits{MaxSize: 30 * gb},
			},
			sufficient: true,
		}),
		Entry("size cap evicts the oldest first", tc{
			in: reclaim.Input{
				Items:  []reclaim.Item{item("new", 10*gb, 1), item("old", 10*gb, 30), item("mid", 10*gb, 5)},
				Limits: reclaim.Limits{MaxSize: 25 * gb},
			},
			ids: []string{"old"}, reasons: []reclaim.Reason{reclaim.ReasonSizeCap}, freed: 10 * gb, sufficient: true,
		}),
		Entry("size cap stops as soon as the category fits", tc{
			in: reclaim.Input{
				Items:  []reclaim.Item{item("a", 10*gb, 4), item("b", 10*gb, 3), item("c", 10*gb, 2), item("d", 10*gb, 1)},
				Limits: reclaim.Limits{MaxSize: 20 * gb},
			},
			ids: []string{"a", "b"}, reasons: []reclaim.Reason{reclaim.ReasonSizeCap, reclaim.ReasonSizeCap}, freed: 20 * gb, sufficient: true,
		}),
		Entry("exactly at the cap is fine", tc{
			in: reclaim.Input{
				Items:  []reclaim.Item{item("a", 10*gb, 4), item("b", 10*gb, 3)},
				Limits: reclaim.Limits{MaxSize: 20 * gb},
			},
			sufficient: true,
		}),
		Entry("explicit Used counts bytes that are not items", tc{
			in: reclaim.Input{
				Items:  []reclaim.Item{item("a", 10*gb, 4), item("b", 10*gb, 3)},
				Limits: reclaim.Limits{MaxSize: 20 * gb},
				Used:   25 * gb,
			},
			ids: []string{"a"}, reasons: []reclaim.Reason{reclaim.ReasonSizeCap}, freed: 10 * gb, sufficient: true,
		}),
		Entry("incoming bytes count against the cap", tc{
			in: reclaim.Input{
				Items:    []reclaim.Item{item("a", 10*gb, 4), item("b", 10*gb, 3)},
				Limits:   reclaim.Limits{MaxSize: 25 * gb},
				Incoming: 10 * gb,
			},
			ids: []string{"a"}, reasons: []reclaim.Reason{reclaim.ReasonSizeCap}, freed: 10 * gb, sufficient: true,
		}),
		Entry("free-space floor in percent", tc{
			in: reclaim.Input{
				Items:     []reclaim.Item{item("a", 5*gb, 4), item("b", 5*gb, 3), item("c", 5*gb, 2)},
				Limits:    reclaim.Limits{MinFree: reclaim.MinFree{Percent: 10}},
				DiskFree:  4 * gb,
				DiskTotal: disk,
			},
			// needs 10 GB free, has 4: two items.
			ids: []string{"a", "b"}, reasons: []reclaim.Reason{reclaim.ReasonFreeSpace, reclaim.ReasonFreeSpace}, freed: 10 * gb, sufficient: true,
		}),
		Entry("free-space floor in bytes", tc{
			in: reclaim.Input{
				Items:     []reclaim.Item{item("a", 5*gb, 4), item("b", 5*gb, 3)},
				Limits:    reclaim.Limits{MinFree: reclaim.MinFree{Bytes: 12 * gb}},
				DiskFree:  8 * gb,
				DiskTotal: disk,
			},
			ids: []string{"a"}, reasons: []reclaim.Reason{reclaim.ReasonFreeSpace}, freed: 5 * gb, sufficient: true,
		}),
		Entry("free space above the floor evicts nothing", tc{
			in: reclaim.Input{
				Items:     []reclaim.Item{item("a", 5*gb, 4)},
				Limits:    reclaim.Limits{MinFree: reclaim.MinFree{Percent: 10}},
				DiskFree:  10 * gb,
				DiskTotal: disk,
			},
			sufficient: true,
		}),
		Entry("a percent floor with an unknown disk size is ignored", tc{
			in: reclaim.Input{
				Items:  []reclaim.Item{item("a", 5*gb, 4)},
				Limits: reclaim.Limits{MinFree: reclaim.MinFree{Percent: 10}},
			},
			sufficient: true,
		}),
		Entry("incoming bytes eat free space", tc{
			in: reclaim.Input{
				Items:     []reclaim.Item{item("a", 5*gb, 4), item("b", 5*gb, 3)},
				Limits:    reclaim.Limits{MinFree: reclaim.MinFree{Bytes: 10 * gb}},
				DiskFree:  12 * gb,
				DiskTotal: disk,
				Incoming:  4 * gb,
			},
			// free after write: 8 GB, needs 10: one item.
			ids: []string{"a"}, reasons: []reclaim.Reason{reclaim.ReasonFreeSpace}, freed: 5 * gb, sufficient: true,
		}),
		Entry("cap and floor together: the larger need decides, reasons follow", tc{
			in: reclaim.Input{
				Items:     []reclaim.Item{item("a", 5*gb, 4), item("b", 5*gb, 3), item("c", 5*gb, 2)},
				Limits:    reclaim.Limits{MaxSize: 12 * gb, MinFree: reclaim.MinFree{Bytes: 20 * gb}},
				DiskFree:  14 * gb,
				DiskTotal: disk,
			},
			// cap needs 3 GB (one item), floor needs 6 GB (two items).
			ids: []string{"a", "b"}, reasons: []reclaim.Reason{reclaim.ReasonSizeCap, reclaim.ReasonFreeSpace}, freed: 10 * gb, sufficient: true,
		}),
		Entry("ttl deletes old items even when under every cap", tc{
			in: reclaim.Input{
				Items:  []reclaim.Item{item("fresh", gb, 1), item("stale", gb, 8), item("stale2", gb, 20)},
				Limits: reclaim.Limits{TTL: 7 * 24 * time.Hour, MaxSize: 100 * gb},
			},
			ids: []string{"stale2", "stale"}, reasons: []reclaim.Reason{reclaim.ReasonTTL, reclaim.ReasonTTL}, freed: 2 * gb, sufficient: true,
		}),
		Entry("ttl frees count towards the cap", tc{
			in: reclaim.Input{
				Items:  []reclaim.Item{item("stale", 10*gb, 8), item("a", 10*gb, 2), item("b", 10*gb, 1)},
				Limits: reclaim.Limits{TTL: 7 * 24 * time.Hour, MaxSize: 20 * gb},
			},
			ids: []string{"stale"}, reasons: []reclaim.Reason{reclaim.ReasonTTL}, freed: 10 * gb, sufficient: true,
		}),
		Entry("ttl items come before cap items", tc{
			in: reclaim.Input{
				Items:  []reclaim.Item{item("cap-victim", 10*gb, 3), item("stale", 1*gb, 9), item("keep", 10*gb, 1)},
				Limits: reclaim.Limits{TTL: 7 * 24 * time.Hour, MaxSize: 12 * gb},
			},
			ids: []string{"stale", "cap-victim"}, reasons: []reclaim.Reason{reclaim.ReasonTTL, reclaim.ReasonSizeCap}, freed: 11 * gb, sufficient: true,
		}),
		Entry("an item exactly at the ttl stays", tc{
			in: reclaim.Input{
				Items:  []reclaim.Item{item("edge", gb, 7)},
				Limits: reclaim.Limits{TTL: 7 * 24 * time.Hour},
			},
			sufficient: true,
		}),
		Entry("protected items are never selected, even when ttl-expired", tc{
			in: reclaim.Input{
				Items:  []reclaim.Item{protect(item("loaded", 10*gb, 90)), item("a", 10*gb, 5), item("b", 10*gb, 1)},
				Limits: reclaim.Limits{TTL: 7 * 24 * time.Hour, MaxSize: 20 * gb},
			},
			ids: []string{"a"}, reasons: []reclaim.Reason{reclaim.ReasonSizeCap}, freed: 10 * gb, sufficient: true,
		}),
		Entry("protected items make the plan insufficient but it still lists the rest", tc{
			in: reclaim.Input{
				Items:  []reclaim.Item{protect(item("loaded", 30*gb, 90)), item("a", 5*gb, 5)},
				Limits: reclaim.Limits{MaxSize: 10 * gb},
			},
			ids: []string{"a"}, reasons: []reclaim.Reason{reclaim.ReasonSizeCap}, freed: 5 * gb, sufficient: false, shortfall: 20 * gb,
		}),
		Entry("incoming larger than the cap is insufficient", tc{
			in: reclaim.Input{
				Items:    []reclaim.Item{item("a", 5*gb, 5)},
				Limits:   reclaim.Limits{MaxSize: 10 * gb},
				Incoming: 20 * gb,
			},
			ids: []string{"a"}, reasons: []reclaim.Reason{reclaim.ReasonSizeCap}, freed: 5 * gb, sufficient: false, shortfall: 10 * gb,
		}),
		Entry("shortfall is the larger of the two needs", tc{
			in: reclaim.Input{
				Items:     []reclaim.Item{item("a", 2*gb, 5)},
				Limits:    reclaim.Limits{MaxSize: 1 * gb, MinFree: reclaim.MinFree{Bytes: 50 * gb}},
				DiskFree:  10 * gb,
				DiskTotal: disk,
			},
			// cap: 2-1-2 -> met. floor: 50-(10+2)=38 missing.
			ids: []string{"a"}, reasons: []reclaim.Reason{reclaim.ReasonSizeCap}, freed: 2 * gb, sufficient: false, shortfall: 38 * gb,
		}),
		Entry("ties in LastUsed break by ID", tc{
			in: reclaim.Input{
				Items: []reclaim.Item{
					{ID: "c", Size: gb, LastUsed: now.Add(-time.Hour)},
					{ID: "a", Size: gb, LastUsed: now.Add(-time.Hour)},
					{ID: "b", Size: gb, LastUsed: now.Add(-time.Hour)},
				},
				Limits: reclaim.Limits{MaxSize: gb},
			},
			ids: []string{"a", "b"}, reasons: []reclaim.Reason{reclaim.ReasonSizeCap, reclaim.ReasonSizeCap}, freed: 2 * gb, sufficient: true,
		}),
		Entry("an item of size zero is not worth a deletion", tc{
			in: reclaim.Input{
				Items:  []reclaim.Item{item("empty", 0, 10), item("a", 10*gb, 5)},
				Limits: reclaim.Limits{MaxSize: 5 * gb},
			},
			ids: []string{"a"}, reasons: []reclaim.Reason{reclaim.ReasonSizeCap}, freed: 10 * gb, sufficient: true,
		}),
	)

	It("never evicts an item of size 0, not even past its time to live", func() {
		p, err := reclaim.BuildPlan(reclaim.Input{
			Items:  []reclaim.Item{item("empty", 0, 30), item("old", gb, 30)},
			Limits: reclaim.Limits{TTL: 24 * time.Hour},
			Used:   -1, Now: now,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(p.IDs()).To(Equal([]string{"old"}))
	})

	It("does not wrap around when the sizes are near the largest number", func() {
		p, err := reclaim.BuildPlan(reclaim.Input{
			Items:  []reclaim.Item{item("a", math.MaxInt64, 3), item("b", math.MaxInt64, 2)},
			Limits: reclaim.Limits{MaxSize: 10}, Used: -1, Now: now,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(p.BytesFreed).To(Equal(int64(math.MaxInt64)))
		Expect(p.Shortfall).To(BeNumerically(">=", 0))
		Expect(p.IDs()).To(HaveLen(len(p.Evict)))
		Expect(p.BytesFreed).To(BeNumerically(">", 0))
	})

	It("refuses an incoming size that is out of range", func() {
		_, err := reclaim.BuildPlan(reclaim.Input{Limits: reclaim.Limits{MaxSize: 10}, Incoming: math.MaxInt64, Now: now})
		Expect(err).To(MatchError(ContainSubstring("out of range")))
	})

	It("does not depend on the order of the input", func() {
		items := []reclaim.Item{item("a", gb, 5), item("b", gb, 4), item("c", gb, 3), item("d", gb, 2)}
		in := reclaim.Input{Items: items, Limits: reclaim.Limits{MaxSize: 2 * gb}, Used: -1, Now: now}
		want, err := reclaim.BuildPlan(in)
		Expect(err).NotTo(HaveOccurred())
		rev := []reclaim.Item{items[3], items[1], items[0], items[2]}
		in.Items = rev
		got, err := reclaim.BuildPlan(in)
		Expect(err).NotTo(HaveOccurred())
		Expect(got.IDs()).To(Equal(want.IDs()))
		Expect(items[0].ID).To(Equal("a"), "the caller's slice is not reordered")
		Expect(rev[0].ID).To(Equal("d"))
	})

	It("uses the current time when Now is zero", func() {
		p, err := reclaim.BuildPlan(reclaim.Input{
			Items:  []reclaim.Item{{ID: "old", Size: 1, LastUsed: time.Now().Add(-48 * time.Hour)}},
			Limits: reclaim.Limits{TTL: time.Hour}, Used: -1,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(p.IDs()).To(Equal([]string{"old"}))
	})

	It("refuses bad input", func() {
		ok := item("a", gb, 1)
		for name, in := range map[string]reclaim.Input{
			"zero LastUsed":     {Items: []reclaim.Item{{ID: "a", Size: 1}}},
			"empty ID":          {Items: []reclaim.Item{{Size: 1, LastUsed: now}}},
			"negative size":     {Items: []reclaim.Item{{ID: "a", Size: -1, LastUsed: now}}},
			"duplicate ID":      {Items: []reclaim.Item{ok, ok}},
			"unknown policy":    {Items: []reclaim.Item{ok}, Policy: "random"},
			"negative cap":      {Items: []reclaim.Item{ok}, Limits: reclaim.Limits{MaxSize: -1}},
			"percent over 100":  {Items: []reclaim.Item{ok}, Limits: reclaim.Limits{MinFree: reclaim.MinFree{Percent: 101}}},
			"negative incoming": {Items: []reclaim.Item{ok}, Incoming: -1},
		} {
			_, err := reclaim.BuildPlan(in)
			Expect(err).To(HaveOccurred(), name)
		}
		_, err := reclaim.BuildPlan(reclaim.Input{Items: []reclaim.Item{{ID: "a", Size: 1}}})
		Expect(err).To(MatchError(reclaim.ErrZeroLastUsed))
	})

	It("accepts the empty policy and lru", func() {
		for _, p := range []reclaim.Policy{"", reclaim.PolicyLRU} {
			_, err := reclaim.BuildPlan(reclaim.Input{Items: []reclaim.Item{item("a", gb, 1)}, Policy: p})
			Expect(err).NotTo(HaveOccurred())
		}
	})
})

var _ = Describe("MinFree", func() {
	DescribeTable("Required",
		func(m reclaim.MinFree, total, want int64) { Expect(m.Required(total)).To(Equal(want)) },
		Entry("unset", reclaim.MinFree{}, disk, int64(0)),
		Entry("bytes", reclaim.MinFree{Bytes: 7 * gb}, disk, 7*gb),
		Entry("bytes need no disk size", reclaim.MinFree{Bytes: 7 * gb}, int64(0), 7*gb),
		Entry("percent", reclaim.MinFree{Percent: 10}, disk, 10*gb),
		Entry("percent without disk size", reclaim.MinFree{Percent: 10}, int64(0), int64(0)),
	)
})
