package pages_test

import (
	"context"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/pages"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

var _ = Describe("page grants in page.json", func() {
	var (
		f   *files.Service
		svc *pages.Service
	)
	BeforeEach(func() {
		f = newFiles()
		svc = pages.New(f)
		Expect(f.EnsureHome(context.Background(), "marta")).To(Succeed())
	})

	It("reads the grants and leaves out what it cannot read, a viewer grant with limits included", func() {
		put(f, "marta", "/pages/notes/index.html", "<p>hi</p>")
		put(f, "marta", "/pages/notes/page.json", `{"title":"Notes","grants":[
			{"kind":"model","id":"qwen","mode":"author","limits":{"rate_per_minute":5,"daily_tokens":900}},
			{"kind":"agent","id":"helper"},
			{"kind":"chat","mode":"viewer","limits":{"rate_per_minute":1}},
			{"kind":"shell","id":"x"},
			{"kind":"model"},
			{"kind":"chat","id":"not-for-chat"},
			{"kind":"model","id":"m","mode":"root"},
			"junk"
		]}`)
		p, err := svc.Get(context.Background(), "marta", "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(p.Grants).To(Equal([]pages.Grant{
			{Kind: "model", ID: "qwen", Mode: "author", Limits: &pages.GrantLimits{RatePerMinute: 5, DailyTokens: 900}},
			{Kind: "agent", ID: "helper", Mode: "viewer"},
		}))
		g, ok := pages.FindGrant(p.Grants, "agent", "helper")
		Expect(ok).To(BeTrue())
		Expect(g.Mode).To(Equal(pages.ModeViewer))
		_, ok = pages.FindGrant(p.Grants, "agent", "other")
		Expect(ok).To(BeFalse())
		_, ok = pages.FindGrant(p.Grants, "model", "")
		Expect(ok).To(BeFalse())
	})

	It("has no grants without a grants block, and a changed block changes the hash", func() {
		put(f, "marta", "/pages/notes/index.html", "<p>hi</p>")
		put(f, "marta", "/pages/notes/page.json", `{"title":"Notes"}`)
		p, err := svc.Get(context.Background(), "marta", "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(p.Grants).To(BeEmpty())
		put(f, "marta", "/pages/notes/page.json", `{"title":"Notes","grants":[{"kind":"chat"}]}`)
		q, err := svc.Get(context.Background(), "marta", "notes")
		Expect(err).NotTo(HaveOccurred())
		Expect(q.Grants).To(HaveLen(1))
		Expect(q.Hash).NotTo(Equal(p.Hash))
	})
})

