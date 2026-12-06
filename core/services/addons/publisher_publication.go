// SPDX-License-Identifier: MIT
package addons

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
)

// The caller holds mu. Continuity protects both an installed generation and
// retained bytes, independently of whether grant or recovery services exist.
func (m *Manager) checkPublisherContinuity(id string, candidate packages.PackageReceipt) error {
	st := m.journal.Addons[id]
	prev, ok := lastReceipt(st)
	if !candidate.ScopedPublisher() && !prev.ScopedPublisher() {
		return nil
	}
	if candidate.ScopedPublisher() && candidate.PublisherPrincipal() == "" {
		return &FailureCause{Code: CauseIdentityChanged}
	}
	if (st.Installed || !m.emptyAddonData(id)) && (!ok || !prev.SamePublisher(candidate)) {
		return &FailureCause{Code: CauseIdentityChanged}
	}
	return nil
}

// A publisher match proves provenance, not permission to install. Repeat the
// owner checks when consuming it, including when no upload is staged on retry.
func (m *Manager) checkPublisherPublication(ctx context.Context, op journalOperation, r packages.PackageReceipt, automatic bool) error {
	if !r.RequiresPublisherLease() {
		return nil
	}
	cmd := op.Command
	if !automatic && (m.admin == nil || m.admin(ctx, op.Actor) != nil) {
		return ErrForbidden
	}
	if cmd.SourceID == zipformat.SourceID && (cmd.Approval == nil || m.grantsLocked.Load()) {
		return ErrForbidden
	}
	if r.Manifest.ID != cmd.AddonID || (cmd.CandidateDigest != "" && r.Digest != cmd.CandidateDigest) || (cmd.Approval != nil && !approvalMatches(*cmd.Approval, r)) || m.breaksRequirement(m.journal.Addons[cmd.AddonID], r) {
		return packages.ErrPublisherPolicy
	}
	s := m.catalog.Sources
	if s == nil || r.Policy == nil || !r.Policy.RequireSignature {
		return packages.ErrPublisherPolicy
	}
	src, known := s.Configured(r.SourceID)
	if known {
		if !src.Enabled || src.Suspended || !src.SameLibrary(catalog.Source{URL: r.SourceURL, Policy: *r.Policy}) {
			return packages.ErrPublisherPolicy
		}
	} else if cmd.SourceID != zipformat.SourceID || !r.NewPublisherLibrary || s.Removed(r.SourceID) || s.URLInUse(r.SourceURL) {
		return packages.ErrPublisherPolicy
	}
	if cmd.SourceID != zipformat.SourceID {
		rel, err := m.catalog.Resolve(ctx, r.SourceID, r.Manifest.ID, r.Selection)
		// A restart drops private index caches. Reverify a cold index rather
		// than trusting the stored rows or refusing an unchanged decision.
		if r.IndexPublisher != nil && errors.Is(err, catalog.ErrUnavailable) {
			rel, err = m.resolveRelease(ctx, LifecycleCommand{SourceID: r.SourceID, AddonID: r.Manifest.ID, Version: r.Selection})
		}
		idx := rel.IndexPublisher()
		if (idx.Revision != 0) != (r.IndexPublisher != nil) || (r.IndexPublisher != nil && *r.IndexPublisher != idx) {
			return packages.ErrPublisherPolicy
		}
		if err != nil || rel.Artifact != r.Reference || rel.Policy != *r.Policy || rel.Requires.FeatureLevel > m.installer.Host.EffectiveFeatureLevel() {
			return packages.ErrPublisherPolicy
		}
		pin, err := catalog.Pin(ctx, rel, m.installer.Lookup)
		if err != nil || pin.Digest != r.Digest {
			return packages.ErrPublisherPolicy
		}
	}
	return nil
}

// A cached receipt is not a stage. Compare it to the sealed receipt under
// the owner's package root before reusing its verification or starting it.
func (m *Manager) resumePublisher(ctx context.Context, op journalOperation, r packages.PackageReceipt, automatic bool) (func(), error) {
	if err := m.checkPublisherContinuity(op.Command.AddonID, r); err != nil {
		return nil, err
	}
	if err := m.checkPublisherPublication(ctx, op, r, automatic); err != nil {
		return nil, err
	}
	if err := m.admit(r); err != nil {
		return nil, err
	}
	rootPath, err := filepath.Abs(m.installer.Root)
	if err != nil || filepath.Dir(r.Directory) != rootPath || !strings.HasPrefix(filepath.Base(r.Directory), "package-stage-") {
		return nil, packages.ErrPackage
	}
	root, err := openPackageRoot(r.Directory)
	if err != nil {
		return nil, packages.ErrPackage
	}
	defer root.Close()
	info, err := root.Lstat("receipt.json")
	if err != nil || !info.Mode().IsRegular() {
		return nil, packages.ErrPackage
	}
	raw, err := fs.ReadFile(root.FS(), "receipt.json")
	want, _, encErr := packages.EncodeReceipt(r)
	if err != nil || encErr != nil || !bytes.Equal(raw, want) {
		return nil, packages.ErrPackage
	}
	return m.installer.HoldPublisher(ctx, r)
}
