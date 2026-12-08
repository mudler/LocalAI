// SPDX-License-Identifier: MIT
package addons

import (
	"fmt"

	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/packages"
)

// CauseRequiredByDeployment: the deployment's preinstall file requires the
// add-on, so it cannot be turned off, removed, purged or replaced by a package
// of another identity.
const CauseRequiredByDeployment = "required_by_deployment"

// RequiredAddon is an add-on the running deployment requires, with the identity
// its preinstall entry gives it. An ID alone is not enough: another library or
// signer can hold the same ID, and the deployment did not ask to keep that one.
type RequiredAddon struct {
	ID        string
	SourceID  string
	SourceURL string
	Channel   string
	// Signer is the label a receipt records for the entry's signer.
	Signer string
	// Binding is required for caller-pinned policies: a signer label alone is insufficient.
	Binding string
}

func (r RequiredAddon) matches(p packages.PackageReceipt) bool {
	// The address of the official library names the LocalAI release, so an
	// install made before an upgrade of LocalAI records an older one.
	sameAddress := p.SourceURL == r.SourceURL ||
		(catalog.IsOfficialSource(r.SourceID, r.SourceURL) && catalog.IsOfficialSource(p.SourceID, p.SourceURL))
	return p.Manifest.ID == r.ID && p.Verification == "sha256+sigstore" && p.SourceID == r.SourceID &&
		sameAddress && p.Channel == r.Channel && p.Signer == r.Signer && (r.Binding == "" || p.LibraryIdentity() == r.Binding)
}

// SetRequired sets what the deployment requires. It is held in memory only and
// the first call wins, so nothing but the start of the server decides it: no
// manifest, bundle, journal or request can add or lift a requirement.
func (m *Manager) SetRequired(list []RequiredAddon) {
	required := make(map[string]RequiredAddon, len(list))
	for _, r := range list {
		required[r.ID] = r
	}
	m.required.CompareAndSwap(nil, &required)
}

// protects reports whether the installed package of st is one the deployment
// requires. Something that is not installed is never protected.
func (m *Manager) protects(st Status) bool {
	required := m.required.Load()
	if required == nil || !st.Installed {
		return false
	}
	receipt, ok := currentReceipt(st)
	if !ok {
		return false
	}
	r, ok := (*required)[receipt.Manifest.ID]
	return ok && r.matches(receipt)
}

// breaksRequirement reports whether next may not take the place of the package of st:
// a package of another identity would lift the requirement.
func (m *Manager) breaksRequirement(st Status, next packages.PackageReceipt) bool {
	if !m.protects(st) {
		return false
	}
	return !(*m.required.Load())[next.Manifest.ID].matches(next)
}

func requiredRefusal() error {
	return fmt.Errorf("%w: %w", ErrOperationFailed, &FailureCause{Code: CauseRequiredByDeployment})
}
