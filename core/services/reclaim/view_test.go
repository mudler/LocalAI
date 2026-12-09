package reclaim_test

import (
	"context"
	"fmt"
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
})
