// SPDX-License-Identifier: MIT
package reminders

import (
	"cmp"
	"slices"
	"time"
)

// Send is one reminder that is due.
type Send struct {
	Kind  MarkKind
	Thing Thing
	Due   time.Time // the planned instant; part of the mark
	Start time.Time // start of the occurrence
	Late  bool      // after downtime, thing not begun
	// Missed is a reminder after downtime of a thing that has begun: inbox only.
	Missed bool
	// Quiet is an overdue update, or a chat copy that the summary replaces.
	Quiet bool
}

// Summary is the morning list of one person for one resource.
type Summary struct {
	Due            time.Time
	Today, Overdue []Thing
}

const (
	// lateGrace is how long after its time a reminder counts as on time: a
	// later pass was held up by a stop of the host.
	lateGrace = 2 * time.Minute
	// morningHour is when an all-day thing is told and an overdue one turns.
	morningHour = 8
	// maxSingle is how many reminders of one pass are still sent one by one.
	maxSingle = 5
)

// occurrence is one time of a thing.
type occurrence struct {
	start time.Time
	at    time.Time // when the reminder at the time is due
	ahead time.Time // zero when the setting asks for none
	end   time.Time // from when the occurrence counts as begun
	day   time.Time // its calendar date, see date
}

// date keeps only the calendar date of t, so dates of different zones compare.
func date(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// clock is the instant of a wall clock time on a date. It is not a number of
// hours from midnight: a day with a change of daylight saving time has 23 or 25.
func clock(day time.Time, days, hour, minute int, loc *time.Location) time.Time {
	y, m, d := day.Date()
	return time.Date(y, m, d+days, hour, minute, 0, 0, loc).UTC()
}

func zone(name string, fallback *time.Location) *time.Location {
	if name != "" {
		if loc, err := time.LoadLocation(name); err == nil {
			return loc
		}
	}
	return fallback
}

// resourceZone is the zone of the most recently changed thing, else the zone
// saved with the setting.
func resourceZone(s Setting, things []Thing) *time.Location {
	saved := zone(s.Zone, time.UTC)
	if len(things) == 0 {
		return saved
	}
	newest := slices.MaxFunc(things, func(a, b Thing) int { return a.Since.Compare(b.Since) })
	return zone(newest.Zone, saved)
}

// ownZone is the zone whose clock times the reminders of a thing. An all-day
// thing with none takes the zone saved with the setting, not that of the
// resource: another report must not move a due time that has a mark.
func ownZone(s Setting, t Thing, local *time.Location) *time.Location {
	if t.AllDay {
		local = zone(s.Zone, time.UTC)
	}
	return zone(t.Zone, local)
}

// ZoneOf is the zone in whose clock a person reads a time of a thing; things
// are those of its resource.
func ZoneOf(s Setting, t Thing, things []Thing) *time.Location {
	return ownZone(s, t, resourceZone(s, things))
}

// occurrences lists At and then Following. local is the zone of the resource,
// for a timed thing with none of its own.
func occurrences(s Setting, t Thing, local *time.Location) []occurrence {
	loc := ownZone(s, t, local)
	// An all-day thing with no zone has the date as written (UTC): reading it
	// in a zone west of UTC would give the day before.
	dates := zone(t.Zone, time.UTC)
	out := make([]occurrence, 0, 1+len(t.Following))
	for _, at := range append([]time.Time{t.At}, t.Following...) {
		o := occurrence{start: at.UTC(), at: at.UTC(), end: at.UTC(), day: date(at.In(loc))}
		if s.LeadMinutes > 0 {
			o.ahead = o.at.Add(-time.Duration(s.LeadMinutes) * time.Minute)
		}
		if t.AllDay {
			o.day = date(at.In(dates))
			o.start = clock(o.day, 0, 0, 0, loc)
			o.end = clock(o.day, 1, 0, 0, loc)
			o.at = clock(o.day, 0, morningHour, 0, loc)
			if s.LeadMinutes > 0 {
				o.ahead = clock(o.day, -1, morningHour, 0, loc)
			}
		}
		out = append(out, o)
	}
	return out
}

// askedFor is the occurrence of the reminder that the person asked to hear
// once more.
func askedFor(m Mark, occ []occurrence) occurrence {
	if m.Kind == MarkAhead {
		for _, o := range occ {
			if !o.at.Before(m.Due) {
				return o
			}
		}
	}
	found := occ[0]
	for _, o := range occ {
		if !o.at.After(m.Due) {
			found = o
		}
	}
	return found
}

type planned struct {
	id   ThingID
	kind MarkKind
	due  time.Time
}

func plannedKey(id ThingID, kind MarkKind, due time.Time) planned {
	return planned{id, kind, stamp(due)}
}

// Plan returns what is due at now for one person and one resource. things are
// the things of that person, marks what was already claimed for them. It
// changes nothing: the caller claims a mark before it delivers.
func Plan(now time.Time, s Setting, things []Thing, marks []Mark) (sends []Send, summary *Summary) {
	done := make(map[planned]bool, len(marks))
	told := map[ThingID][]Mark{}
	for _, m := range marks {
		done[plannedKey(m.ThingID, m.Kind, m.Due)] = true
		told[m.ThingID] = append(told[m.ThingID], m)
	}
	local := resourceZone(s, things)

	// add plans one reminder, unless it is not due yet, was claimed, or its
	// time had passed before the thing or the setting was saved.
	add := func(kind MarkKind, t Thing, due time.Time, o occurrence) {
		key := plannedKey(t.ThingID, kind, due)
		if now.Before(due) || due.Before(t.Since) || due.Before(s.SavedAt) || done[key] {
			return
		}
		send := Send{Kind: kind, Thing: t, Due: due.UTC(), Start: o.start, Quiet: kind == MarkOverdue}
		if kind != MarkOverdue && now.Sub(due) > lateGrace {
			switch {
			case now.Before(o.end):
				send.Late = true
			case kind == MarkAhead && s.AtTime:
				return // the reminder at the time says it was missed
			default:
				send.Missed = true
			}
		}
		done[key] = true
		sends = append(sends, send)
	}

	for _, t := range things {
		occ := occurrences(s, t, local)
		for _, o := range occ {
			if s.AtTime {
				add(MarkAt, t, o.at, o)
			}
			if !o.ahead.IsZero() {
				add(MarkAhead, t, o.ahead, o)
			}
		}
		reminded := false
		for _, m := range told[t.ThingID] {
			if !m.Again.IsZero() {
				add(MarkAgain, t, m.Again, askedFor(m, occ))
			}
			reminded = reminded || m.Kind == MarkAt || m.Kind == MarkAhead
		}
		if reminded && t.Overdue && len(t.Following) == 0 {
			add(MarkOverdue, t, clock(occ[0].day, 1, morningHour, 0, ownZone(s, t, local)), occ[0])
		}
	}
	slices.SortFunc(sends, func(a, b Send) int {
		return cmp.Or(a.Due.Compare(b.Due), cmp.Compare(a.Thing.Key, b.Thing.Key), cmp.Compare(a.Kind, b.Kind))
	})

	due, ok := summaryDue(now, s, local)
	if !ok {
		return sends, nil
	}
	summary, fresh := summarize(due, s, things, local)
	// One summary a day. Its instant moves with its hour and with the zone of
	// the resource, so a mark counts by its date, in that zone or in the one
	// saved with the setting.
	zones := []*time.Location{local, zone(s.Zone, time.UTC)}
	i := slices.IndexFunc(marks, func(m Mark) bool {
		return m.Kind == MarkSummary && slices.ContainsFunc(zones, func(loc *time.Location) bool {
			return date(m.Due.In(loc)).Equal(date(due.In(loc)))
		})
	})
	switch {
	case i >= 0:
		quiet(sends, marks[i].Due, summary)
		return sends, nil
	case fresh:
		quiet(sends, due, summary)
		return sends, summary
	}
	return sends, nil
}

// quiet keeps out of chat the reminders of the summary's time whose thing the
// summary lists. What a person asked to hear once more is always said.
func quiet(sends []Send, due time.Time, sum *Summary) {
	listed := map[ThingID]bool{}
	for _, t := range slices.Concat(sum.Today, sum.Overdue) {
		listed[t.ThingID] = true
	}
	for i, send := range sends {
		if send.Kind != MarkAgain && send.Due.Equal(due) && listed[send.Thing.ThingID] {
			sends[i].Quiet = true
		}
	}
}

const (
	// keepAfter is how long a thing stays after its last occurrence ends.
	keepAfter = 48 * time.Hour
	// keepOverdue is the same for a thing that stays open until it is removed.
	keepOverdue = 400 * 24 * time.Hour
)

// expired reports whether a thing is past keeping.
func expired(now time.Time, t Thing) bool {
	keep := keepAfter
	if t.Overdue {
		keep = keepOverdue
	}
	last := slices.MaxFunc(occurrences(Setting{}, t, time.UTC), func(a, b occurrence) int { return a.end.Compare(b.end) })
	return now.After(last.end.Add(keep))
}

// summaryDue is the time of today's summary, when it has come.
func summaryDue(now time.Time, s Setting, local *time.Location) (time.Time, bool) {
	if !s.Summary {
		return time.Time{}, false
	}
	at, err := time.Parse("15:04", s.SummaryAt)
	if err != nil {
		return time.Time{}, false
	}
	due := clock(now.In(local), 0, at.Hour(), at.Minute(), local)
	return due, !now.Before(due) && !due.Before(s.SavedAt)
}

// summarize lists what the summary of due says. fresh is false when it lists
// nothing that was saved by then: things added later in the day must not make
// up a morning summary.
func summarize(due time.Time, s Setting, things []Thing, local *time.Location) (sum *Summary, fresh bool) {
	today := date(due.In(local))
	type entry struct {
		start time.Time
		thing Thing
	}
	var todays, overdue []entry
	for _, t := range things {
		occ := occurrences(s, t, local)
		if i := slices.IndexFunc(occ, func(o occurrence) bool { return o.day.Equal(today) }); i >= 0 {
			todays = append(todays, entry{occ[i].start, t})
		} else if t.Overdue && len(t.Following) == 0 && occ[0].day.Before(today) {
			overdue = append(overdue, entry{occ[0].start, t})
		} else {
			continue
		}
		fresh = fresh || !due.Before(t.Since)
	}
	sorted := func(entries []entry) []Thing {
		slices.SortFunc(entries, func(a, b entry) int {
			return cmp.Or(a.start.Compare(b.start), cmp.Compare(a.thing.Key, b.thing.Key))
		})
		var out []Thing
		for _, e := range entries {
			out = append(out, e.thing)
		}
		return out
	}
	return &Summary{Due: due, Today: sorted(todays), Overdue: sorted(overdue)}, fresh
}

// Grouped reports whether the reminders of one pass become one notice. Overdue
// updates and reminders asked for once more do not count.
func Grouped(sends []Send) bool {
	n := 0
	for _, s := range sends {
		if s.Kind != MarkOverdue && s.Kind != MarkAgain {
			n++
		}
	}
	return n > maxSingle
}
