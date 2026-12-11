// SPDX-License-Identifier: MIT
package reminders

import (
	"context"
	"errors"
	"slices"
	"time"
)

// ErrUnavailable means the store could not answer.
var ErrUnavailable = errors.New("reminders are unavailable")

// Store keeps the records. Every method is safe for concurrent use; the gorm
// store is also safe across processes.
type Store interface {
	// PutThing adds or replaces a thing. Since stays when At, AllDay, Zone,
	// Following and Recipients are equal, and is now otherwise. moved is true
	// when a known thing got a new Since; a new thing has not moved. In the
	// same step it removes the marks that the change made wrong: all of them
	// for a new time, else those of the people who are no longer recipients.
	// A reminder asked for once more, and a button of it, go with its mark.
	// When the time of the old thing has passed and the new one is later, a
	// MarkPast for each person who stays takes the place of theirs.
	PutThing(ctx context.Context, t Thing, now time.Time) (moved bool, err error)
	// Thing returns one thing.
	Thing(ctx context.Context, id ThingID) (Thing, bool, error)
	// ThingMarks lists the marks of a thing, whoever they are for.
	ThingMarks(ctx context.Context, id ThingID) ([]Mark, error)
	// DeleteThing removes a thing and its marks, and returns the marks.
	DeleteThing(ctx context.Context, id ThingID) (marked []Mark, found bool, err error)
	// ExpireThing removes a thing and keeps its marks, which are how its
	// notices are found if they must be withdrawn later.
	ExpireThing(ctx context.Context, id ThingID) error
	// Things lists the things of a resource.
	Things(ctx context.Context, addon, resource string) ([]Thing, error)
	// Count counts the things of a resource and of the whole add-on.
	Count(ctx context.Context, addon, resource string) (inResource, inAddon int, err error)
	// PutSetting adds or replaces the setting of a person for a resource.
	PutSetting(ctx context.Context, s Setting) error
	// Setting returns the setting of a person for a resource.
	Setting(ctx context.Context, user, addon, resource string) (Setting, bool, error)
	// Settings lists every setting, saved or not.
	Settings(ctx context.Context) ([]Setting, error)
	// DeleteSetting removes a setting and the person's marks in that resource.
	DeleteSetting(ctx context.Context, user, addon, resource string) error
	// Claim adds the mark. It is false when a mark of the same thing, person,
	// kind and time exists: only one caller may send a reminder.
	Claim(ctx context.Context, m Mark) (bool, error)
	// Marks lists the marks of a person in a resource.
	Marks(ctx context.Context, user, addon, resource string) ([]Mark, error)
	// AllMarks lists every mark. The runner reads them once for a pass.
	AllMarks(ctx context.Context) ([]Mark, error)
	// MarkByToken returns one mark.
	MarkByToken(ctx context.Context, token string) (Mark, bool, error)
	// SetAgain sets when to remind once more. A mark that is gone stays gone.
	SetAgain(ctx context.Context, token string, at time.Time) error
	// SetTold records the connections that got the message with the buttons of
	// a mark, and when. A mark that is gone stays gone.
	SetTold(ctx context.Context, token string, chats []string, at time.Time) error
	// DeleteResource removes the things, settings and marks of a resource.
	DeleteResource(ctx context.Context, addon, resource string) error
	// DeleteAddon removes everything of an add-on, for an uninstall.
	DeleteAddon(ctx context.Context, addonID string) error
	// DeleteUser removes the settings and marks of a person. Things belong to
	// their resource and stay.
	DeleteUser(ctx context.Context, user string) error
	// DeleteMarks removes the marks with these tokens.
	DeleteMarks(ctx context.Context, tokens ...string) error
	// Resources lists the resources that have a record: a thing, a setting,
	// saved or not, or a mark.
	Resources(ctx context.Context) ([]ResourceRef, error)
	// ResourceSettings lists the settings of a resource, saved or not.
	ResourceSettings(ctx context.Context, addon, resource string) ([]Setting, error)
	// ResourceMarks lists the marks of a resource, whoever they are for,
	// those of things that are gone too.
	ResourceMarks(ctx context.Context, addon, resource string) ([]Mark, error)
	// Addons lists the add-ons that have a record.
	Addons(ctx context.Context) ([]string, error)
}

