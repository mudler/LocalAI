// SPDX-License-Identifier: MIT
package reminders

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mudler/LocalAI/core/services/notify"
	"github.com/mudler/LocalAI/core/services/studio/hostmsg"
)

// maxListed is how many lines a list in a notice or message has.
const maxListed = 20

// words writes the reminders of one person for one resource, in the language
// saved with the setting.
type words struct {
	v        hostmsg.Voice
	s        Setting
	resource string
	local    *time.Location
	now      time.Time
}

func newWords(s Setting, resource string, things []Thing, now time.Time) words {
	return words{v: hostmsg.In(s.Language), s: s, resource: resource, local: resourceZone(s, things), now: now}
}

// join puts the parts that say something on one line.
func join(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), " · ")
}

// lines is join with one part to a line.
func lines(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), "\n")
}

func (w words) title(t Thing) string {
	if t.Title == "" {
		return w.v.T("thing.untitled")
	}
	return t.Title
}

// clockOf is the time of day of an occurrence, "" for an all-day thing.
func (w words) clockOf(t Thing, start time.Time) string {
	if t.AllDay {
		return ""
	}
	return start.In(ownZone(w.s, t, w.local)).Format("15:04")
}

func (w words) date(t Thing, start time.Time) string {
	at := start.In(ownZone(w.s, t, w.local))
	key := "thing.datetime"
	if t.AllDay {
		key = "thing.date"
	}
	return w.v.T(key, "weekday", w.v.T("day.short."+strconv.Itoa(int(at.Weekday()))),
		"date", at.Format(time.DateOnly), "time", at.Format("15:04"))
}

func (w words) prefix(send Send) string {
	switch {
	case send.Kind == MarkOverdue:
		return w.v.T("thing.overdue")
	case send.Missed:
		return w.v.T("thing.missed")
	case send.Late:
		return w.v.T("thing.late")
	}
	return ""
}

// notice is the inbox title and body of one reminder.
func (w words) notice(send Send) (title, body string) {
	t := send.Thing
	return join(w.prefix(send), w.clockOf(t, send.Start), w.title(t)),
		join(w.date(t, send.Start), w.resource, t.Detail)
}

func (w words) header(addon string) string { return join(addon, w.resource) }

// message is the chat text of one reminder.
func (w words) message(addon string, send Send) string {
	t := send.Thing
	return lines(w.header(addon), join(w.prefix(send), w.date(t, send.Start)), w.title(t), t.Detail)
}

// list keeps the first lines, at most maxListed and within most runes (0 for
// no bound), and says how many it left out.
func (w words) list(all []string, most int) string {
	for n := min(len(all), maxListed); ; n-- {
		kept := all[:n:n]
		if n < len(all) {
			kept = append(kept, w.v.T("thing.more", "n", len(all)-n))
		}
		out := strings.Join(kept, "\n")
		if n == 0 || most <= 0 || utf8.RuneCountInString(out) <= most {
			return out
		}
	}
}

// groupLines has the date of what is not today's.
func (w words) groupLines(sends []Send) []string {
	var out []string
	for _, send := range sends {
		t := send.Thing
		loc := ownZone(w.s, t, w.local)
		when := w.clockOf(t, send.Start)
		if !date(send.Start.In(loc)).Equal(date(w.now.In(loc))) {
			when = w.date(t, send.Start)
		}
		out = append(out, join(w.prefix(send), when, w.title(t)))
	}
	return out
}

func (w words) groupNotice(sends []Send) (title, body string) {
	return join(w.v.T("thing.group", "n", len(sends)), w.resource),
		w.list(w.groupLines(sends), notify.MaxBodyRunes)
}

func (w words) groupMessage(addon string, sends []Send) string {
	return lines(w.header(addon), w.v.T("thing.group", "n", len(sends)), w.list(w.groupLines(sends), 0))
}

func (w words) summaryLines(sum *Summary) []string {
	today := date(sum.Due.In(w.local))
	var out []string
	for _, t := range sum.Today {
		occ := occurrences(w.s, t, w.local)
		i := max(0, slices.IndexFunc(occ, func(o occurrence) bool { return o.day.Equal(today) }))
		out = append(out, join(w.clockOf(t, occ[i].start), w.title(t)))
	}
	for _, t := range sum.Overdue {
		out = append(out, join(w.v.T("thing.overdue"), w.title(t)))
	}
	return out
}

func (w words) summaryNotice(sum *Summary) (title, body string) {
	return join(w.v.T("thing.today"), w.resource), w.list(w.summaryLines(sum), notify.MaxBodyRunes)
}

func (w words) summaryMessage(addon string, sum *Summary) string {
	return lines(w.header(addon), w.v.T("thing.today"), w.list(w.summaryLines(sum), 0))
}
