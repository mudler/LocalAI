// SPDX-License-Identifier: MIT
package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
	"gorm.io/gorm"
)

// InstalledAddonMeta names the installed add-ons for the administration of
// per-user add-on access. It is empty when add-ons are off, and nil when the
// add-on state cannot be read, which it logs. A frontend runs no add-on
// manager, so it asks the owner through the gateway, as admin, like
// listInstalledAddons.
func (a *Application) InstalledAddonMeta(ctx context.Context, admin contract.Actor) []auth.AddonMeta {
	list, err := a.installedAddonMetas(ctx, admin)
	if err != nil {
		xlog.Warn("cannot list the installed add-ons", "error", err)
		return nil
	}
	return list
}

func (a *Application) installedAddonMetas(ctx context.Context, admin contract.Actor) ([]auth.AddonMeta, error) {
	out := []auth.AddonMeta{}
	if m := a.addonManager; m != nil {
		list, err := m.InstalledSummaries(ctx)
		if err == nil {
			for _, in := range list {
				out = append(out, auth.AddonMeta{ID: in.ID, Title: in.Title, Description: in.Description})
			}
			return out, nil
		}
		if !errors.Is(err, addons.ErrNotOwner) {
			return nil, err
		}
	}
	if a.addonGateway == nil {
		if a.addonManager == nil {
			return out, nil
		}
		return nil, addons.ErrNotOwner
	}
	return ownerInstalled(ctx, a.addonGateway, admin)
}

// studioAddonAccess is the per-user add-on check of the connectors and the
// watches, which run in the background and so pass neither the add-on policy
// nor the gateway. The add-ons feature comes first, as in the gateway: the
// connector routes ask only for the connectors feature, so without it a
// person without add-ons would list and bind the connector kinds of every
// add-on.
// It is nil without accounts, when every add-on is open to the one user.
func (a *Application) studioAddonAccess() func(context.Context, string, string) error {
	db := a.authDB
	if db == nil {
		return nil
	}
	return func(ctx context.Context, principal, addonID string) error {
		// Neither is an account with a list: the API key is an administrator.
		if principal == studio.AnonymousPrincipal || principal == legacyAPIKeyUserID || principal == auth.AddonLocalOwnerID {
			return nil
		}
		// One read of the account answers the feature and the list.
		allowed, err := auth.AddonFeatureAccessOf(ctx, db, principal)
		switch {
		case auth.IsAddonDenied(err):
			return connectors.ErrNoAddonsFeature
		case err != nil:
			return err
		case auth.IsAddonDenied(allowed(addonID)):
			return connectors.ErrForbidden
		}
		return nil
	}
}

// studioFilesAddonAccess is the same check for the reads of the add-on skill
// layer that do not pass the gateway (the skill API reads a skill by add-on
// and name). It is nil without accounts.
func (a *Application) studioFilesAddonAccess() files.AddonAccess {
	check := a.studioAddonAccess()
	if check == nil {
		return nil
	}
	return func(ctx context.Context, principal, addonID string) (bool, error) {
		switch err := check(ctx, principal, addonID); {
		case err == nil:
			return true, nil
		case errors.Is(err, connectors.ErrForbidden):
			return false, nil
		default:
			return false, err
		}
	}
}

// SaveUserAddons saves the add-ons a user may use and then takes away what
// the change removed: the running work and the job leases of the user on
// those add-ons stop on the owner (Gateway.AccessRemoved), and the user's
// connector bindings of them are switched off, the shared ones too. The REST
// route and the assistant tool both save through it.
//
// Only a failed save is an error. A revocation that did not finish is the
// warning it returns: the saved access stands and holds from the next call.
// admin is the administrator who made the change; the owner checks it.
func (a *Application) SaveUserAddons(ctx context.Context, admin contract.Actor, userID string, allowed auth.AddonAllowlist) (string, error) {
	db := a.authDB
	if db == nil {
		return "", errors.New("authentication is off on this server, so there are no users")
	}
	removed, all, err := auth.UpdateAddonAllowlist(db.WithContext(ctx), userID, allowed)
	if err != nil {
		return "", err
	}
	// The change is committed: from here every check reads it. Taking the
	// add-ons away is not the administrator's request any more: it goes on
	// when that request ends. Each step has a bound of its own.
	return a.revokeUserAddons(context.WithoutCancel(ctx), admin, userID, allowed, removed, all), nil
}

// The bounds of taking add-ons away from a user. revokeTimeout bounds the
// reads and the owner, which waits up to its drain bound for the work it
// stops. The connectors are switched off first, within switchOffTimeout, so
// an owner that does not answer does not leave them on.
var (
	revokeTimeout    = time.Minute
	switchOffTimeout = 30 * time.Second
)