// stamp keeps whole microseconds in UTC, which every database keeps as given,
// so a time compares equal after a round trip.
func stamp(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// clean returns t as it is stored, with lists of its own.
func (t Thing) clean() Thing {
	t.At, t.Since = stamp(t.At), stamp(t.Since)
	t.Following = slices.Clone(t.Following)
	for i := range t.Following {
		t.Following[i] = stamp(t.Following[i])
	}
	t.Recipients = slices.Clone(t.Recipients)
	return t
}

// sameSchedule reports whether t reminds the same people at the same times as
// old. The order of the recipients carries no meaning.
func (t Thing) sameSchedule(old Thing) bool {
	sorted := func(s []string) []string { return slices.Sorted(slices.Values(s)) }
	return t.At.Equal(old.At) && t.AllDay == old.AllDay && t.Zone == old.Zone &&
		slices.EqualFunc(t.Following, old.Following, time.Time.Equal) &&
		slices.Equal(sorted(t.Recipients), sorted(old.Recipients))
}

// retimed reports whether t is at another time than old, which makes every
// reminder of old wrong. The zone of a timed thing does not move its instant.
func (t Thing) retimed(old Thing) bool {
	return !t.At.Equal(old.At) || t.AllDay != old.AllDay || (t.AllDay && t.Zone != old.Zone)
}

// left reports whether the change from old to t takes the thing away from user.
func (t Thing) left(old Thing, user string) bool {
	return slices.Contains(old.Recipients, user) && !slices.Contains(t.Recipients, user)
}

// rolled reports whether t, written at now, only goes on to a later time after
// that of old has passed, as a repeating thing does. What was said of old
// stays true.
func (t Thing) rolled(old Thing, now time.Time) bool {
	return old.At.Before(now) && t.At.After(old.At)
}

// outdated reports whether the change from old to t ends the mark m. People
// who join, or new words, take nothing away from anybody.
func (t Thing) outdated(old Thing, m Mark) bool {
	return t.left(old, m.User) || (m.Kind != MarkPast && t.retimed(old))
}

// withdrawn reports whether the notice of an outdated mark is now wrong.
func (t Thing) withdrawn(old Thing, m Mark, now time.Time) bool {
	return t.outdated(old, m) && (t.left(old, m.User) || !t.rolled(old, now))
}

// past returns the marks that take the place of the outdated ones among marks
// whose notices stay: one for each person, as a thing has one notice. Its new
// token makes the buttons of the old reminder name nothing.
func (t Thing) past(old Thing, marks []Mark, now time.Time) (out []Mark) {
	has := map[string]bool{}
	for _, m := range marks {
		has[m.User] = has[m.User] || (m.Kind == MarkPast && !t.outdated(old, m))
	}
	for _, m := range marks {
		if has[m.User] || !t.outdated(old, m) || t.withdrawn(old, m, now) {
			continue
		}
		has[m.User] = true
		out = append(out, Mark{Token: newToken(), ThingID: m.ThingID, User: m.User, Kind: MarkPast, Due: m.Due}.clean())
	}
	return out
}

// replacing prepares t, written at now, to take the place of old, which is nil
// for a new thing.
func (t Thing) replacing(old *Thing, now time.Time) (Thing, bool) {
	t = t.clean()
	if old != nil && t.sameSchedule(*old) {
		t.Since = old.Since
		return t, false
	}
	t.Since = stamp(now)
	return t, old != nil
}

func (s Setting) clean() Setting {
	s.SavedAt = stamp(s.SavedAt)
	return s
}

func (m Mark) clean() Mark {
	m.Due, m.Again, m.ToldAt = stamp(m.Due), stamp(m.Again), stamp(m.ToldAt)
	m.Told = slices.Clone(m.Told)
	return m
}
