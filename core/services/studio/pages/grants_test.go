package pages_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"

	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/pages"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
)

var _ = Describe("the grants of a page", func() {
	Describe("page.json", func() {
		parse := func(s string) ([]pages.Grant, error) { return pages.ParseGrants(json.RawMessage(s)) }

		It("reads viewer and author grants and fills the defaults", func() {
			got, err := parse(`[{"kind":"model","id":"m1"},{"kind":"agent","id":"a1","mode":"author"},{"kind":"chat"}]`)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(Equal([]pages.Grant{
				{Kind: "model", ID: "m1", Mode: "viewer"},
				{Kind: "agent", ID: "a1", Mode: "author", Limits: &pages.GrantLimits{RatePerMinute: 20, DailyTokens: 50000}},
				{Kind: "chat", Mode: "viewer"},
			}))
		})

		It("has no grants without the block", func() {
			got, err := parse(``)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(BeEmpty())
		})

		DescribeTable("refuses what is not valid",
			func(s string) {
				_, err := parse(s)
				Expect(err).To(MatchError(pages.ErrBadGrant))
			},
			Entry("not an array", `{"kind":"model"}`),
			Entry("an unknown kind", `[{"kind":"image","id":"x"}]`),
			Entry("a model without an id", `[{"kind":"model"}]`),
			Entry("a chat with an id", `[{"kind":"chat","id":"x"}]`),
			Entry("an unknown mode", `[{"kind":"model","id":"x","mode":"admin"}]`),
			Entry("limits on a viewer grant", `[{"kind":"model","id":"x","limits":{"rate_per_minute":5,"daily_tokens":5}}]`),
			Entry("an author chat", `[{"kind":"chat","mode":"author"}]`),
			Entry("a rate over the bound", `[{"kind":"model","id":"x","mode":"author","limits":{"rate_per_minute":601,"daily_tokens":1}}]`),
			Entry("negative tokens", `[{"kind":"model","id":"x","mode":"author","limits":{"rate_per_minute":1,"daily_tokens":-1}}]`),
			Entry("a field it does not know", `[{"kind":"model","id":"x","modee":"author"}]`),
			Entry("the same model twice", `[{"kind":"model","id":"x"},{"kind":"model","id":"x","mode":"author"}]`),
			Entry("a control character in the id", "[{\"kind\":\"model\",\"id\":\"a\\nb\"}]"),
		)

		It("allows at most 16 grants", func() {
			var list []map[string]string
			for i := 0; i < 17; i++ {
				list = append(list, map[string]string{"kind": "model", "id": "m" + strconv.Itoa(i)})
			}
			raw, _ := json.Marshal(list)
			_, err := parse(string(raw))
			Expect(err).To(MatchError(pages.ErrBadGrant))
		})
	})

	Describe("a page of the home", func() {
		ctx := context.Background()
		const owner, name = "ada", "summary"
		meta := func(grants string) string {
			return `{"title":"Summary","grants":` + grants + `}`
		}
		const author = `[{"kind":"model","id":"m1","mode":"author","limits":{"rate_per_minute":5,"daily_tokens":1000}},{"kind":"model","id":"m2"},{"kind":"bad"}]`
		var (
			svc *pages.Service
			fs  *files.Service
			g   *pages.Grants
			now time.Time
		)
		BeforeEach(func() {
			f := newFiles()
			fs = f
			Expect(f.EnsureHome(ctx, owner)).To(Succeed())
			put(f, owner, "/pages/"+name+"/index.html", "<h1>x</h1>")
			put(f, owner, "/pages/"+name+"/page.json", meta(author))
			svc = pages.New(f)
			store, err := pages.NewJSONGrants("")
			Expect(err).NotTo(HaveOccurred())
			now = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
			g = pages.NewGrants(svc, store).WithNow(func() time.Time { return now })
			DeferCleanup(func() { svc = nil })
		})
		rewrite := func(index string) {
			put(fs, owner, "/pages/"+name+"/index.html", index)
		}
		lookup := func(kind, id string) *pages.PublishedGrant {
			p, err := svc.OwnShareState(ctx, owner, name)
			Expect(err).NotTo(HaveOccurred())
			got, err := g.Find(ctx, p.PageID, p.Hash, kind, id)
			Expect(err).NotTo(HaveOccurred())
			return got
		}

		It("exposes the valid grants it declares and leaves out the invalid ones", func() {
			p, err := svc.Get(ctx, owner, name)
			Expect(err).NotTo(HaveOccurred())
			Expect(p.Grants).To(HaveLen(2))
			Expect(p.Grants[0].Mode).To(Equal("author"))
			Expect(p.Grants[0].Limits.DailyTokens).To(Equal(1000))
			Expect(p.Grants[1].Mode).To(Equal("viewer"))
		})

		It("works only after the author publishes, for the version they confirmed", func() {
			Expect(lookup("model", "m1")).To(BeNil())
			pub, err := g.Publish(ctx, owner, name, "model", "m1", nil, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(pub.Limits).To(Equal(pages.GrantLimits{RatePerMinute: 5, DailyTokens: 1000}), "the declared limits are the default")
			got := lookup("model", "m1")
			Expect(got).NotTo(BeNil())
			Expect(got.Owner).To(Equal(owner))
			Expect(got.Limits.RatePerMinute).To(Equal(5))

			rewrite("<h1>changed</h1>")
			Expect(lookup("model", "m1")).To(BeNil(), "a changed page needs a new confirmation")
			st, err := g.State(ctx, owner, name)
			Expect(err).NotTo(HaveOccurred())
			Expect(st.Published).To(HaveLen(1))
			Expect(st.Published[0].Stale).To(BeTrue())

			_, err = g.Publish(ctx, owner, name, "model", "m1", &pages.GrantLimits{RatePerMinute: 9, DailyTokens: 99}, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(lookup("model", "m1").Limits.RatePerMinute).To(Equal(9))
		})

		It("refuses a grant the page does not declare in author mode", func() {
			_, err := g.Publish(ctx, owner, name, "model", "m2", nil, "")
			Expect(err).To(MatchError(pages.ErrNotDeclared), "a viewer grant needs no publish")
			_, err = g.Publish(ctx, owner, name, "model", "other", nil, "")
			Expect(err).To(MatchError(pages.ErrNotDeclared))
			_, err = g.Publish(ctx, owner, name, "model", "m1", &pages.GrantLimits{RatePerMinute: 9999}, "")
			Expect(err).To(MatchError(pages.ErrBadGrant))
			Expect(lookup("model", "m1")).To(BeNil())
		})

		It("binds to the version the author looked at", func() {
			before, err := svc.OwnShareState(ctx, owner, name)
			Expect(err).NotTo(HaveOccurred())
			rewrite("<h1>changed</h1>")
			_, err = g.Publish(ctx, owner, name, "model", "m1", nil, before.Hash)
			Expect(err).To(MatchError(pages.ErrChanged))
			Expect(lookup("model", "m1")).To(BeNil())
		})

		It("is taken back at once, and taking back twice is fine", func() {
			_, err := g.Publish(ctx, owner, name, "model", "m1", nil, "")
			Expect(err).NotTo(HaveOccurred())
			Expect(g.Revoke(ctx, owner, name, "model", "m1")).To(Succeed())
			Expect(lookup("model", "m1")).To(BeNil())
			Expect(g.Revoke(ctx, owner, name, "model", "m1")).To(Succeed())
			evs, err := g.Events(ctx, owner, 10)
			Expect(err).NotTo(HaveOccurred())
			Expect(evs).To(HaveLen(2))
			Expect(evs[0].Action).To(Equal("revoke"))
		})

		It("is taken back by the page's node ID, only for the author who published it", func() {
			_, err := g.Publish(ctx, owner, name, "model", "m1", nil, "")
			Expect(err).NotTo(HaveOccurred())
			p, err := svc.OwnShareState(ctx, owner, name)
			Expect(err).NotTo(HaveOccurred())
			Expect(g.RevokePage(ctx, "someone-else", p.PageID, "model", "m1")).To(Succeed())
			Expect(lookup("model", "m1")).NotTo(BeNil(), "another account takes nothing back")
			Expect(g.RevokePage(ctx, owner, p.PageID, "model", "m1")).To(Succeed())
			Expect(lookup("model", "m1")).To(BeNil())
		})

		It("answers nil for an id that is not a page, and for no hash", func() {
			got, err := g.Find(ctx, 0, "h", "model", "m1")
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(BeNil())
			got, err = g.Find(ctx, 7, "", "model", "m1")
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(BeNil())
		})
	})

	Describe("the store", func() {
		ctx := context.Background()
		at := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
		stores := map[string]func() pages.GrantStore{
			"gorm": func() pages.GrantStore {
				db, err := sqlitedb.Open("file:"+filepath.Join(GinkgoT().TempDir(), "g.db")+"?_busy_timeout=5000", &gorm.Config{})
				Expect(err).NotTo(HaveOccurred())
				DeferCleanup(func() {
					if raw, err := db.DB(); err == nil {
						_ = raw.Close()
					}
				})
				s, err := pages.NewGORMGrants(db)
				Expect(err).NotTo(HaveOccurred())
				return s
			},
			"file": func() pages.GrantStore {
				s, err := pages.NewJSONGrants(GinkgoT().TempDir())
				Expect(err).NotTo(HaveOccurred())
				return s
			},
		}
		for name, open := range stores {
			It(name+": keeps one grant for a page, kind and id, and the audit", func() {
				s := open()
				g := pages.PublishedGrant{Owner: "ada", PageID: 7, Name: "p", Hash: "h1", Kind: "model", ID: "m", Limits: pages.GrantLimits{RatePerMinute: 5, DailyTokens: 50}, ConfirmedAt: at}
				Expect(s.Put(ctx, g, pages.GrantEvent{Owner: "ada", PageID: 7, Action: "publish", At: at})).To(Succeed())
				g.Hash = "h2"
				Expect(s.Put(ctx, g, pages.GrantEvent{Owner: "ada", PageID: 7, Action: "publish", At: at})).To(Succeed())
				got, ok, err := s.Get(ctx, 7, "model", "m")
				Expect(err).NotTo(HaveOccurred())
				Expect(ok).To(BeTrue())
				Expect(got.Hash).To(Equal("h2"))
				Expect(got.Limits.DailyTokens).To(Equal(50))
				_, ok, _ = s.Get(ctx, 8, "model", "m")
				Expect(ok).To(BeFalse(), "another page")
				_, ok, _ = s.Get(ctx, 7, "agent", "m")
				Expect(ok).To(BeFalse(), "another kind")
				list, err := s.List(ctx, 7)
				Expect(err).NotTo(HaveOccurred())
				Expect(list).To(HaveLen(1))

				removed, err := s.Delete(ctx, 7, "model", "m", pages.GrantEvent{Owner: "ada", PageID: 7, Action: "revoke", At: at})
				Expect(err).NotTo(HaveOccurred())
				Expect(removed).To(BeTrue())
				removed, _ = s.Delete(ctx, 7, "model", "m", pages.GrantEvent{Owner: "ada", PageID: 7, Action: "revoke", At: at})
				Expect(removed).To(BeFalse())
				evs, err := s.Events(ctx, "ada", 10)
				Expect(err).NotTo(HaveOccurred())
				Expect(evs).To(HaveLen(3), "a revoke of nothing leaves no line")
				Expect(evs[0].Action).To(Equal("revoke"))
			})
		}
	})
})
