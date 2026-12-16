// SPDX-License-Identifier: MIT
package studio

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
)

// A refusal of a watch source reads like an add-on that is not installed.
const (
	noSourcePrefix = "no installed add-on called "
	noSourceFormat = noSourcePrefix + "%q reports changes"
)

// addonAccess is Connectors.addonAllowed for the trigger host, with
// TriggerOptions.Access.
func (h *Triggers) addonAccess(ctx context.Context, user, addonID string) error {
	return checkAddonAccess(ctx, h.o.Access, user, addonID)
}

// checkWatchAccess refuses to arm a stored watch whose source its owner may
// not use. Any other trigger passes.
func (h *Triggers) checkWatchAccess(ctx context.Context, t triggers.Trigger) error {
	if !t.IsWatch() {
		return nil
	}
	err := h.addonAccess(ctx, t.Owner, t.Source)
	if errors.Is(err, connectors.ErrForbidden) {
		return bad(noSourceFormat, t.Source)
	}
	return err
}

// pauseRefused stores an update that only switches off a watch whose source
// its owner may not use; any other update gets the refusal. Only the switch is
// stored, so nothing else can ride along. The caller holds the write lock.
func (h *Triggers) pauseRefused(ctx context.Context, old triggers.Trigger, in TriggerInput, refusal error) (triggers.Trigger, error) {
	if d := in.Delivery; d != nil && (!asksSamePlace(old.Route, *d) || (d.Mode != "" && d.Mode != old.Route.ModeOrDefault())) {
		return triggers.Trigger{}, refusal
	}
	in.keepSource = true
	t, err := h.build(ctx, old.Owner, in)
	if err != nil || !onlyPauses(old, t) {
		return triggers.Trigger{}, refusal
	}
	paused := old
	paused.Enabled, paused.Touched = false, old.Touched || old.Outcome != ""
	paused = triggers.Arm(&old, paused, h.o.Clock())
	if err := h.o.Store.PutTrigger(ctx, paused); err != nil {
		return triggers.Trigger{}, err
	}
	if old.Enabled {
		h.holdReminders(ctx, paused)
	}
	h.Notify()
	return paused, nil
}

// onlyPauses says whether the built definition differs from the stored watch
// in nothing but being off. An empty list and none are the same.
func onlyPauses(old, built triggers.Trigger) bool {
	if built.Enabled {
		return false
	}
	// What a definition does not carry stays as it is stored.
	built.ID, built.Route, built.Secret, built.Since, built.Enabled = old.ID, old.Route, old.Secret, old.Since, old.Enabled
	built.Outcome, built.OutcomeAt, built.Touched = old.Outcome, old.OutcomeAt, old.Touched
	rule := func(w *triggers.WatchRule) triggers.WatchRule {
		var r triggers.WatchRule
		if w != nil {
			r = *w
		}
		if len(r.Types) == 0 {
			r.Types = nil
		}
		return r
	}
	if !reflect.DeepEqual(rule(old.Watch), rule(built.Watch)) {
		return false
	}
	old.Watch, built.Watch = nil, nil
	a, b := reflect.ValueOf(old), reflect.ValueOf(built)
	for i := range a.NumField() {
		x, y := a.Field(i), b.Field(i)
		if k := x.Kind(); (k == reflect.Slice || k == reflect.Map) && x.Len() == 0 && y.Len() == 0 {
			continue
		}
		if !reflect.DeepEqual(x.Interface(), y.Interface()) {
			return false
		}
	}
	return true
}

// checkRestored refuses an undo that would switch on, or bring back switched
// on, a watch of a refused add-on.
func (h *Triggers) checkRestored(ctx context.Context, live, t triggers.Trigger) error {
	if live.IsWatch() && !t.IsWatch() {
		return nil // the undo makes it another kind of trigger
	}
	return h.checkWatchAccess(ctx, t)
}

// errAccessUnchecked is what a run says when the check cannot answer: the
// error of the store is for the log, not for the owner.
var errAccessUnchecked = errors.New("the access to the add-on could not be checked")

// checkRunSource holds the runs of a watch and of its reminders to the owner's
// add-ons: they start from the clock or by hand too, not only from an event. A
// refusal skips the run; a check that cannot answer fails it. Neither switches
// anything off. The source of a plain event trigger is the name that a sender
// chose, not an add-on, so it is not asked.
func (h *Triggers) checkRunSource(ctx context.Context, t triggers.Trigger) error {
	if t.IsReminder() {
		w, err := h.o.Store.GetTrigger(ctx, t.Reminder.ParentID)
		switch {
		case errors.Is(err, triggers.ErrNotFound):
			return nil // the watch is gone: the run goes on as for any reminder
		case err != nil:
			h.log.Warn("studio: could not read the watch of a reminder", "reminder", t.ID, "error", err)
			return errAccessUnchecked
		}
		t = w
	}
	if !t.IsWatch() {
		return nil
	}
	err := h.addonAccess(ctx, t.Owner, t.Source)
	switch {
	case errors.Is(err, connectors.ErrForbidden):
		return &triggers.SkipError{Reason: fmt.Sprintf(noSourceFormat, t.Source)}
	case err != nil:
		h.log.Warn("studio: could not check the add-on of a watch", "watch", t.ID, "error", err)
		return errAccessUnchecked
	}
	return nil
}

// refusedSource says whether a run was skipped by checkRunSource.
func refusedSource(reason string) bool { return strings.HasPrefix(reason, noSourcePrefix) }
