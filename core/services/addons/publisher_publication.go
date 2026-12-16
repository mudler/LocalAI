// SPDX-License-Identifier: MIT
package addons

import (
	"bytes"
	"context"
	"encoding/json"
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
func (m *Manager) checkPublisherContinuity(cmd LifecycleCommand, candidate packages.PackageReceipt) error {
	id := cmd.AddonID
	// A move replaces continuity with its own, narrower rule.
	if cmd.MoveFrom != "" {
		if cause := m.checkMove(id, cmd.MoveFrom, candidate); cause != nil {
			return cause
		}
		return nil
	}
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
	if err := m.checkPublisherSource(ctx, op, r); err != nil {
		return err
	}
	return m.checkPublisherCaller(ctx, op, r, automatic)
}

func (m *Manager) checkPublisherCaller(ctx context.Context, op journalOperation, r packages.PackageReceipt, automatic bool) error {
	if !r.RequiresPublisherLease() {
		return nil
	}
	if !automatic && (m.admin == nil || m.admin(ctx, op.Actor) != nil) {
		return ErrForbidden
	}
	return nil
}

func (m *Manager) checkPublisherSource(ctx context.Context, op journalOperation, r packages.PackageReceipt) error {
	if !r.RequiresPublisherLease() {
		return nil
	}
	cmd := op.Command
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
	if err := m.checkPublisherContinuity(op.Command, r); err != nil {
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

// The existing publisher lease already fences publisher changes. Do not take
// it again. Validate against an optimistic source snapshot, then exclude
// source writers through fixed-source application and the final journal write.
func (m *Manager) holdPublication(ctx context.Context, op journalOperation, automatic bool) (func(), error) {
	if op.Status.Phase != string(lifecyclePrepared) || (op.Command.Action != "install" && op.Command.Action != "upgrade") {
		return nil, nil
	}
	if op.Next == nil {
		return nil, ErrConfiguration
	}
	r, ok := currentReceipt(*op.Next)
	if !ok {
		return nil, ErrConfiguration
	}
	if !r.RequiresPublisherLease() {
		return nil, nil
	}
	sources := m.catalog.Sources
	if sources == nil {
		return nil, packages.ErrPublisherPolicy
	}
	rev := sources.PublicationRevision()
	if err := m.checkPublisherSource(ctx, op, r); err != nil {
		return nil, err
	}
	if op.FixedSources != nil || r.Manifest.LibrarySources != nil {
		if r.PublisherPrincipal() == "" || !m.approvedFileSources(op.Command, r) || op.ManualApproval != nil ||
			!sameFixedSourceJSON(op.FixedSources, r.Manifest.LibrarySources) || m.applyLibraries == nil {
			return nil, packages.ErrPublisherPolicy
		}
	}
	// Check the journaled caller after all resolver I/O and after waiting for
	// writers, before any source mutation. The publisher lease is still held.
	release, current, err := sources.PreparePublication(rev, op.FixedSources, func() error {
		return m.checkPublisherCaller(ctx, op, r, automatic)
	})
	if !current {
		return nil, packages.ErrPublisherPolicy
	}
	if err != nil && !errors.Is(err, ErrForbidden) {
		return nil, &FailureCause{Code: "library_sources_refused", detail: err}
	}
	return release, err
}

// Journal serialization can change insignificant whitespace in a raw manifest.
// Compare the original tokens, including ordering and whitespace inside strings.
func sameFixedSourceJSON(a, b []byte) bool {
	var x, y bytes.Buffer
	return json.Compact(&x, a) == nil && json.Compact(&y, b) == nil && bytes.Equal(x.Bytes(), y.Bytes())
}
