// SPDX-License-Identifier: MIT
package reminders_test

import (
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/reminders"
	"github.com/mudler/LocalAI/core/services/notify"
)

var _ = Describe("the words of a reminder", func() {
	var w *world
	BeforeEach(func() { w = newWorld() })

	It("writes the notice and the message of a timed thing", func() {
		w.setting("alice")
		w.put(note("1", at(11, 10, 30)))
		w.pass(at(11, 10, 30))
		n := w.rows("alice")[0]
		Expect(n.Title).To(Equal("10:30 · Title 1"))
		Expect(n.Body).To(Equal("Fri 2026-12-11, 10:30 · Home · Detail 1"))
		Expect(w.host.sent[0].text).To(Equal("Notes · Home\nFri 2026-12-11, 10:30\nTitle 1\nDetail 1"))
	})

	It("writes an all-day thing without a time, and skips an empty detail", func() {
		w.setting("alice")
		w.put(note("1", at(11, 0, 0), allDay, func(t *reminders.Thing) { t.Detail = "" }))
		w.pass(at(11, 8, 0))
		n := w.rows("alice")[0]
		Expect(n.Title).To(Equal("Title 1"))
		Expect(n.Body).To(Equal("Fri 2026-12-11 · Home"))
		Expect(w.host.sent[0].text).To(Equal("Notes · Home\nFri 2026-12-11\nTitle 1"))
	})

	It("says Late before the thing begins, and Missed in the inbox only after", func() {
		w.setting("alice", func(s *reminders.Setting) { s.LeadMinutes = 60 })
		w.put(note("1", at(11, 10, 30)))
		w.pass(at(11, 10, 0))
		Expect(w.titles("alice")).To(Equal([]string{"Late · 10:30 · Title 1"}))
		Expect(w.host.sent[0].text).To(ContainSubstring("\nLate · Fri 2026-12-11, 10:30\n"))
		w.put(note("2", at(11, 11, 0)))
		w.setting("alice")
		w.pass(at(11, 12, 0))
		Expect(w.titles("alice")).To(ContainElement("Missed · 11:00 · Title 2"))
		Expect(strings.Join(w.texts(), " ")).NotTo(ContainSubstring("Title 2"))
	})

	It("lists at most 20 lines of a summary, then how many more", func() {
		w.setting("alice", withSummary, func(s *reminders.Setting) { s.AtTime = false })
		w.put(note("late", at(10, 9, 0), overdue))
		for i := range 22 {
			w.put(note(fmt.Sprintf("%02d", i), at(11, 9, i)))
		}
		w.pass(at(11, 8, 0))
		text := w.host.sent[0].text
		Expect(text).To(HavePrefix("Notes · Home\nToday\n09:00 · Title 00\n"))
		Expect(text).To(ContainSubstring("Title 19"))
		Expect(text).NotTo(ContainSubstring("Title 20"))
		Expect(text).To(HaveSuffix("and 3 more"))
		n := w.rows("alice")[0]
		Expect(n.Title).To(Equal("Today · Home"))
		Expect(len([]rune(n.Body))).To(BeNumerically("<=", notify.MaxBodyRunes))
		Expect(n.Body).To(MatchRegexp(`and \d+ more$`))
	})

	It("marks the overdue lines of a summary", func() {
		w.setting("alice", withSummary, func(s *reminders.Setting) { s.AtTime = false })
		w.put(note("late", at(10, 9, 0), overdue))
		w.pass(at(11, 8, 0))
		Expect(w.host.sent[0].text).To(Equal("Notes · Home\nToday\nOverdue · Title late"))
	})

	It("renders Italian for a setting saved in Italian", func() {
		w.setting("alice", func(s *reminders.Setting) { s.Language = "it"; s.LeadMinutes = 60 })
		w.put(note("1", at(11, 10, 30)))
		w.pass(at(11, 10, 0))
		Expect(w.titles("alice")).To(Equal([]string{"In ritardo · 10:30 · Title 1"}))
		Expect(w.host.sent[0].text).To(ContainSubstring("ven 2026-12-11, 10:30"))
		Expect(w.host.sent[0].actions[0].Label).To(Equal("Tra 1 ora"))
	})
})