var _ = Describe("the meter of author-mode grants", func() {
	ctx := context.Background()
	key := pages.UsageKey{PageID: 7, Kind: "model", ID: "qwen", Viewer: "sara"}

	It("uses the defaults for a missing or non-positive limit", func() {
		Expect(pages.EffectiveLimits(nil)).To(Equal(pages.GrantLimits{RatePerMinute: pages.DefaultRatePerMinute, DailyTokens: pages.DefaultDailyTokens}))
		Expect(pages.EffectiveLimits(&pages.GrantLimits{RatePerMinute: -1, DailyTokens: 10})).To(Equal(pages.GrantLimits{RatePerMinute: pages.DefaultRatePerMinute, DailyTokens: 10}))
	})

	It("limits the rate per viewer and gives it back over the minute", func() {
		now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
		m := pages.NewMeter(nil).WithNow(func() time.Time { return now })
		lim := pages.GrantLimits{RatePerMinute: 2, DailyTokens: 100}
		admit := func(k pages.UsageKey) error {
			c, err := m.Admit(ctx, k, lim)
			if err == nil {
				Expect(c.Settle(ctx, 0)).To(Succeed())
			}
			return err
		}
		Expect(admit(key)).To(Succeed())
		Expect(admit(key)).To(Succeed())
		Expect(admit(key)).To(MatchError(pages.ErrAIRateLimited))
		other := key
		other.Viewer = "luca"
		Expect(admit(other)).To(Succeed(), "each viewer has a rate of its own")
		now = now.Add(30 * time.Second)
		Expect(admit(key)).To(Succeed(), "one call came back after half a minute")
	})

	It("reserves the budget at admission, settles it at the end, and refuses a spent budget until the next day (UTC)", func() {
		now := time.Date(2026, 12, 30, 23, 0, 0, 0, time.UTC)
		usage := pages.NewMemoryUsage()
		m := pages.NewMeter(usage).WithNow(func() time.Time { return now })
		lim := pages.GrantLimits{RatePerMinute: 100, DailyTokens: 100}
		used := func() int64 {
			n, err := usage.Used(ctx, key, "2026-12-30")
			Expect(err).NotTo(HaveOccurred())
			return n
		}
		c, err := m.Admit(ctx, key, lim)
		Expect(err).NotTo(HaveOccurred())
		Expect(c.Reserved).To(Equal(int64(100)))
		Expect(used()).To(Equal(int64(100)), "the whole day is held while the call runs")
		_, err = m.Admit(ctx, key, lim)
		Expect(err).To(MatchError(pages.ErrAIBudget), "a second call at once finds nothing left")
		Expect(c.Settle(ctx, 60)).To(Succeed())
		Expect(c.Settle(ctx, 99)).To(Succeed(), "only the first settle counts")
		Expect(used()).To(Equal(int64(60)))

		c, err = m.Admit(ctx, key, lim)
		Expect(err).NotTo(HaveOccurred())
		Expect(c.Reserved).To(Equal(int64(40)), "the least of the cap and what is left")
		Expect(c.Settle(ctx, 60)).To(Succeed(), "the usage the model reported is charged in full")
		_, err = m.Admit(ctx, key, lim)
		Expect(err).To(MatchError(pages.ErrAIBudget))
		now = now.Add(2 * time.Hour)
		c, err = m.Admit(ctx, key, lim)
		Expect(err).NotTo(HaveOccurred())
		Expect(c.Settle(ctx, 0)).To(Succeed())
	})

	It("lets a viewer run at most two calls of a page at once", func() {
		m := pages.NewMeter(nil)
		lim := pages.GrantLimits{RatePerMinute: 100, DailyTokens: 1_000_000}
		a, err := m.Admit(ctx, key, lim)
		Expect(err).NotTo(HaveOccurred())
		other := key
		other.ID = "llama"
		b, err := m.Admit(ctx, other, lim)
		Expect(err).NotTo(HaveOccurred())
		_, err = m.Admit(ctx, key, lim)
		Expect(err).To(MatchError(pages.ErrAIBusy), "the limit is per page, whatever the grant")
		luca := key
		luca.Viewer = "luca"
		c, err := m.Admit(ctx, luca, lim)
		Expect(err).NotTo(HaveOccurred(), "another viewer is not held up")
		Expect(a.Settle(ctx, 1)).To(Succeed())
		d, err := m.Admit(ctx, key, lim)
		Expect(err).NotTo(HaveOccurred())
		for _, x := range []*pages.Call{b, c, d} {
			Expect(x.Settle(ctx, 1)).To(Succeed())
		}
	})

	It("estimates about four characters a token", func() {
		Expect(pages.EstimateTokens(0)).To(BeZero())
		Expect(pages.EstimateTokens(1)).To(Equal(int64(1)))
		Expect(pages.EstimateTokens(8)).To(Equal(int64(2)))
		Expect(pages.EstimateTokens(9)).To(Equal(int64(3)))
	})

	It("keeps the budget in the database, shared by two meters", func() {
		db, err := sqlitedb.Open("file:"+filepath.Join(GinkgoT().TempDir(), "u.db")+"?_busy_timeout=5000", &gorm.Config{})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() {
			if raw, err := db.DB(); err == nil {
				_ = raw.Close()
			}
		})
		store, err := pages.NewGORMUsage(db)
		Expect(err).NotTo(HaveOccurred())
		now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
		a := pages.NewMeter(store).WithNow(func() time.Time { return now })
		b := pages.NewMeter(store).WithNow(func() time.Time { return now })
		lim := pages.GrantLimits{RatePerMinute: 100, DailyTokens: 50}
		ca, err := a.Admit(ctx, key, lim)
		Expect(err).NotTo(HaveOccurred())
		Expect(ca.Reserved).To(Equal(int64(50)))
		_, err = b.Admit(ctx, key, lim)
		Expect(err).To(MatchError(pages.ErrAIBudget), "the other frontend sees the reservation")
		Expect(ca.Settle(ctx, 30)).To(Succeed())
		cb, err := b.Admit(ctx, key, lim)
		Expect(err).NotTo(HaveOccurred())
		Expect(cb.Reserved).To(Equal(int64(20)))
		Expect(cb.Settle(ctx, 30)).To(Succeed())
		used, err := store.Used(ctx, key, "2026-12-30")
		Expect(err).NotTo(HaveOccurred())
		Expect(used).To(Equal(int64(60)))
		_, err = a.Admit(ctx, key, lim)
		Expect(err).To(MatchError(pages.ErrAIBudget))
		other := key
		other.ID = "llama"
		_, err = b.Admit(ctx, other, lim)
		Expect(err).NotTo(HaveOccurred(), "each grant has a budget of its own")
	})
})
