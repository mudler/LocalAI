// SPDX-License-Identifier: MIT
// Package preinstall installs the add-ons a deployment names in its preinstall
// file from signed bundle files, without a network. A failed entry never stops
// the start: it is logged and reported, and what is installed stays as it is.
package preinstall

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	"github.com/mudler/xlog"
	"github.com/sigstore/sigstore-go/pkg/root"
)

// Failure is why one entry was not applied.
type Failure = apps.PreinstallFailure

// Codes of a Failure.
const (
	CodeTrust    = "trust_root_unreadable"
	CodeBundle   = "bundle_refused"
	CodeMismatch = "bundle_mismatch"
	CodeLibrary  = "library_conflict"
	CodeIdentity = "identity_changed"
	CodeData     = "incompatible_data_format"
	CodeApproval = "host_access_missing"
	CodeInstall  = "install_failed"
	// CodeFailedBefore: the data upgrade to this bundle failed at an earlier
	// start and is not tried again.
	CodeFailedBefore = "upgrade_failed_before"
	CodeDowngrade    = "older_than_data"
)

// Manager is the add-on owner as the preinstall uses it; *addons.Manager.
type Manager interface {
	StageSeed(ctx context.Context, path string, trusted root.TrustedMaterial, required catalog.VerificationPolicy) (packages.StagedPackage, error)
	DiscardSeed(staged packages.StagedPackage)
	SeedState(ctx context.Context, id string) (addons.SeedState, error)
	SeedLibrary(id string) (catalog.Source, bool)
	SeedLibraryRemoved(id string) bool
	AddSeedLibrary(src catalog.Source) error
	SubmitSeed(ctx context.Context, action string, staged packages.StagedPackage) error
	SeedUpgradeFailed(ctx context.Context, id, digest string) (bool, error)
}

// Required is what the preinstall file marks required, as the owner takes it.
// Set it before anything of the file is applied, also when an entry later fails:
// an installed package of the entry's identity stays required.
func Required(p config.AddonPreinstall) []addons.RequiredAddon {
	var out []addons.RequiredAddon
	for _, e := range p.Addons {
		if !e.Required {
			continue
		}
		l := e.Library
		policy := l.SignerPolicy()
		// As a receipt records it: an official package names no signer.
		signer := policy.SignerLabel()
		if catalog.IsOfficialSource(l.ID, l.URL) {
			signer = ""
		}
		// Legacy exact-identity receipts can predate recorded signer policies.
		// A caller pin, however, must match a receipt recording the whole policy.
		binding := ""
		if policy.SourceRepository != "" {
			binding = packages.PolicyLibraryIdentity(l.ID, l.URL, l.Channel, policy)
		}
		out = append(out, addons.RequiredAddon{Binding: binding, ID: e.ID, SourceID: l.ID, SourceURL: l.URL, Channel: l.Channel, Signer: signer})
	}
	return out
}

// Apply runs the whole preinstall and returns the entries that failed.
func Apply(ctx context.Context, m Manager, p config.AddonPreinstall) []Failure {
	return Start(ctx, m, p).Finish(ctx)
}

type entry struct {
	id      string
	library catalog.Source
	staged  packages.StagedPackage
}

// Run is a preinstall between its two steps. Start installs what is missing,
// which needs nothing but the owner and so runs before any add-on process.
// Finish upgrades what is installed, which needs the running owner: a new
// version must start, and data is backed up under the owner's access policy.
type Run struct {
	m        Manager
	upgrades []entry
	// withheld holds the libraries an entry's identity does not agree with.
	// Adding one would let a later start take it as vouched for by the host.
	withheld map[string]bool
	failures []Failure
}

// Start verifies every bundle and installs the add-ons that are missing.
func Start(ctx context.Context, m Manager, p config.AddonPreinstall) *Run {
	r := &Run{m: m, withheld: map[string]bool{}}
	if len(p.Addons) == 0 {
		return r
	}
	trusted, trustErr := loadTrust(p.TrustedRoot)
	// Every bundle is staged before any library is added: whether the host
	// already knew a library decides how the signer is checked.
	var ready []entry
	for _, e := range p.Addons {
		if trustErr != nil {
			r.fail(e.ID, CodeTrust, "The trusted root file of the preinstall cannot be read.", trustErr)
			continue
		}
		if next, ok := r.stage(ctx, e, trusted); ok {
			ready = append(ready, next)
		}
	}
	var install []entry
	var current []entry
	for _, e := range ready {
		state, err := m.SeedState(ctx, e.id)
		if err != nil {
			r.fail(e.id, CodeInstall, "The state of the add-on cannot be read.", err)
			m.DiscardSeed(e.staged)
			continue
		}
		next := e.staged.Receipt()
		replaces := state.Last.Manifest.ID != "" && (state.Installed || state.Retained)
		newer := !state.Installed || addons.FileRelation(true, state.Last.Manifest.Version, next.Manifest.Version) == addons.FileUpgrade
		if !newer {
			// Nothing to install, and no failure. The library is still added
			// when it is the one the installed package came from.
			if state.Last.SourceID != next.SourceID || recovery.CheckSigner(state.Last, e.staged) != nil {
				r.withheld[e.library.ID] = true
			}
			current = append(current, e)
			continue
		}
		if replaces {
			// The signer first: a data format error must not hide it.
			err = recovery.CheckSigner(state.Last, e.staged)
			if err == nil {
				err = recovery.CheckCompatible(state.Last, next)
			}
			if errors.Is(err, recovery.ErrIncompatibleFormat) {
				r.fail(e.id, CodeData, "The bundle cannot read the data of the installed version.", err)
				m.DiscardSeed(e.staged)
				continue
			}
			if err != nil {
				r.withheld[e.library.ID] = true
				r.fail(e.id, CodeIdentity, "The bundle comes from another library, channel or signer than the installed add-on.", err)
				m.DiscardSeed(e.staged)
				continue
			}
		}
		if !state.Installed && replaces && addons.FileRelation(true, state.Last.Manifest.Version, next.Manifest.Version) == addons.FileDowngrade {
			r.fail(e.id, CodeDowngrade, "The bundle is older than the version that last used the retained data.", nil)
			m.DiscardSeed(e.staged)
			continue
		}
		if state.Installed {
			held, err := m.SeedUpgradeFailed(ctx, e.id, next.Digest)
			if err != nil {
				r.fail(e.id, CodeInstall, "The record of failed upgrades cannot be read.", err)
				m.DiscardSeed(e.staged)
				continue
			}
			if held {
				r.fail(e.id, CodeFailedBefore, "The upgrade to this bundle failed before and is not tried again; use another bundle.", nil)
				m.DiscardSeed(e.staged)
				continue
			}
			r.upgrades = append(r.upgrades, e)
		} else {
			install = append(install, e)
		}
	}
	for _, e := range current {
		r.addLibrary(e)
		m.DiscardSeed(e.staged)
	}
	for _, e := range install {
		r.submit(ctx, "install", e)
	}
	return r
}

