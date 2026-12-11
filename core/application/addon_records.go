package application

import (
	"context"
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

func (r addonRecords) Addons(ctx context.Context) ([]string, error) {
	ids, err := r.Store.Addons(ctx)
	if err != nil {
		return nil, err
	}
	remind, err := r.a.AddonReminderStore()
	if err != nil {
		return nil, err
	}
	more, err := remind.Addons(ctx)
	if err != nil {
		return nil, err
	}
	if r.a.notifier != nil {
		origins, err := r.a.notifier.Origins(ctx)
		if err != nil {
			return nil, err
		}
		more = append(more, origins...)
	}
	for _, id := range more {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (r addonRecords) DeleteAddon(ctx context.Context, addonID string) error {
	remind, err := r.a.AddonReminderStore()
	if err != nil {
		return err
	}
	// The records go first, so that no pass writes a notice again.
	if err := remind.DeleteAddon(ctx, addonID); err != nil {
		return err
	}
	if r.a.notifier != nil {
		if err := r.a.notifier.DeleteOrigin(ctx, addonID); err != nil {
			return err
		}
	}
	return r.Store.DeleteAddon(ctx, addonID)
}
