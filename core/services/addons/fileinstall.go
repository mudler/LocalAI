// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"errors"
	"slices"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/core/services/addons/uploads"
	"github.com/mudler/LocalAI/pkg/addons/bundle"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
	"github.com/mudler/xlog"
)

// ErrNoFileInstall: this owner has no staging area for local files.
var ErrNoFileInstall = errors.New("this add-on owner cannot install from a file")

// Relations between a staged file and what is installed.
const (
	FileNew       = "new"
	FileUpgrade   = "upgrade"
	FileSame      = "same"
	FileDowngrade = "downgrade"
)

type fileOwnerKey struct{}

// WithFileOwner names the user whose staged files a call may read. The host
// access service sets it from the authenticated actor; a call without it
// cannot stage a file.
func WithFileOwner(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, fileOwnerKey{}, userID)
}

func fileOwner(ctx context.Context) string {
	v, _ := ctx.Value(fileOwnerKey{}).(string)
	return v
}

// SetApplyLibraries sets the owner live-apply callback at startup, before reconciliation.
func (m *Manager) SetApplyLibraries(fn func() error) { m.applyLibraries = fn }

// SetUploads sets the staging area of local files. The first call wins.
// It is read under the manager lock and outside it, so it has its own guard.
func (m *Manager) SetUploads(s *uploads.Store) {
	if s != nil {
		m.uploads.CompareAndSwap(nil, s)
	}
}

func (m *Manager) uploadStore() *uploads.Store { return m.uploads.Load() }

// stageUpload stages the package of a staged file of the user. It does not
// hold the manager lock: it reads and writes the disk only.
func (m *Manager) stageUpload(ctx context.Context, actor contract.Actor, fileID string) (packages.StagedPackage, error) {
	store := m.uploadStore()
	if store == nil || m.installer == nil {
		return packages.StagedPackage{}, ErrNoFileInstall
	}
	p, entry, err := store.Open(fileID, actor.UserID)
	if err != nil {
		return packages.StagedPackage{}, err
	}
	// A broken or altered bundle still claims to be one, so it is refused and
	// never read as an unsigned zip.
	if bundle.Is(p) {
		return m.stageBundle(ctx, p)
	}
	return m.installer.StageFile(ctx, p, entry.Name, nil)
}

// Codes of the refusal of a signed bundle, next to those of the bundle format.
const (
	fileBundleRefused  = "bundle_refused"
	fileLibraryRemoved = "library_removed"
	fileAddressInUse   = "library_url_in_use"
)

// These refusals may trigger the existing, independent manual-file diagnostic.
// A reason code alone is never permission to approve an upload.
func mayInspectManualFile(code string) bool {
	switch code {
	case fileBundleRefused, "publisher_unrecognized", "publisher_missing_transparency", "publisher_repository_binding":
		return true
	}
	return false
}

