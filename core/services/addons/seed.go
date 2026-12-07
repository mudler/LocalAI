// SPDX-License-Identifier: MIT
package addons

// The owner's side of the deployment's preinstall file. The rules of what is
// installed are in core/services/addons/preinstall; this is what they act
// through. Nothing here takes a request: it runs at startup only.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
	"github.com/sigstore/sigstore-go/pkg/root"
)

// PreinstallActor is the actor the journal records for the preinstall.
var PreinstallActor = contract.Actor{UserID: "system:preinstall", CredentialID: "system:preinstall", Mode: "system"} // #nosec G101 -- an actor label, not a credential

// SeedState is what the journal holds of one add-on.
type SeedState struct {
	Installed bool
	// Retained is set when the add-on has data on disk.
	Retained bool
	// Last is the receipt of the installed or last installed package; the
	// zero value when there never was one.
	Last packages.PackageReceipt
}

// StageSeed verifies and stages a signed bundle file, see
// packages.Installer.StageSigned.
func (m *Manager) StageSeed(ctx context.Context, path string, trusted root.TrustedMaterial, required catalog.VerificationPolicy) (packages.StagedPackage, error) {
	m.mu.Lock()
	e := m.check(ctx)
	m.mu.Unlock()
	if e != nil {
		return packages.StagedPackage{}, e
	}
	if trusted == nil {
		return packages.StagedPackage{}, fmt.Errorf("deployment trust is required")
	}
	return m.installer.StageSigned(ctx, path, trusted, &required, nil)
}

// DiscardSeed removes a stage that was not committed.
func (m *Manager) DiscardSeed(staged packages.StagedPackage) {
	if e := m.installer.Discard(staged); e != nil {
		xlog.Debug("Could not discard a preinstall stage", "error", e)
	}
}

// SeedState reports what is recorded of an add-on.
func (m *Manager) SeedState(ctx context.Context, id string) (SeedState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.check(ctx); e != nil {
		return SeedState{}, e
	}
	if m.uncertain || m.runtimeRecoveryRequired {
		return SeedState{}, ErrRecoveryRequired
	}
	st := m.journal.Addons[id]
	out := SeedState{Installed: st.Installed, Retained: m.recovery != nil && m.recovery.HasData(id)}
	out.Last, _ = lastReceipt(st)
	return out, nil
}

// SeedLibrary returns the library the host has under this ID.
func (m *Manager) SeedLibrary(id string) (catalog.Source, bool) {
	if m.catalog.Sources == nil {
		return catalog.Source{}, false
	}
	return m.catalog.Sources.Configured(id)
}

// SeedLibraryRemoved reports whether an administrator removed the library.
func (m *Manager) SeedLibraryRemoved(id string) bool {
	return m.catalog.Sources != nil && m.catalog.Sources.Removed(id)
}

// AddSeedLibrary adds a library of the preinstall file if the host lacks it.
func (m *Manager) AddSeedLibrary(src catalog.Source) error {
	if m.catalog.Sources == nil {
		return catalog.ErrUnavailable
	}
	return m.catalog.Sources.AddIfAbsent(src)
}

type seedKey struct{}

func seedFrom(ctx context.Context) (packages.StagedPackage, bool) {
	s, ok := ctx.Value(seedKey{}).(packages.StagedPackage)
	return s, ok
}

// SubmitSeed installs or upgrades from a stage, through the same lifecycle path
// as every other install: compatibility, host requirements, backup of the data
// and the journal. It consumes the stage.
func (m *Manager) SubmitSeed(ctx context.Context, action string, staged packages.StagedPackage) error {
	r := staged.Receipt()
	defer m.DiscardSeed(staged) // a no-op once committed
	if action != "install" && action != "upgrade" {
		return ErrConflict
	}
	_, e := m.submit(context.WithValue(ctx, seedKey{}, staged), PreinstallActor, LifecycleCommand{
		OperationID: fmt.Sprintf("preinstall-%s-%d", r.Manifest.ID, time.Now().UnixNano()),
		AddonID:     r.Manifest.ID, Action: action, SourceID: r.SourceID, Version: r.Selection,
	}, true)
	// A canceled start says nothing about the bundle.
	if e == nil || ctx.Err() != nil {
		m.mu.Lock()
		defer m.mu.Unlock()
		if re := m.setSeedHeld(r.Manifest.ID, r.Digest, false); re != nil {
			xlog.Warn("Could not clear the record of a preinstall upgrade", "addon", r.Manifest.ID, "error", re)
		}
	}
	return e
}