// Finish upgrades the installed add-ons that have a newer bundle and returns
// every failure of the run.
func (r *Run) Finish(ctx context.Context) []Failure {
	for _, e := range r.upgrades {
		r.submit(ctx, "upgrade", e)
	}
	r.upgrades = nil
	return r.failures
}

func (r *Run) stage(ctx context.Context, e config.AddonPreinstallEntry, trusted root.TrustedMaterial) (entry, bool) {
	l := e.Library
	policy := l.SignerPolicy()
	out := entry{id: e.ID, library: catalog.Source{ID: l.ID, Name: l.ID, URL: l.URL, Enabled: true, Policy: policy}}
	if err := catalog.CheckAddonSource(out.library); err != nil {
		r.fail(e.ID, CodeLibrary, "The library of the preinstall entry is not a usable add-on library.", err)
		return out, false
	}
	// The administrator's removal wins, before anything is installed.
	if r.m.SeedLibraryRemoved(l.ID) {
		r.fail(e.ID, CodeLibrary, "An administrator removed the library of the preinstall entry.", nil)
		return out, false
	}
	if have, ok := r.m.SeedLibrary(l.ID); ok && !have.SameLibrary(out.library) {
		r.fail(e.ID, CodeLibrary, "A library with this ID exists with another address or signer.", nil)
		return out, false
	}
	staged, err := r.m.StageSeed(ctx, e.Bundle, trusted, policy)
	if err != nil {
		reason := "The bundle file cannot be read, or its signature does not match the library of the preinstall entry."
		var refused *bundle.Error
		if errors.As(err, &refused) {
			reason = fmt.Sprintf("The bundle file is refused (%s).", refused.Code)
		}
		r.fail(e.ID, CodeBundle, reason, err)
		return out, false
	}
	got := staged.Receipt()
	if got.Manifest.LibrarySources != nil && (e.LibrarySourcesDigest != got.Digest || got.Digest == "") {
		r.fail(e.ID, CodeApproval, "The deployment has not approved the library sources of this exact package digest.", nil)
		r.m.DiscardSeed(staged)
		return out, false
	}
	if got.Manifest.ID != e.ID || got.SourceID != l.ID || got.SourceURL != l.URL || got.Channel != l.Channel {
		r.fail(e.ID, CodeMismatch, "The bundle is of another add-on, library or channel than the preinstall entry.", nil)
		r.m.DiscardSeed(staged)
		return out, false
	}
	out.staged = staged
	return out, true
}

func (r *Run) submit(ctx context.Context, action string, e entry) {
	if err := r.m.SubmitSeed(ctx, action, e.staged); err != nil {
		var missing *addons.HostRequirementsRefusal
		if errors.As(err, &missing) {
			// Its text names host operations only.
			r.fail(e.id, CodeApproval, missing.Error(), err)
			return
		}
		r.fail(e.id, CodeInstall, "The add-on could not be installed or started; the server log has the cause.", err)
		return
	}
	xlog.Info("Preinstalled an add-on", "addon", e.id, "action", action, "version", e.staged.Receipt().Manifest.Version)
	r.addLibrary(e)
}

func (r *Run) addLibrary(e entry) {
	if e.staged.Receipt().Manifest.LibrarySources != nil || r.withheld[e.library.ID] {
		return
	}
	if err := r.m.AddSeedLibrary(e.library); err != nil {
		r.fail(e.id, CodeLibrary, "The library of the preinstall entry could not be added.", err)
	}
}

func (r *Run) fail(id, code, reason string, err error) {
	detail := reason
	if err != nil {
		detail = addons.BoundCause(err)
	}
	xlog.Error("Could not preinstall an add-on", "addon", id, "code", code, "error", detail)
	r.failures = append(r.failures, Failure{AddonID: id, Code: code, Reason: reason})
}

func loadTrust(path string) (root.TrustedMaterial, error) {
	// Stat first: reading a FIFO would block the start.
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, fmt.Errorf("the trusted root must be a regular file of at most 1 MiB")
	}
	return root.NewTrustedRootFromPath(path)
}