// revokeUserAddons takes the add-ons a saved change removed away from the
// user and says, as one sentence, what it could not do.
func (a *Application) revokeUserAddons(base context.Context, admin contract.Actor, userID string, allowed auth.AddonAllowlist, removed []string, all bool) string {
	ctx, cancel := context.WithTimeout(base, revokeTimeout)
	defer cancel()
	var problems []string
	if all {
		installed, err := a.listInstalledAddons(ctx, admin)
		if err != nil {
			xlog.Warn("addon access: cannot list the installed add-ons to take them away", "user", userID, "error", err)
			return "the access was saved, but the installed add-ons could not be read, so running work was not stopped and connectors were not switched off"
		}
		removed = removedAddons(installed, allowed.Addons)
	}
	// Only the add-ons the store refuses now: an administrator keeps every
	// add-on, and an add-on given back meanwhile is not taken.
	var refused []string
	unknown := false
	for _, id := range removed {
		switch err := auth.AddonAllowedUser(ctx, a.authDB, userID, id); {
		case err == nil:
		case auth.IsAddonDenied(err):
			refused = append(refused, id)
		default:
			unknown = true
		}
	}
	if unknown {
		problems = append(problems, "the access of some add-ons could not be read")
	}
	if len(refused) > 0 {
		// The connectors first, on a bound of their own: they need no owner.
		octx, cancelOff := context.WithTimeout(base, switchOffTimeout)
		for _, id := range refused {
			if err := a.switchOffBindings(octx, userID, id); err != nil {
				xlog.Warn("addon access: cannot switch off the connectors of a user", "user", userID, "addon", id, "error", err)
				problems = append(problems, "some connectors of the user could not be switched off")
				break
			}
		}
		cancelOff()
		if g := a.addonGateway; g != nil {
			gctx, cancelOwner := context.WithTimeout(base, revokeTimeout)
			if err := g.AccessRemoved(gctx, admin, userID, refused); err != nil {
				xlog.Warn("addon access: cannot stop the running work of a user", "user", userID, "error", err)
				problems = append(problems, "the running work of the user could not be stopped")
			}
			cancelOwner()
		}
	}
	if len(problems) == 0 {
		return ""
	}
	return "the access was saved, but " + strings.Join(problems, "; ") + ". The removed add-ons are refused from the next call"
}

// switchOffBindings switches off the user's connector bindings of the
// add-on, where this process runs the connector service.
func (a *Application) switchOffBindings(ctx context.Context, userID, addonID string) error {
	if a.bindingsOff != nil {
		return a.bindingsOff(ctx, userID, addonID)
	}
	if c := a.studioConnectorsHook.Load(); c != nil {
		return c.DisableFor(ctx, userID, addonID)
	}
	return nil
}

// removedAddons is what a move from every add-on to the list kept took
// away: the installed add-ons the list does not name.
func removedAddons(installed, kept []string) []string {
	var out []string
	for _, id := range installed {
		if !slices.Contains(kept, id) {
			out = append(out, id)
		}
	}
	return out
}

// listInstalledAddons lists the installed add-ons, or none in a process
// without add-ons. A frontend does not run the add-on manager, so it asks the
// owner through the gateway, as admin: an administrator's save on any
// frontend then takes away the same add-ons as on the owner.
func (a *Application) listInstalledAddons(ctx context.Context, admin contract.Actor) ([]string, error) {
	if a.installedAddons != nil {
		return a.installedAddons(ctx)
	}
	if a.addonManager != nil {
		ids, err := a.addonManager.InstalledIDs(ctx)
		if !errors.Is(err, addons.ErrNotOwner) {
			return ids, err
		}
	}
	if a.addonGateway == nil {
		if a.addonManager == nil {
			return nil, nil
		}
		return nil, addons.ErrNotOwner
	}
	return ownerInstalledAddons(ctx, a.addonGateway, admin)
}

// ownerInstalledAddons reads the IDs of the installed add-ons from the owner
// with the administrators' read addons-installed of the gateway.
func ownerInstalledAddons(ctx context.Context, g *gateway.Gateway, admin contract.Actor) ([]string, error) {
	list, err := ownerInstalled(ctx, g, admin)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(list))
	for _, in := range list {
		ids = append(ids, in.ID)
	}
	return ids, nil
}

// ownerInstalled reads the installed add-ons from the owner with the
// administrators' read addons-installed of the gateway. Each entry of its
// answer is an apps.Installed, which carries the title and the description.
func ownerInstalled(ctx context.Context, g *gateway.Gateway, admin contract.Actor) ([]auth.AddonMeta, error) {
	out, err := g.Dispatch(ctx, admin, contract.Request{OperationID: "access-installed-" + uuid.NewString(), Action: "addons-installed", Arguments: json.RawMessage(`{}`)})
	if err != nil {
		return nil, err
	}
	var list struct {
		Addons []auth.AddonMeta `json:"addons"`
	}
	if err := json.Unmarshal(out.Payload, &list); err != nil {
		return nil, fmt.Errorf("unreadable list of installed add-ons: %w", err)
	}
	if list.Addons == nil {
		list.Addons = []auth.AddonMeta{}
	}
	return list.Addons, nil
}

// addonAccessRevoker is the owner's half of SaveUserAddons (see
// gateway.AccessRevoker). It reads the store again for each add-on, so a
// frontend can only make it stop what the saved access refuses.
type addonAccessRevoker struct {
	db *gorm.DB
	// stop ends the user's work on one add-on.
	stop func(ctx context.Context, userID, addonID string) error
}

func (r addonAccessRevoker) AccessRemoved(ctx context.Context, userID string, addonIDs []string) error {
	var refused []string
	var errs []error
	for _, id := range addonIDs {
		switch err := auth.AddonAllowedUser(ctx, r.db, userID, id); {
		case err == nil:
		case auth.IsAddonDenied(err):
			refused = append(refused, id)
		default:
			errs = append(errs, err)
		}
	}
	// Each stop waits up to the drain bound, so they run side by side.
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, id := range refused {
		wg.Go(func() {
			if err := r.stop(ctx, userID, id); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

// stopUserAddon ends the work of a user on one add-on on the owner: the job
// leases and the requests that run, then the admitted work, which it waits
// for. Work admitted before the save can still begin a request and lease a
// job while it stops, so the leases are ended again after, also when the
// work did not stop in the bound.
func (a *Application) stopUserAddon(ctx context.Context, userID, addonID string) error {
	endLeases := func() {
		if h := a.addonHostOps; h != nil && h.InFlight != nil {
			h.InFlight.EndActor(addonID, userID)
		}
	}
	endLeases()
	defer endLeases()
	if p := a.addonPolicy; p != nil {
		return p.CancelUser(ctx, userID, addonID)
	}
	return nil
}