// failedSeedsFile records, per add-on, the digests of bundles whose data
// upgrade did not complete. Each attempt takes a full backup and prunes older
// ones, an administrator's among them, so a bundle is tried once. The record is
// written before the upgrade, so a crash during it counts as a failure.
const failedSeedsFile = "preinstall-failed.json"

// failedSeeds reads the record. The caller holds mu.
func (m *Manager) failedSeeds() (map[string][]string, error) {
	out := map[string][]string{}
	data, e := os.ReadFile(filepath.Join(m.config.Root, failedSeedsFile))
	if os.IsNotExist(e) {
		return out, nil
	}
	if e == nil {
		e = json.Unmarshal(data, &out)
	}
	if e != nil {
		return nil, fmt.Errorf("read %s: %w", failedSeedsFile, e)
	}
	// "null" decodes to a nil map, which a later write would panic on.
	if out == nil {
		out = map[string][]string{}
	}
	return out, nil
}

// setSeedHeld adds or removes one digest. The caller holds mu.
func (m *Manager) setSeedHeld(id, digest string, held bool) error {
	all, e := m.failedSeeds()
	if e != nil {
		return e
	}
	i := slices.Index(all[id], digest)
	switch {
	case held && i < 0:
		all[id] = append(all[id], digest)
	case !held && i >= 0:
		all[id] = slices.Delete(all[id], i, i+1)
	default:
		return nil
	}
	data, e := json.Marshal(all)
	if e != nil {
		return e
	}
	return durableWrite(filepath.Join(m.config.Root, failedSeedsFile), data)
}

// SeedUpgradeFailed reports whether the data upgrade to this bundle was tried
// and did not complete.
func (m *Manager) SeedUpgradeFailed(ctx context.Context, id, digest string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.check(ctx); e != nil {
		return false, e
	}
	all, e := m.failedSeeds()
	return slices.Contains(all[id], digest), e
}

// checkSeed refuses a stage that may not take the place of what is recorded.
// The caller holds mu.
func (m *Manager) checkSeed(id string, staged packages.StagedPackage) error {
	st := m.journal.Addons[id]
	last, ok := lastReceipt(st)
	if staged.Receipt().Manifest.ID != id {
		return logOnly("the bundle holds another add-on")
	}
	if !ok || !(st.Installed || (m.recovery != nil && m.recovery.HasData(id))) {
		return nil
	}
	if e := recovery.CheckCompatible(last, staged.Receipt()); e != nil {
		return logOnly("the bundle is not compatible with the installed package: " + e.Error())
	}
	if e := recovery.CheckSigner(last, staged); e != nil {
		return logOnly("the bundle has another signer than the installed package")
	}
	relation := FileRelation(true, last.Manifest.Version, staged.Receipt().Manifest.Version)
	if relation == FileDowngrade || (st.Installed && relation != FileUpgrade) {
		return logOnly("the bundle is not newer than the installed package or the one that last used the data")
	}
	return nil
}

// SetPreinstallFailures records why entries of the preinstall file failed at
// this start. It is an observation of this process, never durable.
func (m *Manager) SetPreinstallFailures(f []apps.PreinstallFailure) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.preinstallFailures = slices.Clone(f)
}

// PreinstallFailures returns them to an administrator.
func (m *Manager) PreinstallFailures(ctx context.Context, actor contract.Actor) ([]apps.PreinstallFailure, error) {
	if e := m.authorize(ctx, actor); e != nil {
		return nil, e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.preinstallFailures), nil
}

// BoundCause is the text of an error as the owner log takes it: one bounded
// line without credentials.
func BoundCause(e error) string { return boundCause(e.Error()) }
