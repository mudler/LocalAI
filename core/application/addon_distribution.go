// SPDX-License-Identifier: MIT
package application

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/library"
	"github.com/mudler/LocalAI/core/services/addons/brandlayer"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/hostgrants"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	"github.com/mudler/LocalAI/core/services/addons/setupstate"
	"github.com/mudler/LocalAI/core/services/addons/userlimit"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/credentials"
	"github.com/mudler/xlog"
)

// addonCredentialsFile holds the registry credentials that add-ons set. It is
// LocalAI's own file, beside the operator's credentials.yaml, which is never
// written.
const addonCredentialsFile = "addon-credentials.yaml"

// addonSetupFile holds which add-ons said that their setup is done.
const addonSetupFile = "addon-setup.json"

// addonUserLimitFile holds the most accounts that add-ons asked for.
const addonUserLimitFile = "addon-user-limit.json"

// addonCredentialOwner is what the managed credentials ask of the add-on
// manager.
type addonCredentialOwner interface {
	CredentialPackage(addonID string) (pkg hostops.Package, enabled bool)
	SetCredentialSync(func(map[string]managedcreds.Installed))
	SetupPage(addonID string) string
	SetSetupState(func() (setupstate.Status, bool))
}

// addonInstanceDir is the folder of a dedicated owner, under the add-on root,
// that holds what add-ons store for the instance. The root is the owner
// volume, so one backup covers all owner state.
const addonInstanceDir = "instance"

// openAddonCredentials opens what add-ons store for the instance, their
// registry credentials, their branding layer and the state of the setup page,
// and ties each to the add-on journal and grants. Every process that owns the
// add-ons opens them: the all-in-one process, one that is combined with a
// distributed deployment, and a dedicated owner. A frontend opens none and so
// never holds a credential. Call it after the host grants are open and before
// Reconcile. A damaged file never stops LocalAI.
//
// A dedicated owner keeps all three under <root>/instance, and needs no
// configuration folder. Any other owner keeps them where a single node always
// did: the credential and setup files in the data folder, the layer in the
// configuration folder.
func (a *Application) openAddonCredentials(m addonCredentialOwner, sources *catalog.Sources) {
	c := a.applicationConfig
	if c.Addons.InstanceID != c.Addons.OwnerID || c.Addons.IsFrontend() {
		return
	}
	dir := c.DataPath
	if dir == "" {
		dir = filepath.Dir(c.Addons.Root)
	}
	if c.Addons.DedicatedOwner {
		// The owner volume is the only place of a dedicated owner. Never
		// fall back to the data or configuration folder: they may be
		// throw-away disks.
		if c.Addons.Root == "" {
			xlog.Warn("The credentials, branding and setup state of add-ons are not kept: the dedicated add-on owner has no add-on root")
			return
		}
		dir = filepath.Join(c.Addons.Root, addonInstanceDir)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			xlog.Warn("The credentials, branding and setup state of add-ons are not kept: the instance folder of the add-on root cannot be created", "error", err)
			return
		}
	}
	store, err := managedcreds.Open(filepath.Join(dir, addonCredentialsFile), credentials.Default(),
		managedcreds.WithAllowed(a.addonCredentialHosts(m)),
		managedcreds.WithOnChange(func() { forgetRegistryReads(c.Context, sources) }))
	if err != nil {
		xlog.Warn("The registry credentials of add-ons are not used: repair or remove the credentials file", "file", filepath.Join(dir, addonCredentialsFile), "error", err)
	}
	a.addonCredentials = store
	a.openAddonBranding(m, dir)
	a.openAddonSetup(m, dir)
	a.openAddonUserLimit(m, dir)
	m.SetCredentialSync(func(installed map[string]managedcreds.Installed) {
		store.Sync(installed)
		if a.addonBranding != nil {
			a.addonBranding.Sync(installed)
		}
		a.addonSetup.Sync(installed)
		a.addonUserLimit.Sync(installed)
	})
}

// openAddonUserLimit reads the limits that add-ons set and makes the lowest the
// maximum number of accounts. The auth code asks for it at each sign-up, so it
// needs no step after the auth database opens.
func (a *Application) openAddonUserLimit(m addonCredentialOwner, dir string) {
	a.addonUserLimit = userlimit.Open(filepath.Join(dir, addonUserLimitFile), a.addonUserLimitKey(m), func(addonID string) bool {
		return a.addonOpsRevoked(addonID, hostops.OpUsersLimitSet)
	})
	auth.SetUserLimitSource(a.addonUserLimit.Max)
}

