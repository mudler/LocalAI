package application

import (
	"context"
	"errors"
	"slices"

	"github.com/mudler/LocalAI/core/services/addons/delegations"
)

// addonRecords is what goes with an add-on at uninstall: what people delegated
// to it, its reminders and the notifications it put in their inboxes, so a
// package installed later under the same ID starts with none. The
// notification center is looked up at each call.
type addonRecords struct {
	delegations.Store
	a *Application
}

// Addons lists what it can read, with the errors of what it cannot: a store
// that fails must not keep the records of the others from being removed.
func (r addonRecords) Addons(ctx context.Context) ([]string, error) {
	ids, err := r.Store.Addons(ctx)
	errs := []error{err}
	var more []string
	if remind, err := r.a.AddonReminderStore(); err != nil {
		errs = append(errs, err)
	} else {
		found, err := remind.Addons(ctx)
		more, errs = append(more, found...), append(errs, err)
	}
	if r.a.notifier != nil {
		found, err := r.a.notifier.Origins(ctx)
		more, errs = append(more, found...), append(errs, err)
	}
	for _, id := range more {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids, errors.Join(errs...)
}

// DeleteAddon removes each kind of record even when another fails, so that a
// package installed later under the same ID inherits as little as it can. Any
// error still stops the uninstall.
func (r addonRecords) DeleteAddon(ctx context.Context, addonID string) error {
	var errs []error
	// The reminder records go first, so that no pass writes a notice again.
	if remind, err := r.a.AddonReminderStore(); err != nil {
		errs = append(errs, err)
	} else {
		errs = append(errs, remind.DeleteAddon(ctx, addonID))
	}
	if r.a.notifier != nil {
		errs = append(errs, r.a.notifier.DeleteOrigin(ctx, addonID))
	}
	return errors.Join(append(errs, r.Store.DeleteAddon(ctx, addonID))...)
}
