package reclaim_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/reclaim"
)

var _ = Describe("the JSON view", func() {
	var (
		ctx = context.Background()
		at  = time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	)

	It("shows the name of an item, not its absolute path, and caps long lists", func() {
		src := &fakeSource{interval: time.Minute, cats: map[reclaim.Category]reclaim.Settings{
			reclaim.CategoryOutputs: {Enabled: true, MaxSize: "10", MinFree: "0", TTL: "0"},
		}}
		col := &fakeCollector{cat: reclaim.CategoryOutputs}
		for i := 0; i < 250; i++ {
			col.items = append(col.items, reclaim.Item{
				ID:       fmt.Sprintf("/srv/generated/audio/%04d.wav", i),
				Name:     fmt.Sprintf("audio/%04d.wav", i),
				Size:     10,
				LastUsed: at.Add(-time.Duration(i+1) * time.Hour),
			})
		}
		col.items = append(col.items, reclaim.Item{ID: "/srv/generated/busy.wav", Name: "busy.wav", Size: 10, LastUsed: at, Protected: true})
		enf := reclaim.NewEnforcer(src, reclaim.WithClock(func() time.Time { return at }),
			reclaim.WithDiskStat(func(string) (int64, int64, error) { return 1 << 30, 1 << 40, nil }))
		enf.Register(col)

		view, err := reclaim.Run(ctx, enf, reclaim.CategoryOutputs, true)
		Expect(err).ToNot(HaveOccurred())
		Expect(view.EvictTotal).To(Equal(250))
		Expect(view.Evict).To(HaveLen(reclaim.MaxListedItems))
		Expect(view.Evict[0].ID).To(HavePrefix("audio/"))
		Expect(view.ProtectedTotal).To(Equal(1))
		Expect(view.Protected[0].ID).To(Equal("busy.wav"))
		Expect(view.Protected[0].ProtectedReason).To(BeEmpty(), "a collector that gives no reason gets none invented")
		Expect(view.BytesFreed).To(Equal(int64(2500)), "the total is not capped")

		view, err = reclaim.Run(ctx, enf, reclaim.CategoryOutputs, false)
		Expect(err).ToNot(HaveOccurred())
		Expect(view.DeletedTotal).To(Equal(250))
		Expect(view.Deleted).To(HaveLen(reclaim.MaxListedItems))

		status := reclaim.BuildStatus(ctx, enf)
		Expect(status.RecentEvents).ToNot(BeEmpty())
		for _, ev := range status.RecentEvents {
			Expect(ev.ID).To(HavePrefix("audio/"))
		}
	})

	Context("the state of every model", func() {
		var (
			src *fakeSource
			col *fakeCollector
			enf *reclaim.Enforcer
		)
		BeforeEach(func() {
			src = &fakeSource{interval: time.Minute, cats: map[reclaim.Category]reclaim.Settings{
				reclaim.CategoryModels: {Enabled: true, MaxSize: "100", MinFree: "0", TTL: "0"},
			}}
			col = &fakeCollector{cat: reclaim.CategoryModels, items: []reclaim.Item{
				{ID: "new", Size: 40, LastUsed: at.Add(-time.Hour)},
				{ID: "pinned", Size: 30, LastUsed: at.Add(-72 * time.Hour), Protected: true},
				{ID: "alias", Size: 0, LastUsed: at.Add(-96 * time.Hour)},
				{ID: "mid", Size: 40, LastUsed: at.Add(-24 * time.Hour)},
				{ID: "old", Size: 40, LastUsed: at.Add(-48 * time.Hour)},
			}}
			enf = reclaim.NewEnforcer(src, reclaim.WithClock(func() time.Time { return at }),
				reclaim.WithDiskStat(func(string) (int64, int64, error) { return 1 << 30, 1 << 40, nil }))
			enf.Register(col)
		})

		byID := func(v reclaim.PlanView) map[string]reclaim.ItemStatusView {
			out := map[string]reclaim.ItemStatusView{}
			for _, it := range v.Items {
				out[it.ID] = it
			}
			return out
		}

		It("numbers the models in the order of the plan and marks the ones that are due", func() {
			v, err := reclaim.Preview(ctx, enf, reclaim.CategoryModels, reclaim.PreviewOptions{Items: true})
			Expect(err).ToNot(HaveOccurred())
			items := byID(v)
			Expect(items).To(HaveLen(5))
			Expect(items["old"].Position).To(Equal(1))
			Expect(items["mid"].Position).To(Equal(2))
			Expect(items["new"].Position).To(Equal(3))
			Expect(items["pinned"].Protected).To(BeTrue())
			Expect(items["pinned"].Position).To(BeZero())
			Expect(items["alias"].Position).To(BeZero(), "an item that frees nothing is never deleted")
			Expect(items["old"].DueReason).To(Equal("size_cap"))
			Expect(items["mid"].DueReason).To(Equal("size_cap"))
			Expect(items["new"].DueReason).To(BeEmpty())
			Expect([]string{v.Evict[0].ID, v.Evict[1].ID}).To(Equal([]string{"old", "mid"}))
		})

		It("gives no order and nothing due while the category is off", func() {
			src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: false, MaxSize: "100", MinFree: "0"})
			v, err := reclaim.Preview(ctx, enf, reclaim.CategoryModels, reclaim.PreviewOptions{Items: true})
			Expect(err).ToNot(HaveOccurred())
			Expect(v.Enabled).To(BeFalse())
			for _, it := range v.Items {
				Expect(it.Position).To(BeZero())
				Expect(it.DueReason).To(BeEmpty())
				Expect(it.LastUsed).ToNot(BeZero())
			}
		})

		It("marks nothing due when the limits cannot be met, as the background check deletes nothing then", func() {
			src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MaxSize: "20", MinFree: "0"})
			v, err := reclaim.Preview(ctx, enf, reclaim.CategoryModels, reclaim.PreviewOptions{Items: true})
			Expect(err).ToNot(HaveOccurred())
			Expect(v.Sufficient).To(BeFalse())
			Expect(v.LimitKind).To(Equal("max_size"))
			Expect(v.LimitBytes).To(Equal(int64(20)))
			// Only the pinned model stays, and it is over the cap by itself.
			Expect(v.KeptBytes).To(Equal(int64(30)))
			Expect(v.LargerThanLimit).To(BeFalse())
			for _, it := range v.Items {
				Expect(it.DueReason).To(BeEmpty())
			}
		})

		It("says that what is protected leaves too little room for a download that would fit alone", func() {
			src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MaxSize: "100", MinFree: "0"})
			v, err := reclaim.Preview(ctx, enf, reclaim.CategoryModels, reclaim.PreviewOptions{Incoming: 80})
			Expect(err).ToNot(HaveOccurred())
			Expect(v.Sufficient).To(BeFalse())
			Expect(v.LargerThanLimit).To(BeFalse())
			Expect(v.KeptBytes).To(Equal(int64(30)))
			Expect(v.ShortfallBytes).To(Equal(int64(10)))
		})

		It("says when the download alone is above the cap", func() {
			v, err := reclaim.Preview(ctx, enf, reclaim.CategoryModels, reclaim.PreviewOptions{Incoming: 101})
			Expect(err).ToNot(HaveOccurred())
			Expect(v.LargerThanLimit).To(BeTrue())
			Expect(v.KeptBytes).To(BeZero())

			_, err = enf.Reclaim(ctx, reclaim.CategoryModels, 101)
			Expect(reclaim.LimitFailureOf(err).LargerThanLimit).To(BeTrue())
		})

		It("carries what stays into the error of a real write", func() {
			_, err := enf.Reclaim(ctx, reclaim.CategoryModels, 80)
			Expect(reclaim.LimitFailureOf(err).KeptBytes).To(Equal(int64(30)))
			Expect(col.deletedIDs()).To(BeEmpty())
		})

		It("plans for a download that has not happened and deletes nothing", func() {
			src.set(reclaim.CategoryModels, reclaim.Settings{Enabled: true, MaxSize: "200", MinFree: "0"})
			v, err := reclaim.Preview(ctx, enf, reclaim.CategoryModels, reclaim.PreviewOptions{Incoming: 60})
			Expect(err).ToNot(HaveOccurred())
			Expect(v.IncomingBytes).To(Equal(int64(60)))
			Expect(v.Evict).To(HaveLen(1))
			Expect(v.Evict[0].ID).To(Equal("old"))
			Expect(v.Items).To(BeNil())
			Expect(col.deletedIDs()).To(BeEmpty())
		})
	})

	It("reads the facts of a storage limit error through the wrapping of an install", func() {
		wrapped := fmt.Errorf("not enough storage: %w", &reclaim.StorageLimitError{
			Category: reclaim.CategoryModels, Needed: 5, LimitKind: "max_size", Limit: 3, Shortfall: 2, Kept: 1,
		})
		Expect(reclaim.LimitFailureOf(wrapped)).To(Equal(&reclaim.LimitFailure{
			Category: "models", Needed: 5, LimitKind: "max_size", Limit: 3, ShortfallBytes: 2, KeptBytes: 1,
		}))
		Expect(reclaim.LimitFailureOf(fmt.Errorf("network"))).To(BeNil())
	})

	It("says why each protected item is kept, also when the plan carries other items", func() {
		src := &fakeSource{interval: time.Minute, cats: map[reclaim.Category]reclaim.Settings{
			reclaim.CategoryStaging: {Enabled: true, MaxSize: "10", MinFree: "0", TTL: "0"},
		}}
		col := &fakeCollector{cat: reclaim.CategoryStaging, items: []reclaim.Item{
			{ID: "old", Size: 20, LastUsed: at.Add(-time.Hour)},
			{ID: "new", Size: 5, LastUsed: at, Protected: true, ProtectedReason: "recent"},
		}}
		enf := reclaim.NewEnforcer(src, reclaim.WithClock(func() time.Time { return at }),
			reclaim.WithDiskStat(func(string) (int64, int64, error) { return 1 << 30, 1 << 40, nil }))
		enf.Register(col)

		view, err := reclaim.Run(ctx, enf, reclaim.CategoryStaging, true)
		Expect(err).ToNot(HaveOccurred())
		Expect(view.Protected).To(HaveLen(1))
		Expect(view.Protected[0].ProtectedReason).To(Equal("recent"))
		Expect(view.Protected[0].Reason).To(BeEmpty(), "reason stays what it was: why an item is in the plan")
		Expect(view.Evict[0].ProtectedReason).To(BeEmpty())

		body, err := json.Marshal(view)
		Expect(err).ToNot(HaveOccurred())
		Expect(string(body)).To(ContainSubstring(`"protected_reason":"recent"`))
		Expect(strings.Count(string(body), "protected_reason")).To(Equal(1), "an item with no reason has no key")
	})
})