// addonUserLimitKey answers the key of the package of an add-on that is on and
// holds users.limit.set now, or "".
func (a *Application) addonUserLimitKey(m addonCredentialOwner) func(string) string {
	return func(addonID string) string {
		pkg, enabled := m.CredentialPackage(addonID)
		if !enabled || pkg.Key == "" {
			return ""
		}
		if ok, _ := hostops.ForPackage(a.addonAuthority(), pkg).Allows(addonID, hostops.OpUsersLimitSet); !ok {
			return ""
		}
		return pkg.Key
	}
}

// openAddonSetup reads which setups are done and gives the manager the holder
// of the setup page.
func (a *Application) openAddonSetup(m addonCredentialOwner, dir string) {
	a.addonSetup = setupstate.Open(filepath.Join(dir, addonSetupFile), setupstate.Source{
		Key:        a.addonSetupKey(m),
		Page:       m.SetupPage,
		ApprovedAt: a.addonSetupApproved,
		Revoked: func(addonID string) bool {
			return a.addonOpsRevoked(addonID, hostops.OpSetupComplete, hostops.OpSetupReopen)
		},
	}, a.addonPreinstallOrder())
	m.SetSetupState(a.addonSetup.Status)
}

// addonSetupKey answers the key of the package of an add-on that holds
// setup.complete now, or "". setup.reopen alone gives no page: such a package
// could never finish it and would keep one that can from it.
func (a *Application) addonSetupKey(m addonCredentialOwner) func(string) string {
	return func(addonID string) string {
		pkg, _ := m.CredentialPackage(addonID)
		if pkg.Key == "" {
			return ""
		}
		if ok, _ := hostops.ForPackage(a.addonAuthority(), pkg).Allows(addonID, hostops.OpSetupComplete); !ok {
			return ""
		}
		return pkg.Key
	}
}

// addonSetupApproved is when a person first approved setup.complete for the
// add-on, zero when only the deployment grants it.
func (a *Application) addonSetupApproved(addonID string) time.Time {
	var first time.Time
	g := a.addonGrants
	if g == nil || g.store == nil {
		return first
	}
	for _, op := range g.store.View().Grants[addonID].Ops {
		if op.Name != hostops.OpSetupComplete {
			continue
		}
		if at, err := time.Parse(time.RFC3339, op.At); err == nil && (first.IsZero() || at.Before(first)) {
			first = at
		}
	}
	return first
}

func (a *Application) addonPreinstallOrder() []string {
	var order []string
	for _, e := range a.applicationConfig.AddonPreinstall.Addons {
		order = append(order, e.ID)
	}
	return order
}

// openAddonBranding puts the add-on layer under the branding of this instance.
// It is read before the first request, so the sign-in page shows it.
func (a *Application) openAddonBranding(m addonCredentialOwner, dir string) {
	c := a.applicationConfig
	layer := filepath.Join(c.DynamicConfigsDir, "branding", "addon")
	switch {
	case c.Addons.DedicatedOwner:
		layer = filepath.Join(dir, "branding")
	case c.DynamicConfigsDir == "":
		return
	}
	a.addonBranding = brandlayer.Open(layer, a.addonBrandingKey(m), a.addonBrandingRevoked, a.addonPreinstallOrder())
	c.BrandingLayer = a.addonBranding
}

func (a *Application) addonBrandingRevoked(addonID string) bool {
	return a.addonOpsRevoked(addonID, hostops.OpBrandingSet)
}

// addonOpsRevoked reports a definite revoke or deny of all of ops. It answers
// false while the grants document cannot be trusted: the Authority then
// refuses everything, which takes what was stored out of use, and a passing
// fault must not delete it.
func (a *Application) addonOpsRevoked(addonID string, ops ...string) bool {
	g := a.addonGrants
	if g == nil || g.storeErr != nil || g.store == nil {
		return false
	}
	// Snapshot fails for a store that is closed or in doubt; View would
	// answer an empty document, which reads as a revoke.
	doc, err := g.store.Snapshot(context.Background())
	if err != nil {
		return false
	}
	return !slices.ContainsFunc(ops, func(op string) bool { return !g.floor.Revoked(doc, addonID, op) })
}