// stageBundle stages a signed bundle that an administrator uploaded. No
// deployment names a signer here, so it is verified against the one it states,
// which the dialog then shows. It adds no library: only a completed install
// does.
func (m *Manager) stageBundle(ctx context.Context, path string) (packages.StagedPackage, error) {
	var none packages.StagedPackage
	staged, err := m.installer.StageSigned(ctx, path, nil, nil, nil)
	if err != nil {
		var level *contract.FeatureLevelRefusal
		var file *packages.FileError
		var format *bundle.Error
		switch {
		case ctx.Err() != nil:
			return none, ctx.Err()
		case errors.As(err, &level):
			return none, level
		case errors.As(err, &file):
			return none, file
		case errors.As(err, &format):
			return none, &packages.FileError{Code: format.Code, Msg: format.Msg}
		case errors.Is(err, packages.ErrPackage):
			// The text of the cause can hold paths of this host.
			xlog.Warn("Refused a signed add-on bundle", "error", BoundCause(err))
			return none, &packages.FileError{Code: fileBundleRefused, Msg: "The signed bundle was refused: its signature, signer or library did not pass the checks of this server. The server log has the cause"}
		}
		return none, err
	}
	refuse := func(code, msg string) (packages.StagedPackage, error) {
		if e := m.installer.Discard(staged); e != nil {
			xlog.Warn("Could not discard refused addon stage", "error", e)
		}
		return none, &packages.FileError{Code: code, Msg: msg}
	}
	if raw := staged.Receipt().Manifest.LibrarySources; raw != nil {
		if m.catalog.Sources == nil || m.catalog.Sources.CheckFixedBundle(raw, staged.Library()) != nil {
			return refuse(fileBundleRefused, "The requested library sources are invalid or conflict with host configuration")
		}
	}
	if staged.UnknownSource() {
		// The administrator's removal of a library wins over a file naming it.
		if m.SeedLibraryRemoved(staged.Library().ID) {
			return refuse(fileLibraryRemoved, "An administrator removed the library this file belongs to. Restore the library first")
		}
		if m.catalog.Sources == nil || catalog.CheckAddonSource(staged.Library()) != nil {
			return refuse(fileBundleRefused, "The signed bundle names a library that this server cannot add")
		}
		// Nothing signs the address, so a file may not name that of a library
		// the host knows under another ID.
		if m.catalog.Sources.URLInUse(staged.Library().URL) {
			return refuse(fileAddressInUse, "The file names the address of a library that this server already has or removed")
		}
	}
	return staged, nil
}

// signedStage reports whether a stage of an uploaded file passed a signature check.
func signedStage(r packages.PackageReceipt) bool {
	return r.Verification == "sha256+sigstore" || r.Verification == packages.PublisherVerification && r.Publisher != nil
}

// A file approval binds the declarations through the signed manifest digest.
func (m *Manager) approvedFileSources(cmd LifecycleCommand, r packages.PackageReceipt) bool {
	a := cmd.Approval
	return cmd.Action == "install" && cmd.SourceID == zipformat.SourceID && signedStage(r) && !m.grantsLocked.Load() &&
		a != nil && !a.FromIndex && !a.Unpinned && a.ApproveLibrarySources && a.Digest == r.Digest &&
		a.ReviewedSourceID == r.SourceID && a.ReviewedSigner == r.Signer && a.ReviewedSourceFingerprint == sourceFingerprint(r.SourceURL) && approvalMatches(*a, r)
}

// CauseUnsignedNotAcknowledged: an unsigned package asks for control of the
// instance and nobody confirmed that they trust it.
const CauseUnsignedNotAcknowledged = "unsigned_not_acknowledged"

// needsUnsignedAck reports whether a package nothing signs asks to control the
// instance, by a privileged operation (ticked or not) or a credential host.
// An unsigned theme asks for nothing, but it changes what everyone sees, so
// it needs the acknowledgement too.
func needsUnsignedAck(r packages.PackageReceipt) bool {
	if r.Verification != zipformat.Verification && r.Verification != packages.ManualVerification {
		return false
	}
	if r.Manifest.IsTheme() {
		return true
	}
	required, optional := declared(r)
	return len(r.Manifest.Capabilities.CredentialHosts) > 0 ||
		slices.ContainsFunc(required, hostops.Privileged) || slices.ContainsFunc(optional, hostops.Privileged)
}

// fileIdentityRefusal holds a signed file to what is installed or has data
// here. Its library ID and channel are claims, so the signer is compared too,
// and first: a data format error must not hide it.
func (m *Manager) fileIdentityRefusal(id string, staged packages.StagedPackage) *FailureCause {
	st := m.journal.Addons[id]
	last, ok := lastReceipt(st)
	if !ok || !(st.Installed || (m.recovery != nil && m.recovery.HasData(id))) {
		return nil
	}
	err := recovery.CheckSigner(last, staged)
	if err == nil {
		err = recovery.CheckCompatible(last, staged.Receipt())
	}
	switch {
	case err == nil:
		return nil
	case errors.Is(err, recovery.ErrIncompatibleFormat):
		return &FailureCause{Code: CauseDataFormat, detail: err}
	}
	return &FailureCause{Code: CauseIdentityChanged, detail: err}
}

