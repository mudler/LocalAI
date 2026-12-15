// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
)

// A move gives the data of an add-on that was installed from an unsigned file
// upload to a signed package of a library. Every other change of publisher
// stays refused. It is a decision of a person: only the host access routes,
// which take an administrator's own browser session, set LifecycleCommand.MoveFrom.

// Refusals of a move. A data format that goes back is CauseDataFormat.
const (
	// CauseMoveSource: the installed package or retained data is not from an
	// unsigned file upload.
	CauseMoveSource = "move_source_not_upload"
	// CauseMoveTarget: the target is not a signed entry of a configured library.
	CauseMoveTarget = "move_target_unverified"
	// CauseMoveAddon: the target is another add-on.
	CauseMoveAddon = "move_other_addon"
	// CauseMoveOlder: the target version is older.
	CauseMoveOlder = "move_version_older"
	// CauseMovePublisher: an earlier generation was signed by someone else, so
	// the move could give that publisher's data to another one.
	CauseMovePublisher = "move_other_publisher"
)

// SourceMoveRecord is what the install journal keeps of a move.
type SourceMoveRecord struct {
	FromOrigin  string `json:"fromOrigin"`
	FromVersion string `json:"fromVersion"`
	FromDigest  string `json:"fromDigest"`
	ToSourceID  string `json:"toSourceId"`
	ToSigner    string `json:"toSigner,omitempty"`
	ToVersion   string `json:"toVersion"`
	ToDigest    string `json:"toDigest"`
	By          string `json:"by"`
	At          string `json:"at"`
}

// MovePreview is what the confirmation of a move shows.
type MovePreview struct {
	// PreviousReceipt binds the confirmation to the installed package, or to
	// the package that wrote the retained data.
	PreviousReceipt string `json:"previousReceipt"`
	// FromOrigin, FromVersion and FromDigest are of that package.
	FromOrigin  string `json:"fromOrigin"`
	FromVersion string `json:"fromVersion"`
	FromDigest  string `json:"fromDigest"`
	// ToSourceID and ToSourceName are the library that gets the data.
	ToSourceID   string `json:"toSourceId"`
	ToSourceName string `json:"toSourceName"`
}

// MoveRefusalMessage is the text of a refused move, "" for any other code.
func MoveRefusalMessage(code string) string {
	switch code {
	case CauseMoveSource:
		return "Only the data of an add-on installed from an unsigned file upload can move to a library"
	case CauseMoveTarget:
		return "The data can move only to a signed package of a configured library"
	case CauseMoveAddon:
		return "The library package is another add-on"
	case CauseMoveOlder:
		return "The library offers an older version than the one that wrote the data"
	case CauseMovePublisher:
		return "Another publisher signed an earlier version of this add-on, so its data cannot move"
	case CauseDataFormat:
		return "The library package cannot read the data of this add-on"
	}
	return ""
}

// moveFingerprint identifies the whole previous receipt and whether it is
// installed, so a change between preview and apply is seen.
func moveFingerprint(st Status) string {
	r, ok := lastReceipt(st)
	if !ok {
		return ""
	}
	b, _, e := packages.EncodeReceipt(r)
	if e != nil {
		return ""
	}
	sum := sha256.Sum256(fmt.Appendf(b, " installed=%t", st.Installed))
	return hex.EncodeToString(sum[:])
}

// mayMove holds a move to a person's decision: never the owner's own work (an
// automatic update, a deployment seed, a queued run), never under a lock of
// the grants, and always with an approval bound to a reviewed library package.
func (m *Manager) mayMove(ctx context.Context, cmd LifecycleCommand, owner bool) bool {
	_, seeded := seedFrom(ctx)
	ap := cmd.Approval
	return !owner && !seeded && !m.grantsLocked.Load() && (cmd.Action == "install" || cmd.Action == "upgrade") &&
		cmd.SourceID != zipformat.SourceID && cmd.ExpectedDigest == "" && cmd.CandidateDigest == "" &&
		ap != nil && ap.Digest != "" && ap.ReviewedSourceID == cmd.SourceID && ap.ReviewedSourceFingerprint != "" && !ap.FromIndex && !ap.Unpinned
}

// checkMove is the rule of a move for a verified candidate. The caller holds mu.
func (m *Manager) checkMove(id, from string, next packages.PackageReceipt) *FailureCause {
	st := m.journal.Addons[id]
	prev, ok := lastReceipt(st)
	if !ok || m.recovery == nil || (!st.Installed && !m.recovery.HasData(id)) {
		return &FailureCause{Code: CauseMoveSource}
	}
	if from != "" && moveFingerprint(st) != from {
		return &FailureCause{Code: CauseMoveSource, detail: errors.New("the previous package changed after the confirmation")}
	}
	if e := recovery.CheckMove(prev, next); e != nil {
		code := CauseMoveSource
		switch {
		case errors.Is(e, recovery.ErrMoveTarget):
			code = CauseMoveTarget
		case errors.Is(e, recovery.ErrIdentityChanged):
			code = CauseMoveAddon
		case errors.Is(e, recovery.ErrMoveOlder):
			code = CauseMoveOlder
		case errors.Is(e, recovery.ErrIncompatibleFormat):
			code = CauseDataFormat
		}
		return &FailureCause{Code: code, detail: e}
	}
	if next.Manifest.ID != id {
		return &FailureCause{Code: CauseMoveAddon}
	}
	if m.catalog.Sources == nil {
		return &FailureCause{Code: CauseMoveTarget}
	}
	if src, known := m.catalog.Sources.Configured(next.SourceID); !known || !src.Enabled || src.Suspended {
		return &FailureCause{Code: CauseMoveTarget, detail: errors.New("the library is not configured and enabled")}
	}
	// An upload can replace a signed package that has no data files yet, while
	// the choices people made for it stay. So an upload in between must not
	// launder a move from one publisher to another. A file that was allowed
	// once with an unverified publisher was signed by someone nobody can
	// compare with, so it never matches.
	for _, g := range st.Generations {
		if (g.Receipt.Signed() || g.Receipt.Verification == packages.ManualVerification) && !samePublisher(g.Receipt, next) {
			return &FailureCause{Code: CauseMovePublisher}
		}
	}
	return nil
}