// addonBrandingKey answers the key of the package of an add-on that is on and
// holds branding.set now, or "".
func (a *Application) addonBrandingKey(m addonCredentialOwner) func(string) string {
	return func(addonID string) string {
		pkg, enabled := m.CredentialPackage(addonID)
		if !enabled || pkg.Key == "" {
			return ""
		}
		if ok, _ := hostops.ForPackage(a.addonAuthority(), pkg).Allows(addonID, hostops.OpBrandingSet); !ok {
			return ""
		}
		return pkg.Key
	}
}

// addonCredentialHosts asks, for a stored rule, what the credential
// operations ask: the add-on is installed and on, its package holds
// credentials.set now, and these are the hosts it may use. A revoke, a deny
// rule or a changed preinstall file so takes a credential out of use, and a
// call that arrives after an uninstall stores nothing.
func (a *Application) addonCredentialHosts(m addonCredentialOwner) func(string, string) []string {
	return func(addonID, key string) []string {
		pkg, enabled := m.CredentialPackage(addonID)
		if !enabled || key == "" || pkg.Key != key {
			return nil
		}
		auth := hostops.ForPackage(a.addonAuthority(), pkg)
		// A relay token is kept for the hosts of the same scope.
		if !slices.ContainsFunc(contract.CredentialSetOps, func(op string) bool { ok, _ := auth.Allows(addonID, op); return ok }) {
			return nil
		}
		scope := hostops.CredentialScopeOf(auth, addonID)
		if scope.Key != key {
			return nil
		}
		return scope.Hosts
	}
}

// forgetRegistryReads drops what was read from registries with the previous
// credentials, so a listing that was refused is read again with no restart.
func forgetRegistryReads(ctx context.Context, sources *catalog.Sources) {
	gallery.ForgetGalleryIndexes()
	gallery.ForgetGalleryFailures()
	// Both wait for reads that are under way, so neither holds up the caller.
	go gallery.ResetGalleryModelCache()
	if sources != nil {
		go func() {
			if ctx == nil {
				ctx = context.Background()
			}
			if err := sources.RefreshEnabled(ctx); err != nil {
				xlog.Warn("Could not read every library again after a credential change", "error", err)
			}
		}()
	}
}

// registerAddonCredentialOps registers credentials.set, delete and status.
func (a *Application) registerAddonCredentialOps(b *hostops.Broker) error {
	var store hostops.CredentialStore
	if a.addonCredentials != nil {
		store = a.addonCredentials
	}
	var audit hostops.CredentialAudit
	if g := a.addonGrants; g != nil && g.audit != nil {
		audit = func(op, addonID, host, operationID, outcome string) error {
			event := hostgrants.AuditCredentialSet
			if op == hostops.OpCredentialsDelete {
				event = hostgrants.AuditCredentialDelete
			}
			// No By: a System operation is recorded with a zero actor.
			return g.audit.Append(hostgrants.AuditEntry{Event: event, AddonID: addonID, Ops: []string{op}, Host: host, OperationID: operationID, Reason: outcome})
		}
	}
	// Bound verification work per owner; concurrent polls retry rather than queueing pulls.
	slot := make(chan struct{}, 1)
	return hostops.RegisterCredentialsWithProbe(b, store, audit, func(ctx context.Context, id, key string, hosts []string) (json.RawMessage, error) {
		if a.addonManager == nil || a.addonSources == nil {
			return nil, managedcreds.ErrUnavailable
		}
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		default:
			return nil, managedcreds.ErrUnavailable
		}
		raw := a.addonManager.InstalledLibraryRequest(id, key)
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		result := a.addonSources.ProbeFixedSources(ctx, raw, hosts, gallery.CountSignedIndex)
		if !bytes.Equal(raw, a.addonManager.InstalledLibraryRequest(id, key)) {
			result.Ready = false
		}
		for _, row := range result.Sources {
			if row.Kind == catalog.KindAddon {
				continue
			}
			src, ok := a.addonSources.Configured(row.ID)
			if !ok || !library.FixedGalleryActive(src, a.applicationConfig.Galleries, a.applicationConfig.BackendGalleries) {
				result.Ready = false
			}
		}
		return json.Marshal(result)
	})
}
