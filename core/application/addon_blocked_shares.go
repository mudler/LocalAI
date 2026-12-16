// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"fmt"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
)

// addonBlockedShares is the owner's answer for the apps list: what was shared
// with the actor in add-ons the actor may not use. An add-on that is not
// installed and enabled is left out, as it is for people who may use it.
func addonBlockedShares(
	refused func(context.Context, contract.Actor) ([]policy.RefusedShare, error),
	enabled func(context.Context) ([]apps.App, error),
	names func(context.Context, []string) (map[string]string, error),
) func(context.Context, contract.Actor) ([]apps.BlockedShare, error) {
	return func(ctx context.Context, actor contract.Actor) ([]apps.BlockedShare, error) {
		shares, err := refused(ctx, actor)
		if err != nil || len(shares) == 0 {
			return nil, err
		}
		list, err := enabled(ctx)
		if err != nil {
			return nil, fmt.Errorf("enabled add-ons: %w: %w", gateway.ErrUnavailable, err)
		}
		byID := make(map[string]apps.App, len(list))
		for _, a := range list {
			byID[a.ID] = a
		}
		var out []apps.BlockedShare
		for _, s := range shares {
			app, ok := byID[s.AddonID]
			if !ok {
				continue
			}
			// The names decide nothing: the note is still right without them.
			known, err := names(ctx, s.Owners)
			if err != nil {
				xlog.Warn("addon access: cannot read the names of the people who shared", "error", err)
			}
			b := apps.BlockedShare{AddonID: s.AddonID, Title: app.Title, Titles: app.Titles, Count: s.Count}
			for _, id := range s.Owners {
				if n := known[id]; n != "" {
					b.Owners = append(b.Owners, n)
				}
			}
			out = append(out, b)
		}
		return out, nil
	}
}
