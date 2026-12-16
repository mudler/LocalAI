// SPDX-License-Identifier: MIT
package reminders_test

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/reminders"
	"github.com/mudler/LocalAI/pkg/sqlitedb"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// registerStoreContract runs the same specs against every store. open returns
// an empty store and a function that opens the same records again, as a
// restarted process does.
func registerStoreContract(open func() (reminders.Store, func() reminders.Store)) {
	var (
		ctx    context.Context
		s      reminders.Store
		reopen func() reminders.Store
		now    time.Time
	)
	BeforeEach(func() {
		ctx = context.Background()
		s, reopen = open()
		now = time.Date(2026, 12, 3, 10, 0, 0, 123456789, time.UTC)
	})

	id := func(addon, resource, key string) reminders.ThingID {
		return reminders.ThingID{Addon: addon, Resource: resource, Key: key}
	}
	thing := func(tid reminders.ThingID, users ...string) reminders.Thing {
		return reminders.Thing{ThingID: tid, At: now.Add(time.Hour), Following: []time.Time{now.Add(25 * time.Hour)},
			Zone: "Europe/Rome", Title: "Title", Detail: "Detail", Link: "/page", Recipients: users}
	}
	put := func(t reminders.Thing, at time.Time) bool {
		GinkgoHelper()
		moved, err := s.PutThing(ctx, t, at)
		Expect(err).NotTo(HaveOccurred())
		return moved
	}
	one := func(tid reminders.ThingID) reminders.Thing {
		GinkgoHelper()
		list, err := s.Things(ctx, tid.Addon, tid.Resource)
		Expect(err).NotTo(HaveOccurred())
		for _, t := range list {
			if t.ThingID == tid {
				return t
			}
		}
		Fail("no such thing")
		return reminders.Thing{}
	}
	mark := func(token string, tid reminders.ThingID, user string) reminders.Mark {
		return reminders.Mark{Token: token, ThingID: tid, User: user, Kind: reminders.MarkAt, Due: now.Add(time.Hour)}
	}
	claim := func(m reminders.Mark) bool {
		GinkgoHelper()
		won, err := s.Claim(ctx, m)
		Expect(err).NotTo(HaveOccurred())
		return won
	}
	setting := func(user, addon, resource string) reminders.Setting {
		return reminders.Setting{User: user, Addon: addon, Resource: resource, Saved: true, AtTime: true, LeadMinutes: 30,
			Summary: true, SummaryAt: "08:00", Zone: "Europe/Rome", Language: "it", ResourceName: "Mine", SavedAt: now}
	}
	saved := func(list ...reminders.Setting) {
		GinkgoHelper()
		for _, st := range list {
			Expect(s.PutSetting(ctx, st)).To(Succeed())
		}
	}
	count := func(addon, resource string) []int {
		GinkgoHelper()
		r, a, err := s.Count(ctx, addon, resource)
		Expect(err).NotTo(HaveOccurred())
		return []int{r, a}
	}
	marks := func(user, addon, resource string) []reminders.Mark {
		GinkgoHelper()
		list, err := s.Marks(ctx, user, addon, resource)
		Expect(err).NotTo(HaveOccurred())
		return list
	}

	It("reads one thing and the marks of one thing, whoever they are for", func() {
		a, other := id("notes", "r1", "1"), id("notes", "r2", "1")
		put(thing(a, "alice"), now)
		put(thing(other, "alice"), now)
		got, ok, err := s.Thing(ctx, a)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(got).To(Equal(one(a)))
		_, ok, err = s.Thing(ctx, id("notes", "r1", "2"))
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeFalse())
		claim(mark("t1", a, "alice"))
		claim(mark("t2", a, "bob"))
		claim(mark("t3", other, "alice"))
		list, err := s.ThingMarks(ctx, a)
		Expect(err).NotTo(HaveOccurred())
		Expect([]string{list[0].Token, list[1].Token}).To(ConsistOf("t1", "t2"))
		Expect(list).To(HaveLen(2))
	})

	DescribeTable("drops the marks that a change of a thing made wrong",
		func(change func(*reminders.Thing), kept ...string) {
			a := id("notes", "r1", "1")
			t := thing(a, "alice", "bob")
			put(t, now)
			claim(mark("alice", a, "alice"))
			claim(mark("bob", a, "bob"))
			claim(mark("owner", a, "owner"))
			change(&t)
			put(t, now.Add(time.Minute))
			list, err := s.ThingMarks(ctx, a)
			Expect(err).NotTo(HaveOccurred())
			var tokens []string
			for _, m := range list {
				tokens = append(tokens, m.Token)
			}
			Expect(tokens).To(ConsistOf(kept))
		},
		Entry("a new time drops all", func(t *reminders.Thing) { t.At = t.At.Add(time.Hour) }),
		Entry("all day drops all", func(t *reminders.Thing) { t.AllDay = true }),
		Entry("a recipient who leaves loses theirs", func(t *reminders.Thing) { t.Recipients = []string{"bob"} }, "bob", "owner"),
		Entry("a recipient who joins changes nothing", func(t *reminders.Thing) { t.Recipients = []string{"alice", "bob", "carol"} }, "alice", "bob", "owner"),
		Entry("new words change nothing", func(t *reminders.Thing) { t.Title = "Other" }, "alice", "bob", "owner"),
	)

	It("keeps one past mark for each person when a thing rolls forward after its time", func() {
		a := id("notes", "r1", "1")
		t := thing(a, "alice", "bob")
		put(t, now)
		claim(mark("alice", a, "alice"))
		claim(mark("bob", a, "bob"))
		again := mark("again", a, "alice")
		again.Kind = reminders.MarkAhead
		claim(again)
		for range 2 {
			passed := t.At.Add(time.Minute)
			t.At = t.At.Add(24 * time.Hour)
			put(t, passed)
			list, err := s.ThingMarks(ctx, a)
			Expect(err).NotTo(HaveOccurred())
			var users []string
			for _, m := range list {
				Expect(m.Kind).To(Equal(reminders.MarkPast))
				users = append(users, m.User)
			}
			Expect(users).To(ConsistOf("alice", "bob"))
		}
		_, found, err := s.MarkByToken(ctx, "alice")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeFalse())
	})

	It("deletes marks by token, and lists the resources that have things", func() {
		a, b := id("notes", "r1", "1"), id("other", "r2", "1")
		put(thing(a, "alice"), now)
		put(thing(id("notes", "r1", "2"), "alice"), now)
		put(thing(b, "alice"), now)
		Expect(s.Resources(ctx)).To(ConsistOf(
			reminders.ResourceRef{Addon: "notes", Resource: "r1"}, reminders.ResourceRef{Addon: "other", Resource: "r2"}))
		claim(mark("t1", a, "alice"))
		claim(mark("t2", b, "alice"))
		Expect(s.DeleteMarks(ctx)).To(Succeed())
		Expect(s.DeleteMarks(ctx, "t1", "gone")).To(Succeed())
		Expect(marks("alice", "notes", "r1")).To(BeEmpty())
		Expect(marks("alice", "other", "r2")).To(HaveLen(1))
	})

	It("lists the resources, settings and marks that outlive the things", func() {
		a := id("notes", "r1", "1")
		put(thing(a, "alice"), now)
		claim(mark("t1", a, "alice"))
		claim(mark("t2", a, "bob"))
		Expect(s.ExpireThing(ctx, a)).To(Succeed())
		Expect(s.PutSetting(ctx, reminders.Setting{User: "carol", Addon: "notes", Resource: "r2", Dismissed: true})).To(Succeed())
		Expect(s.Resources(ctx)).To(ConsistOf(
			reminders.ResourceRef{Addon: "notes", Resource: "r1"}, reminders.ResourceRef{Addon: "notes", Resource: "r2"}))
		list, err := s.ResourceMarks(ctx, "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		Expect(list).To(HaveLen(2))
		claim(mark("t3", id("other", "r3", "1"), "dan"))
		all, err := s.AllMarks(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(all).To(ConsistOf(HaveField("Token", "t1"), HaveField("Token", "t2"), HaveField("Token", "t3")))
		Expect(s.DeleteMarks(ctx, "t3")).To(Succeed())
		settings, err := s.ResourceSettings(ctx, "notes", "r2")
		Expect(err).NotTo(HaveOccurred())
		Expect(settings).To(HaveLen(1))
		Expect(settings[0].User).To(Equal("carol"))
		Expect(s.ResourceSettings(ctx, "notes", "r1")).To(BeEmpty())
	})

	It("expires a thing and keeps its marks", func() {
		a := id("notes", "r1", "1")
		put(thing(a, "alice"), now)
		claim(mark("t1", a, "alice"))
		Expect(s.ExpireThing(ctx, a)).To(Succeed())
		Expect(s.ExpireThing(ctx, a)).To(Succeed())
		Expect(s.Things(ctx, "notes", "r1")).To(BeEmpty())
		Expect(marks("alice", "notes", "r1")).To(HaveLen(1))
		removed, found, err := s.DeleteThing(ctx, a)
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeFalse())
		Expect(removed).To(HaveLen(1))
	})

	It("keeps things apart by resource", func() {
		a, b := id("notes", "r1", "1"), id("notes", "r2", "1")
		put(thing(a, "u1"), now)
		put(thing(b, "u2"), now)
		Expect(count("notes", "r1")).To(Equal([]int{1, 2}))
		_, found, err := s.DeleteThing(ctx, a)
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())
		Expect(s.Things(ctx, "notes", "r1")).To(BeEmpty())
		Expect(one(b).Recipients).To(Equal([]string{"u2"}))
		_, found, err = s.DeleteThing(ctx, a)
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeFalse())
	})

	It("reads a thing back as it was put", func() {
		a := id("notes", "r1", "1")
		in := thing(a, "u1", "u2")
		in.AllDay, in.Overdue = true, true
		Expect(put(in, now)).To(BeFalse(), "a new thing has not moved")
		got := one(a)
		Expect(got.At).To(BeTemporally("~", in.At, time.Microsecond))
		Expect(got.Since).To(BeTemporally("~", now, time.Microsecond))
		Expect(got.Following).To(HaveLen(1))
		Expect(got.Following[0]).To(BeTemporally("~", in.Following[0], time.Microsecond))
		Expect(got).To(And(HaveField("Zone", "Europe/Rome"), HaveField("AllDay", true), HaveField("Overdue", true),
			HaveField("Title", "Title"), HaveField("Detail", "Detail"), HaveField("Link", "/page"),
			HaveField("Recipients", []string{"u1", "u2"})))
	})

	It("keeps Since when only the title changes", func() {
		a := id("notes", "r1", "1")
		put(thing(a, "u1", "u2"), now)
		before := one(a).Since
		again := thing(a, "u2", "u1")
		again.Title, again.Detail, again.Link, again.Overdue = "Other", "More", "/other", true
		// The same instants, written in another zone.
		again.At = again.At.In(time.FixedZone("x", 3600))
		again.Following[0] = again.Following[0].In(time.FixedZone("x", 3600))
		again.Since = now.Add(24 * time.Hour)
		Expect(put(again, now.Add(time.Minute))).To(BeFalse())
		got := one(a)
		Expect(got.Since).To(Equal(before))
		Expect(got).To(And(HaveField("Title", "Other"), HaveField("Detail", "More"), HaveField("Link", "/other"), HaveField("Overdue", true)))
		Expect(count("notes", "r1")).To(Equal([]int{1, 1}))
	})

	It("moves Since when the time or the recipients change", func() {
		a := id("notes", "r1", "1")
		t := thing(a, "u1")
		put(t, now)
		changes := []func(){
			func() { t.At = t.At.Add(time.Hour) },
			func() { t.AllDay = true },
			func() { t.Zone = "UTC" },
			func() { t.Following = nil },
			func() { t.Recipients = []string{"u1", "u2"} },
			func() { t.Recipients = []string{"u2"} },
		}
		for i, change := range changes {
			change()
			at := now.Add(time.Duration(i+1) * time.Minute)
			Expect(put(t, at)).To(BeTrue(), "change %d", i)
			Expect(one(a).Since).To(BeTemporally("~", at, time.Microsecond), "change %d", i)
		}
	})

	It("claims a mark once", func() {
		a := id("notes", "r1", "1")
		Expect(claim(mark("t1", a, "u1"))).To(BeTrue())
		Expect(claim(mark("t2", a, "u1"))).To(BeFalse())
		same := mark("t3", a, "u1")
		same.Due = same.Due.In(time.FixedZone("x", 3600))
		Expect(claim(same)).To(BeFalse(), "the same instant in another zone")
		s = reopen()
		Expect(claim(mark("t4", a, "u1"))).To(BeFalse(), "after a restart")

		other := mark("t5", a, "u2")
		Expect(claim(other)).To(BeTrue(), "another person")
		kind := mark("t6", a, "u1")
		kind.Kind = reminders.MarkAhead
		Expect(claim(kind)).To(BeTrue(), "another kind")
		due := mark("t7", a, "u1")
		due.Due = due.Due.Add(time.Minute)
		Expect(claim(due)).To(BeTrue(), "another time")
		Expect(claim(mark("t8", id("notes", "r2", "1"), "u1"))).To(BeTrue(), "another resource")
		Expect(claim(mark("t9", id("other", "r1", "1"), "u1"))).To(BeTrue(), "another add-on")
		Expect(claim(mark("t10", id("notes", "r1", "2"), "u1"))).To(BeTrue(), "another thing")
	})

	It("lets only one of many concurrent claims win", func() {
		var wins atomic.Int32
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer GinkgoRecover()
				if claim(mark("t"+string(rune('a'+i)), id("notes", "r1", "1"), "u1")) {
					wins.Add(1)
				}
			}()
		}
		wg.Wait()
		Expect(wins.Load()).To(Equal(int32(1)))
	})

	It("finds a mark by its token and keeps when to send it again", func() {
		a := id("notes", "r1", "1")
		Expect(claim(mark("t1", a, "u1"))).To(BeTrue())
		m, ok, err := s.MarkByToken(ctx, "t1")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(m).To(And(HaveField("ThingID", a), HaveField("User", "u1"), HaveField("Kind", reminders.MarkAt)))
		Expect(m.Due).To(BeTemporally("~", now.Add(time.Hour), time.Microsecond))
		Expect(m.Again.IsZero()).To(BeTrue())

		Expect(s.SetAgain(ctx, "t1", now.Add(2*time.Hour))).To(Succeed())
		s = reopen()
		list := marks("u1", "notes", "r1")
		Expect(list).To(HaveLen(1))
		Expect(list[0].Again).To(BeTemporally("~", now.Add(2*time.Hour), time.Microsecond))
		Expect(marks("u2", "notes", "r1")).To(BeEmpty())
		Expect(marks("u1", "notes", "r2")).To(BeEmpty())

		Expect(s.SetAgain(ctx, "unknown", now)).To(Succeed())
		_, ok, err = s.MarkByToken(ctx, "unknown")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeFalse())
	})

	It("keeps where and when the message of a mark was sent", func() {
		a := id("notes", "r1", "1")
		Expect(claim(mark("t1", a, "u1"))).To(BeTrue())
		m := marks("u1", "notes", "r1")[0]
		Expect(m.Told).To(BeEmpty())
		Expect(m.ToldAt.IsZero()).To(BeTrue())

		Expect(s.SetTold(ctx, "t1", []string{"c1", "c2"}, now.Add(time.Minute))).To(Succeed())
		Expect(s.SetTold(ctx, "unknown", []string{"c1"}, now)).To(Succeed())
		s = reopen()
		m = marks("u1", "notes", "r1")[0]
		Expect(m.Told).To(Equal([]string{"c1", "c2"}))
		Expect(m.ToldAt).To(BeTemporally("~", now.Add(time.Minute), time.Microsecond))
		_, ok, err := s.MarkByToken(ctx, "unknown")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeFalse())
	})

	It("removes a thing's marks with it and returns them", func() {
		a, b, c := id("notes", "r1", "1"), id("notes", "r1", "2"), id("notes", "r2", "1")
		put(thing(a, "u1", "u2"), now)
		for token, m := range map[string]reminders.Mark{"t1": mark("", a, "u1"), "t2": mark("", a, "u2"), "t3": mark("", b, "u1"), "t4": mark("", c, "u1")} {
			m.Token = token
			Expect(claim(m)).To(BeTrue())
		}
		gone, found, err := s.DeleteThing(ctx, a)
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())
		Expect(gone).To(ConsistOf(HaveField("Token", "t1"), HaveField("Token", "t2")))
		for token, want := range map[string]bool{"t1": false, "t2": false, "t3": true, "t4": true} {
			_, ok, err := s.MarkByToken(ctx, token)
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(Equal(want), token)
		}
	})

	It("keeps one setting per person and resource, and lists them all", func() {
		_, ok, err := s.Setting(ctx, "u1", "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeFalse())

		saved(setting("u1", "notes", "r1"), reminders.Setting{User: "u2", Addon: "notes", Resource: "r1", Dismissed: true})
		got, ok, err := s.Setting(ctx, "u1", "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(got.SavedAt).To(BeTemporally("~", now, time.Microsecond))
		want := setting("u1", "notes", "r1")
		want.SavedAt = got.SavedAt
		Expect(got).To(Equal(want))

		dismissed, ok, err := s.Setting(ctx, "u2", "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(dismissed.Dismissed).To(BeTrue())
		Expect(s.Settings(ctx)).To(ConsistOf(HaveField("User", "u1"), HaveField("User", "u2")))

		want.LeadMinutes, want.AtTime, want.Summary = 0, false, false
		saved(want)
		Expect(s.Settings(ctx)).To(ConsistOf(Equal(want), HaveField("User", "u2")))
	})

	It("removes the person's marks of a resource with their setting", func() {
		saved(setting("u1", "notes", "r1"), setting("u2", "notes", "r1"))
		Expect(claim(mark("t1", id("notes", "r1", "1"), "u1"))).To(BeTrue())
		Expect(claim(mark("t2", id("notes", "r2", "1"), "u1"))).To(BeTrue())
		Expect(claim(mark("t3", id("notes", "r1", "1"), "u2"))).To(BeTrue())
		Expect(s.DeleteSetting(ctx, "u1", "notes", "r1")).To(Succeed())
		Expect(s.Settings(ctx)).To(ConsistOf(HaveField("User", "u2")))
		Expect(marks("u1", "notes", "r1")).To(BeEmpty())
		Expect(marks("u1", "notes", "r2")).To(HaveLen(1))
		Expect(marks("u2", "notes", "r1")).To(HaveLen(1))
		Expect(s.DeleteSetting(ctx, "u9", "notes", "r1")).To(Succeed())
	})

	It("removes everything of a user, a resource and an add-on", func() {
		Expect(s.Addons(ctx)).To(BeEmpty())
		places := [][2]string{{"notes", "r1"}, {"notes", "r2"}, {"other", "r1"}}
		for i, p := range places {
			put(thing(id(p[0], p[1], "1"), "u1", "u2"), now)
			for _, u := range []string{"u1", "u2"} {
				saved(setting(u, p[0], p[1]))
				Expect(claim(mark(u+string(rune('a'+i)), id(p[0], p[1], "1"), u))).To(BeTrue())
			}
		}
		Expect(s.Addons(ctx)).To(ConsistOf("notes", "other"))

		Expect(s.DeleteUser(ctx, "u1")).To(Succeed())
		Expect(s.Settings(ctx)).To(HaveLen(3))
		Expect(s.Settings(ctx)).To(HaveEach(HaveField("User", "u2")))
		for _, p := range places {
			Expect(marks("u1", p[0], p[1])).To(BeEmpty())
			Expect(marks("u2", p[0], p[1])).To(HaveLen(1))
			Expect(count(p[0], p[1])[0]).To(Equal(1), "a thing belongs to its resource, not to a person")
		}

		Expect(s.DeleteResource(ctx, "notes", "r1")).To(Succeed())
		Expect(count("notes", "r1")).To(Equal([]int{0, 1}))
		Expect(marks("u2", "notes", "r1")).To(BeEmpty())
		Expect(s.Settings(ctx)).To(HaveLen(2))
		Expect(marks("u2", "notes", "r2")).To(HaveLen(1))
		Expect(count("other", "r1")).To(Equal([]int{1, 1}))

		Expect(s.DeleteAddon(ctx, "notes")).To(Succeed())
		Expect(count("notes", "r2")).To(Equal([]int{0, 0}))
		Expect(marks("u2", "notes", "r2")).To(BeEmpty())
		Expect(s.Settings(ctx)).To(ConsistOf(HaveField("Addon", "other")))
		Expect(marks("u2", "other", "r1")).To(HaveLen(1))
		Expect(s.Addons(ctx)).To(ConsistOf("other"))
	})
}

var _ = Describe("the file store", func() {
	registerStoreContract(func() (reminders.Store, func() reminders.Store) {
		path := filepath.Join(GinkgoT().TempDir(), "sub", "reminders.json")
		open := func() reminders.Store {
			s, err := reminders.NewFileStore(path)
			Expect(err).NotTo(HaveOccurred())
			return s
		}
		return open(), open
	})

	It("keeps the records in memory without a path", func() {
		s, err := reminders.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		m := reminders.Mark{Token: "t1", ThingID: reminders.ThingID{Addon: "notes", Resource: "r1", Key: "1"}, User: "u1", Kind: reminders.MarkAt, Due: time.Now()}
		Expect(s.Claim(context.Background(), m)).To(BeTrue())
		Expect(s.Claim(context.Background(), m)).To(BeFalse())
	})

	It("does not share its lists with the caller", func() {
		ctx := context.Background()
		s, err := reminders.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		users := []string{"u1"}
		_, err = s.PutThing(ctx, reminders.Thing{ThingID: reminders.ThingID{Addon: "notes", Resource: "r1", Key: "1"}, Recipients: users}, time.Now())
		Expect(err).NotTo(HaveOccurred())
		users[0] = "u2"
		got, err := s.Things(ctx, "notes", "r1")
		Expect(err).NotTo(HaveOccurred())
		got[0].Recipients[0] = "u3"
		Expect(s.Things(ctx, "notes", "r1")).To(ConsistOf(HaveField("Recipients", []string{"u1"})))
	})

	It("claims nothing when the file cannot be written", func() {
		dir := GinkgoT().TempDir()
		blocker := filepath.Join(dir, "blocker")
		s, err := reminders.NewFileStore(filepath.Join(blocker, "reminders.json"))
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(blocker, nil, 0o600)).To(Succeed())
		m := reminders.Mark{Token: "t1", User: "u1", Kind: reminders.MarkAt, Due: time.Now()}
		won, err := s.Claim(context.Background(), m)
		Expect(err).To(MatchError(reminders.ErrUnavailable))
		Expect(won).To(BeFalse())
		_, ok, err := s.MarkByToken(context.Background(), "t1")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeFalse())
	})
})