// samePublisher compares who signed two packages. An enrolled publisher is its
// principal; any other signer is the library and policy its grants are bound to.
func samePublisher(a, b packages.PackageReceipt) bool {
	if a.ScopedPublisher() || b.ScopedPublisher() {
		return a.SamePublisher(b)
	}
	return a.GrantKey() != "" && a.GrantKey() == b.GrantKey()
}

// moveRecord is the journal entry of a move that is about to run.
func (m *Manager) moveRecord(actor contract.Actor, st Status, next packages.PackageReceipt) *SourceMoveRecord {
	prev, _ := lastReceipt(st)
	return &SourceMoveRecord{FromOrigin: prev.Origin, FromVersion: prev.Manifest.Version, FromDigest: prev.Digest,
		ToSourceID: next.SourceID, ToSigner: next.Signer, ToVersion: next.Manifest.Version, ToDigest: next.Digest,
		By: actor.UserID, At: time.Now().UTC().Format(time.RFC3339)}
}

// PreviewMove stages the target of a move, checks the rule against what is
// installed or retained now and returns what the confirmation shows. It
// changes no state. A refusal is a *FailureCause.
func (m *Manager) PreviewMove(ctx context.Context, sourceID, addonID, version string) (HostAccessRelease, MovePreview, error) {
	var none HostAccessRelease
	if m.installer == nil || m.grantsLocked.Load() {
		return none, MovePreview{}, ErrForbidden
	}
	if sourceID == zipformat.SourceID {
		return none, MovePreview{}, &FailureCause{Code: CauseMoveTarget}
	}
	r, e := m.resolveRelease(ctx, LifecycleCommand{SourceID: sourceID, AddonID: addonID, Version: version})
	if e != nil {
		return none, MovePreview{}, e
	}
	// A library that requires no signature has nothing to verify, so its
	// package is not downloaded at all.
	if !r.Policy.RequireSignature {
		return none, MovePreview{}, &FailureCause{Code: CauseMoveTarget}
	}
	rc, e := m.stageReceipt(ctx, r)
	if e != nil {
		return none, MovePreview{}, e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e = m.check(ctx); e != nil {
		return none, MovePreview{}, e
	}
	if cause := m.checkMove(addonID, "", rc); cause != nil {
		return none, MovePreview{}, cause
	}
	st := m.journal.Addons[addonID]
	prev, _ := lastReceipt(st)
	out := releaseOf(rc)
	out.Installed = st.Installed
	src, _ := m.catalog.Sources.Configured(rc.SourceID)
	return out, MovePreview{PreviousReceipt: moveFingerprint(st), FromOrigin: prev.Origin, FromVersion: prev.Manifest.Version,
		FromDigest: prev.Digest, ToSourceID: rc.SourceID, ToSourceName: src.Name}, nil
}

// moveTargets lists the signed library entries that offer an uploaded add-on,
// one per library, without a download. The preview applies the whole rule to
// the verified package; this only decides whether the page offers it.
func (m *Manager) moveTargets(ctx context.Context, installed packages.PackageReceipt) []apps.MoveTarget {
	if m.catalog.Sources == nil {
		return nil
	}
	var out []apps.MoveTarget
	for _, src := range m.catalog.Sources.Entries() {
		if src.Kind != catalog.KindAddon || !src.Enabled || src.Suspended || !src.Policy.RequireSignature {
			continue
		}
		releases, e := m.catalog.Releases(ctx, src.ID, installed.Manifest.ID)
		if e != nil {
			continue
		}
		var best *apps.MoveTarget
		for _, r := range releases {
			selection := r.Version
			if r.Mutable && r.Channel != "" {
				selection = r.Channel
			}
			// A development entry carries a label, not the version of its build.
			if !r.Mutable && contract.CompareVersions(r.Version, installed.Manifest.Version) < 0 {
				continue
			}
			if _, e = m.catalog.Resolve(ctx, src.ID, r.ID, selection); e != nil {
				continue
			}
			if best == nil || contract.CompareVersions(r.Version, best.Version) > 0 {
				best = &apps.MoveTarget{SourceID: src.ID, SourceName: src.Name, Version: r.Version, Selection: selection}
			}
		}
		if best != nil {
			out = append(out, *best)
		}
	}
	return out
}