// addFileLibrary adds the library of an installed signed file, so that its
// later releases are found. Call it only once the install is journaled: a
// preview or a failed install must leave no library behind. The package is
// installed either way, so a failure is only logged.
func (m *Manager) addFileLibrary(staged packages.StagedPackage) {
	r := staged.Receipt()
	// An install that was not from a signed file has no stage here.
	if r.Manifest.ID == "" || r.Manifest.LibrarySources != nil || m.catalog.Sources == nil {
		return
	}
	var err error
	if staged.UnknownSource() {
		err = m.catalog.Sources.AddFromFile(staged.Library(), r.Manifest.ID)
	} else {
		err = m.catalog.Sources.ServeFileAddon(r.SourceID, r.Manifest.ID)
	}
	if err != nil {
		xlog.Warn("The add-on is installed, but its library could not be added", "library", r.SourceID, "error", err)
	}
}

func (m *Manager) dropUpload(actor contract.Actor, fileID string) {
	if store := m.uploadStore(); store != nil {
		if err := store.Remove(fileID, actor.UserID); err != nil && !errors.Is(err, uploads.ErrNotFound) {
			xlog.Warn("Could not remove a staged add-on file", "error", err)
		}
	}
}

// FileRelation says what installing the file would do to the add-on.
func FileRelation(installed bool, current, candidate string) string {
	if !installed {
		return FileNew
	}
	switch c := contract.CompareVersions(candidate, current); {
	case c > 0:
		return FileUpgrade
	case c < 0:
		return FileDowngrade
	}
	return FileSame
}

// fileVersionRefusal applies the version rules of an install from a file:
// the same version is never reinstalled, and an older one only after the
// administrator confirmed the downgrade. It returns nil when the file may go on.
func (m *Manager) fileVersionRefusal(cmd LifecycleCommand, next Status, staged packages.PackageReceipt) *FailureCause {
	cur, ok := currentReceipt(next)
	if !next.Installed || !ok {
		return nil
	}
	switch FileRelation(true, cur.Manifest.Version, staged.Manifest.Version) {
	case FileSame:
		return &FailureCause{Code: CauseVersionNotNewer}
	case FileDowngrade:
		if !cmd.Downgrade {
			return &FailureCause{Code: CauseDowngradeRefused}
		}
	}
	return nil
}

// previewFile stages the file of the user named by the context, reads its
// verified manifest and discards the stage. It changes no state of the add-ons.
func (m *Manager) previewFile(ctx context.Context, fileID string) (HostAccessRelease, error) {
	user := fileOwner(ctx)
	if user == "" {
		return HostAccessRelease{}, uploads.ErrNotFound
	}
	staged, e := m.stageUpload(ctx, contract.Actor{UserID: user}, fileID)
	if e != nil {
		return HostAccessRelease{}, e
	}
	rc := staged.Receipt()
	if e = m.installer.Discard(staged); e != nil {
		return HostAccessRelease{}, e
	}
	m.mu.Lock()
	installed := m.journal.Addons[rc.Manifest.ID].Installed
	m.mu.Unlock()
	out := HostAccessRelease{PublisherDecision: publisherDecision(rc), AddonID: rc.Manifest.ID, Title: rc.Manifest.ID, Version: rc.Manifest.Version, Digest: rc.Digest,
		Official: OfficialReceipt(rc), Signer: rc.Signer, Installed: installed, Package: rc.LibraryIdentity(), Key: rc.GrantKey()}
	out.LibrarySources = rc.Manifest.LibrarySources
	out.AcknowledgeUnsignedRequired = needsUnsignedAck(rc)
	if signedStage(rc) {
		out.SourceFingerprint, out.SignedSourceID = sourceFingerprint(rc.SourceURL), rc.SourceID
	}
	if u := rc.Manifest.Capabilities.UI; u != nil && u.Title != nil && u.Title.Default() != "" {
		out.Title = u.Title.Default()
	}
	out.Required, out.Optional = declared(rc)
	out.CredentialHosts = slices.Clone(rc.Manifest.Capabilities.CredentialHosts)
	return out, nil
}