func gormStore(db *gorm.DB) reminders.Store {
	GinkgoHelper()
	s, err := reminders.NewGormStore(db)
	Expect(err).NotTo(HaveOccurred())
	return s
}

func openSQLite() *gorm.DB {
	GinkgoHelper()
	db, err := sqlitedb.Open(filepath.Join(GinkgoT().TempDir(), "reminders.db"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	Expect(err).NotTo(HaveOccurred())
	sqlDB, err := db.DB()
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(func() { _ = sqlDB.Close() })
	return db
}

// earlierMarkRow is the marks table before it kept where a message was sent.
type earlierMarkRow struct {
	Token    string `gorm:"primaryKey;size:40"`
	Addon    string `gorm:"size:64;uniqueIndex:idx_addon_reminder_mark,priority:1"`
	Resource string `gorm:"size:64;uniqueIndex:idx_addon_reminder_mark,priority:2"`
	ThingKey string `gorm:"size:255;uniqueIndex:idx_addon_reminder_mark,priority:3"`
	UserID   string `gorm:"size:255;uniqueIndex:idx_addon_reminder_mark,priority:4;index"`
	Kind     string `gorm:"size:16;uniqueIndex:idx_addon_reminder_mark,priority:5"`
	Due      int64  `gorm:"uniqueIndex:idx_addon_reminder_mark,priority:6"`
	Again    int64
}

func (earlierMarkRow) TableName() string { return "addon_reminder_marks" }

var _ = Describe("the SQLite store", func() {
	registerStoreContract(func() (reminders.Store, func() reminders.Store) {
		db := openSQLite()
		return gormStore(db), func() reminders.Store { return gormStore(db) }
	})

	It("takes over an existing marks table and its rows", func() {
		ctx := context.Background()
		db := openSQLite()
		Expect(db.AutoMigrate(&earlierMarkRow{})).To(Succeed())
		Expect(db.Create(&earlierMarkRow{Token: "old", Addon: "notes", Resource: "r1", ThingKey: "1", UserID: "u1", Kind: "at", Due: 1}).Error).To(Succeed())

		s := gormStore(db)
		m, ok, err := s.MarkByToken(ctx, "old")
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
		Expect(m.Told).To(BeEmpty())
		Expect(m.ToldAt.IsZero()).To(BeTrue())
		Expect(s.SetTold(ctx, "old", []string{"c1"}, time.Now())).To(Succeed())
		m, _, err = gormStore(db).MarkByToken(ctx, "old")
		Expect(err).NotTo(HaveOccurred())
		Expect(m.Told).To(Equal([]string{"c1"}))
	})

	It("says that it is unavailable when the database is down", func() {
		ctx := context.Background()
		db := openSQLite()
		s := gormStore(db)
		sqlDB, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		Expect(sqlDB.Close()).To(Succeed())

		_, err = s.PutThing(ctx, reminders.Thing{}, time.Now())
		Expect(err).To(MatchError(reminders.ErrUnavailable))
		_, _, err = s.DeleteThing(ctx, reminders.ThingID{})
		Expect(err).To(MatchError(reminders.ErrUnavailable))
		_, err = s.Things(ctx, "notes", "r1")
		Expect(err).To(MatchError(reminders.ErrUnavailable))
		_, _, err = s.Count(ctx, "notes", "r1")
		Expect(err).To(MatchError(reminders.ErrUnavailable))
		Expect(s.PutSetting(ctx, reminders.Setting{})).To(MatchError(reminders.ErrUnavailable))
		_, _, err = s.Setting(ctx, "u1", "notes", "r1")
		Expect(err).To(MatchError(reminders.ErrUnavailable))
		_, err = s.Settings(ctx)
		Expect(err).To(MatchError(reminders.ErrUnavailable))
		Expect(s.DeleteSetting(ctx, "u1", "notes", "r1")).To(MatchError(reminders.ErrUnavailable))
		won, err := s.Claim(ctx, reminders.Mark{Token: "t1"})
		Expect(err).To(MatchError(reminders.ErrUnavailable))
		Expect(won).To(BeFalse())
		_, err = s.Marks(ctx, "u1", "notes", "r1")
		Expect(err).To(MatchError(reminders.ErrUnavailable))
		_, _, err = s.MarkByToken(ctx, "t1")
		Expect(err).To(MatchError(reminders.ErrUnavailable))
		_, err = s.AllMarks(ctx)
		Expect(err).To(MatchError(reminders.ErrUnavailable))
		Expect(s.SetAgain(ctx, "t1", time.Now())).To(MatchError(reminders.ErrUnavailable))
		Expect(s.SetTold(ctx, "t1", []string{"c1"}, time.Now())).To(MatchError(reminders.ErrUnavailable))
		Expect(s.DeleteResource(ctx, "notes", "r1")).To(MatchError(reminders.ErrUnavailable))
		Expect(s.DeleteAddon(ctx, "notes")).To(MatchError(reminders.ErrUnavailable))
		Expect(s.DeleteUser(ctx, "u1")).To(MatchError(reminders.ErrUnavailable))
		_, err = s.Addons(ctx)
		Expect(err).To(MatchError(reminders.ErrUnavailable))
		_, err = s.Resources(ctx)
		Expect(err).To(MatchError(reminders.ErrUnavailable))
		_, err = s.ResourceSettings(ctx, "notes", "r1")
		Expect(err).To(MatchError(reminders.ErrUnavailable))
		_, err = s.ResourceMarks(ctx, "notes", "r1")
		Expect(err).To(MatchError(reminders.ErrUnavailable))
		Expect(s.DeleteMarks(ctx, "t1")).To(MatchError(reminders.ErrUnavailable))
		Expect(s.ExpireThing(ctx, reminders.ThingID{})).To(MatchError(reminders.ErrUnavailable))
	})
})

var _ = Describe("the PostgreSQL store", func() {
	url := os.Getenv("LOCALAI_TEST_POSTGRES_URL")
	if url == "" {
		It("runs the contract suite", func() {
			Skip("LOCALAI_TEST_POSTGRES_URL is not set")
		})
		return
	}
	registerStoreContract(func() (reminders.Store, func() reminders.Store) {
		db, err := gorm.Open(postgres.Open(url), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		Expect(err).NotTo(HaveOccurred())
		sqlDB, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = sqlDB.Close() })
		s := gormStore(db)
		for _, tbl := range []string{"addon_reminder_things", "addon_reminder_settings", "addon_reminder_marks"} {
			Expect(db.Exec("DELETE FROM " + tbl).Error).NotTo(HaveOccurred())
		}
		return s, func() reminders.Store { return gormStore(db) }
	})
})
