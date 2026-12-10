// SPDX-License-Identifier: MIT
package reminders_test

import (
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/reminders"
)

var _ = Describe("Plan", func() {
	rome, err := time.LoadLocation("Europe/Rome")
	if err != nil {
		panic(err)
	}
	local := func(s string) time.Time {
		t, err := time.ParseInLocation("2006-01-02T15:04", s, rome)
		Expect(err).NotTo(HaveOccurred())
		return t
	}
	utc := func(s string) time.Time { return local(s).UTC() }
	long := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	setting := func() reminders.Setting {
		return reminders.Setting{
			User: "ada", Addon: "notes", Resource: "r1", Saved: true,
			AtTime: true, SummaryAt: "08:00", Zone: "Europe/Rome", SavedAt: long,
		}
	}
	id := func(key string) reminders.ThingID {
		return reminders.ThingID{Addon: "notes", Resource: "r1", Key: key}
	}
	timed := func(key, at string) reminders.Thing {
		return reminders.Thing{ThingID: id(key), At: utc(at), Zone: "Europe/Rome", Title: key, Since: long}
	}
	allDay := func(key, day string) reminders.Thing {
		t := timed(key, day+"T00:00")
		t.AllDay = true
		return t
	}
	mark := func(key string, kind reminders.MarkKind, due string) reminders.Mark {
		return reminders.Mark{ThingID: id(key), User: "ada", Kind: kind, Due: utc(due)}
	}
	things := func(t ...reminders.Thing) []reminders.Thing { return t }
	// show makes a plan readable: kind, key, local due and flags.
	show := func(sends []reminders.Send) []string {
		out := []string{}
		for _, s := range sends {
			line := fmt.Sprintf("%s %s %s", s.Kind, s.Thing.Key, s.Due.In(rome).Format("2006-01-02T15:04"))
			if s.Late {
				line += " late"
			}
			if s.Missed {
				line += " missed"
			}
			if s.Quiet {
				line += " quiet"
			}
			out = append(out, line)
		}
		return out
	}
	plan := func(now string, s reminders.Setting, t []reminders.Thing, m ...reminders.Mark) []string {
		sends, _ := reminders.Plan(local(now), s, t, m)
		return show(sends)
	}
	summary := func(now string, s reminders.Setting, t []reminders.Thing, m ...reminders.Mark) *reminders.Summary {
		_, sum := reminders.Plan(local(now), s, t, m)
		return sum
	}
	keys := func(t []reminders.Thing) []string {
		out := []string{}
		for _, x := range t {
			out = append(out, x.Key)
		}
		return out
	}

	DescribeTable("when",
		func(thing func() reminders.Thing, lead int, kind reminders.MarkKind, due time.Time) {
			s := setting()
			s.LeadMinutes = lead
			sends, _ := reminders.Plan(due.Add(-time.Second), s, things(thing()), nil)
			for _, x := range sends {
				Expect(x.Kind).NotTo(Equal(kind))
			}
			sends, _ = reminders.Plan(due, s, things(thing()), nil)
			Expect(sends).To(ContainElement(SatisfyAll(
				HaveField("Kind", kind), HaveField("Due", BeTemporally("==", due)),
				HaveField("Late", false), HaveField("Missed", false), HaveField("Quiet", false))))
		},
		Entry("timed at 10:30", func() reminders.Thing { return timed("a", "2026-12-11T10:30") }, 0,
			reminders.MarkAt, time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC)),
		Entry("lead 60", func() reminders.Thing { return timed("a", "2026-12-11T10:30") }, 60,
			reminders.MarkAhead, time.Date(2026, 12, 11, 8, 30, 0, 0, time.UTC)),
		Entry("all-day", func() reminders.Thing { return allDay("a", "2026-12-11") }, 60,
			reminders.MarkAt, time.Date(2026, 12, 11, 7, 0, 0, 0, time.UTC)),
		Entry("all-day, ahead", func() reminders.Thing { return allDay("a", "2026-12-11") }, 60,
			reminders.MarkAhead, time.Date(2026, 12, 10, 7, 0, 0, 0, time.UTC)),
		Entry("2027-03-28 spring forward", func() reminders.Thing { return allDay("a", "2027-03-28") }, 0,
			reminders.MarkAt, time.Date(2027, 3, 28, 6, 0, 0, 0, time.UTC)),
		Entry("2026-10-25 fall back", func() reminders.Thing { return allDay("a", "2026-10-25") }, 0,
			reminders.MarkAt, time.Date(2026, 10, 25, 7, 0, 0, 0, time.UTC)),
	)

	It("reads an all-day date with no zone as written, on the clock of the resource", func() {
		s := setting()
		s.Zone = "America/New_York"
		t := reminders.Thing{ThingID: id("a"), At: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), AllDay: true, Since: long}
		due := time.Date(2026, 12, 11, 13, 0, 0, 0, time.UTC)
		sends, _ := reminders.Plan(due, s, things(t), nil)
		Expect(sends).To(ConsistOf(HaveField("Due", BeTemporally("==", due))))
	})

	It("gives the start of the occurrence", func() {
		sends, _ := reminders.Plan(local("2026-12-11T08:00"), setting(), things(allDay("a", "2026-12-11")), nil)
		Expect(sends).To(ConsistOf(HaveField("Start", BeTemporally("==", local("2026-12-11T00:00")))))
	})

	It("plans only what the setting asks for", func() {
		s := setting()
		s.AtTime = false
		Expect(plan("2026-12-11T10:30", s, things(timed("a", "2026-12-11T10:30")))).To(BeEmpty())
	})

	It("never plans a marked reminder", func() {
		Expect(plan("2026-12-11T10:30", setting(), things(timed("a", "2026-12-11T10:30")),
			mark("a", reminders.MarkAt, "2026-12-11T10:30"))).To(BeEmpty())
	})

	It("sends nothing whose time had passed when the thing was saved", func() {
		t := timed("a", "2026-12-11T10:30")
		t.Since = utc("2026-12-11T10:31")
		Expect(plan("2026-12-11T10:31", setting(), things(t))).To(BeEmpty())
	})

	It("sends nothing whose time had passed when the setting was saved", func() {
		s := setting()
		s.SavedAt = utc("2026-12-11T10:31")
		s.Summary = true
		t := things(timed("a", "2026-12-11T10:30"))
		Expect(plan("2026-12-11T10:31", s, t)).To(BeEmpty())
		Expect(summary("2026-12-11T10:31", s, t)).To(BeNil())
	})

	It("plans the new time of a moved thing even with a mark for the old one", func() {
		Expect(plan("2026-12-11T11:00", setting(), things(timed("a", "2026-12-11T11:00")),
			mark("a", reminders.MarkAt, "2026-12-11T10:30"))).To(Equal([]string{"at a 2026-12-11T11:00"}))
	})

	It("is on time within the grace", func() {
		Expect(plan("2026-12-11T10:32", setting(), things(timed("a", "2026-12-11T10:30")))).
			To(Equal([]string{"at a 2026-12-11T10:30"}))
	})

	It("is late with a note when the thing has not begun after downtime", func() {
		s := setting()
		s.LeadMinutes = 60
		Expect(plan("2026-12-11T10:00", s, things(timed("a", "2026-12-11T10:30")))).
			To(Equal([]string{"ahead a 2026-12-11T09:30 late"}))
		Expect(plan("2026-12-11T23:59", setting(), things(allDay("b", "2026-12-11")))).
			To(Equal([]string{"at b 2026-12-11T08:00 late"}))
	})

	It("gives one Missed when the thing has begun, and nothing for the lead", func() {
		s := setting()
		s.LeadMinutes = 60
		Expect(plan("2026-12-11T12:00", s, things(timed("a", "2026-12-11T10:30")))).
			To(Equal([]string{"at a 2026-12-11T10:30 missed"}))
		Expect(plan("2026-12-12T00:00", s, things(allDay("b", "2026-12-11")))).
			To(Equal([]string{"at b 2026-12-11T08:00 missed"}))
	})

	It("gives the Missed to the lead when nothing is sent at the time", func() {
		s := setting()
		s.AtTime, s.LeadMinutes = false, 60
		t := things(timed("a", "2026-12-11T10:30"))
		Expect(plan("2026-12-11T12:00", s, t)).To(Equal([]string{"ahead a 2026-12-11T09:30 missed"}))
		Expect(plan("2026-12-11T12:00", s, t, mark("a", reminders.MarkAhead, "2026-12-11T09:30"))).To(BeEmpty())
	})

	It("uses the following times of a repeating thing", func() {
		t := timed("a", "2026-12-11T10:30")
		t.Following = []time.Time{utc("2026-12-12T10:30"), utc("2026-12-13T10:30")}
		Expect(plan("2026-12-12T10:30", setting(), things(t), mark("a", reminders.MarkAt, "2026-12-11T10:30"))).
			To(Equal([]string{"at a 2026-12-12T10:30"}))
	})

	Describe("once more", func() {
		again := func(due, at string) reminders.Mark {
			m := mark("a", reminders.MarkAt, due)
			m.Again = utc(at)
			return m
		}

		It("is due when the person asked, and only once", func() {
			t := things(timed("a", "2026-12-11T10:30"))
			m := again("2026-12-11T10:30", "2026-12-11T11:31")
			Expect(plan("2026-12-11T11:30", setting(), t, m)).To(BeEmpty())
			Expect(plan("2026-12-11T11:31", setting(), t, m)).To(Equal([]string{"again a 2026-12-11T11:31"}))
			Expect(plan("2026-12-11T11:31", setting(), t, m, mark("a", reminders.MarkAgain, "2026-12-11T11:31"))).To(BeEmpty())
		})

		It("is missed after downtime when the thing has begun, and late when not", func() {
			t := things(timed("a", "2026-12-11T10:30"))
			Expect(plan("2026-12-11T15:00", setting(), t, again("2026-12-11T10:30", "2026-12-11T11:31"))).
				To(Equal([]string{"again a 2026-12-11T11:31 missed"}))
			ahead := mark("a", reminders.MarkAhead, "2026-12-11T08:30")
			ahead.Again = utc("2026-12-11T09:30")
			s := setting()
			s.AtTime = false
			Expect(plan("2026-12-11T10:00", s, t, ahead)).To(Equal([]string{"again a 2026-12-11T09:30 late"}))
		})

		It("keeps the occurrence the first reminder was for", func() {
			t := timed("a", "2026-12-11T10:30")
			t.Following = []time.Time{utc("2026-12-12T10:30")}
			sends, _ := reminders.Plan(local("2026-12-11T11:30"), setting(), things(t),
				[]reminders.Mark{again("2026-12-11T10:30", "2026-12-11T11:30")})
			Expect(sends).To(ConsistOf(HaveField("Start", BeTemporally("==", utc("2026-12-11T10:30")))))
		})
	})

	Describe("overdue", func() {
		overdue := func(key string) reminders.Thing {
			t := timed(key, "2026-12-11T10:30")
			t.Overdue = true
			return t
		}
		told := mark("a", reminders.MarkAt, "2026-12-11T10:30")

		It("turns an overdue thing once, quietly, the next day at 08:00", func() {
			t := things(overdue("a"))
			Expect(plan("2026-12-12T07:59", setting(), t, told)).To(BeEmpty())
			Expect(plan("2026-12-12T08:00", setting(), t, told)).To(Equal([]string{"overdue a 2026-12-12T08:00 quiet"}))
			Expect(plan("2026-12-14T12:00", setting(), t, told)).To(Equal([]string{"overdue a 2026-12-12T08:00 quiet"}))
			Expect(plan("2026-12-14T12:00", setting(), t, told, mark("a", reminders.MarkOverdue, "2026-12-12T08:00"))).To(BeEmpty())
		})

		It("does not turn a thing it never told anybody about", func() {
			s := setting()
			s.AtTime = false
			Expect(plan("2026-12-12T08:00", s, things(overdue("a")))).To(BeEmpty())
		})

		It("does not turn a thing that repeats", func() {
			t := overdue("a")
			t.Following = []time.Time{utc("2026-12-18T10:30")}
			Expect(plan("2026-12-12T08:00", setting(), things(t), told)).To(BeEmpty())
		})
	})

	Describe("summary", func() {
		with := func() reminders.Setting {
			s := setting()
			s.Summary = true
			return s
		}

		It("lists today and overdue in the summary; none when both are empty", func() {
			late := timed("late", "2026-12-09T10:00")
			late.Overdue = true
			past := timed("past", "2026-12-09T10:00")
			repeating := timed("weekly", "2026-12-04T09:00")
			repeating.Following = []time.Time{utc("2026-12-11T09:00")}
			t := things(timed("b", "2026-12-11T15:00"), allDay("a", "2026-12-11"), late, past, repeating, timed("c", "2026-12-12T09:00"))
			Expect(summary("2026-12-11T07:59", with(), t)).To(BeNil())
			sum := summary("2026-12-11T08:00", with(), t)
			Expect(sum).NotTo(BeNil())
			Expect(sum.Due).To(BeTemporally("==", local("2026-12-11T08:00")))
			Expect(keys(sum.Today)).To(Equal([]string{"a", "weekly", "b"}))
			Expect(keys(sum.Overdue)).To(Equal([]string{"late"}))
			Expect(summary("2026-12-11T08:00", with(), things(past))).To(BeNil())
			Expect(summary("2026-12-11T08:00", setting(), t)).To(BeNil())
			Expect(summary("2026-12-11T08:00", with(), t,
				reminders.Mark{ThingID: id(""), User: "ada", Kind: reminders.MarkSummary, Due: utc("2026-12-11T08:00")})).To(BeNil())
		})

		It("is not made up later by a thing saved after its time", func() {
			t := timed("a", "2026-12-11T15:00")
			t.Since = utc("2026-12-11T10:00")
			Expect(summary("2026-12-11T10:00", with(), things(t))).To(BeNil())
		})

		It("reads the hour in the zone of the newest thing, else of the setting", func() {
			older := timed("a", "2026-12-11T15:00")
			newer := timed("b", "2026-12-11T16:00")
			newer.Zone, newer.Since = "Europe/London", long.Add(time.Hour)
			Expect(summary("2026-12-11T09:00", with(), things(older, newer)).Due).
				To(BeTemporally("==", local("2026-12-11T09:00")))
			newer.Zone = ""
			Expect(summary("2026-12-11T09:00", with(), things(older, newer)).Due).
				To(BeTemporally("==", local("2026-12-11T08:00")))
		})

		It("keeps the 08:00 reminders out of chat when the summary goes out at 08:00", func() {
			t := things(allDay("a", "2026-12-11"), timed("b", "2026-12-11T07:00"))
			want := []string{"at b 2026-12-11T07:00 missed", "at a 2026-12-11T08:00 quiet"}
			Expect(plan("2026-12-11T08:00", with(), t)).To(Equal(want))
			// Also when the summary was claimed by an earlier pass.
			Expect(plan("2026-12-11T08:00", with(), t,
				reminders.Mark{ThingID: id(""), User: "ada", Kind: reminders.MarkSummary, Due: utc("2026-12-11T08:00")})).To(Equal(want))
		})

		claimedAt := func(due string) reminders.Mark {
			return reminders.Mark{ThingID: id(""), User: "ada", Kind: reminders.MarkSummary, Due: utc(due)}
		}

		It("sends neither twice when a newer thing changes the zone of the resource", func() {
			a := reminders.Thing{ThingID: id("a"), At: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), AllDay: true, Since: long}
			sent := []reminders.Mark{mark("a", reminders.MarkAt, "2026-12-11T08:00"), claimedAt("2026-12-11T08:00")}
			for _, other := range []string{"Europe/London", "America/Los_Angeles", "Asia/Tokyo"} {
				b := timed("b", "2026-12-20T10:00")
				b.Zone, b.Since = other, utc("2026-12-11T08:30")
				sends, sum := reminders.Plan(local("2026-12-11T18:00"), with(), things(a, b), sent)
				Expect(sends).To(BeEmpty(), other)
				Expect(sum).To(BeNil(), other)
			}
		})

		It("sends one summary a day when its hour changes", func() {
			s := with()
			s.SummaryAt = "10:00"
			t := things(timed("a", "2026-12-11T10:00"))
			sends, sum := reminders.Plan(local("2026-12-11T10:00"), s, t, []reminders.Mark{claimedAt("2026-12-11T08:00")})
			Expect(sum).To(BeNil())
			// No summary goes out at 10:00, so nothing replaces the reminder.
			Expect(show(sends)).To(Equal([]string{"at a 2026-12-11T10:00"}))
			Expect(summary("2026-12-12T10:00", s, things(allDay("b", "2026-12-12")),
				claimedAt("2026-12-11T08:00"))).NotTo(BeNil())
		})

		It("keeps in chat what the summary does not list, and what was asked for", func() {
			s := with()
			s.LeadMinutes = 60
			asked := mark("c", reminders.MarkAt, "2026-12-10T08:00")
			asked.Again = utc("2026-12-11T08:00")
			t := things(allDay("a", "2026-12-11"), allDay("b", "2026-12-12"), allDay("c", "2026-12-10"))
			Expect(plan("2026-12-11T08:00", s, t, asked,
				mark("a", reminders.MarkAhead, "2026-12-10T08:00"),
				mark("c", reminders.MarkAhead, "2026-12-09T08:00"))).To(Equal([]string{
				"at a 2026-12-11T08:00 quiet",
				"ahead b 2026-12-11T08:00",
				"again c 2026-12-11T08:00",
			}))
			// Never "again", also for a thing the summary lists.
			asked.ThingID = id("a")
			Expect(plan("2026-12-11T08:00", s, things(allDay("a", "2026-12-11")), asked,
				mark("a", reminders.MarkAt, "2026-12-11T08:00"),
				mark("a", reminders.MarkAhead, "2026-12-10T08:00"))).To(Equal([]string{"again a 2026-12-11T08:00"}))
		})

		It("skips yesterday's summary", func() {
			Expect(summary("2026-12-12T07:00", with(), things(allDay("a", "2026-12-11")))).To(BeNil())
		})
	})

	It("groups six, not five", func() {
		var t []reminders.Thing
		for i := range 5 {
			t = append(t, timed(fmt.Sprint(i), "2026-12-11T10:30"))
		}
		sends, _ := reminders.Plan(local("2026-12-11T10:30"), setting(), t, nil)
		Expect(reminders.Grouped(sends)).To(BeFalse())
		sends = append(sends, reminders.Send{Kind: reminders.MarkAgain}, reminders.Send{Kind: reminders.MarkOverdue})
		Expect(reminders.Grouped(sends)).To(BeFalse())
		sends = append(sends, reminders.Send{Kind: reminders.MarkAhead})
		Expect(reminders.Grouped(sends)).To(BeTrue())
	})
})
