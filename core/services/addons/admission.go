// SPDX-License-Identifier: MIT
package addons

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/packages"
)

// HostRequirementsRefusal is returned only by owner-admin lifecycle operations.
// It contains verified request names, never policy paths or grants of others.
type HostRequirementsRefusal struct {
	Summary hostops.RequestSummary
	// SourceChanged is set when the package comes from another library or
	// signer than the installed one. The grants of the installed package do not
	// carry over to it without a new approval.
	SourceChanged bool
	// CredentialHosts are registry hosts the package asks to set credentials
	// for that no approval covers.
	CredentialHosts []string
	// CredentialOp is the credential operation the package holds, which names
	// what the held approval is for. Empty means credentials.set.
	CredentialOp string
	// Unacknowledged says that nothing signs the package, it asks for control
	// of the instance and no person has confirmed that they trust it.
	Unacknowledged bool
}

func (e *HostRequirementsRefusal) Error() string {
	if e.SourceChanged && !e.Blocked() {
		return "this package comes from another library or signer than the installed one; review its host access in the browser and approve it"
	}
	if e.Blocked() {
		return fmt.Sprintf("this add-on needs %s, which the administrator policy blocks; it cannot be installed or started", strings.Join(e.Summary.DeniedRequired, ", "))
	}
	if e.Unacknowledged {
		return "nothing signs this package and it asks for control of this instance; review it in the browser and approve it"
	}
	if len(e.CredentialHosts) > 0 {
		return fmt.Sprintf("this version asks to set credentials for %s; review its host access in the browser and approve it", strings.Join(e.CredentialHosts, ", "))
	}
	return fmt.Sprintf("required host operations unavailable: %s; approve host access in the browser, or set the host policy and restart", strings.Join(e.Summary.MissingRequired, ", "))
}

// Blocked reports whether a deny rule forbids a required operation. Such an
// add-on cannot be approved, only unblocked by the administrator.
func (e *HostRequirementsRefusal) Blocked() bool { return len(e.Summary.DeniedRequired) != 0 }

// Code is the failure code of an operation that this refusal ended.
func (e *HostRequirementsRefusal) Code() string {
	if e.Blocked() {
		return "blocked_by_policy"
	}
	return "approval_required"
}

// requests answers for the package r itself, which during an install, an
// upgrade or a start need not be the one the journal records as current.
func (m *Manager) requests(r packages.PackageReceipt) hostops.RequestSummary {
	return hostops.RequestsFor(r.Manifest.Capabilities.HostOperations, hostops.SupportedOperations(),
		hostops.ForPackage(m.pendingFor(r.Manifest.ID), r.HostPackage()), r.Manifest.ID)
}
func (m *Manager) admit(r packages.PackageReceipt) error {
	s := m.requests(r)
	if len(s.MissingRequired) != 0 {
		return &HostRequirementsRefusal{Summary: s}
	}
	return nil
}
func (m *Manager) admission(id string) error {
	if r, ok := currentReceipt(m.journal.Addons[id]); ok {
		return m.admit(r)
	}
	return nil
}

func summaryPointer(s hostops.RequestSummary) *hostops.RequestSummary {
	if s.RequiredCount+s.OptionalCount == 0 {
		return nil
	}
	return &s
}

func copyRequestSummary(s *hostops.RequestSummary) *hostops.RequestSummary {
	if s == nil {
		return nil
	}
	out := *s
	out.Required = slices.Clone(s.Required)
	out.Optional = slices.Clone(s.Optional)
	out.Granted = slices.Clone(s.Granted)
	out.MissingRequired = slices.Clone(s.MissingRequired)
	out.MissingOptional = slices.Clone(s.MissingOptional)
	return &out
}

// held lists what an add-on holds now as operation prefixes and names, the
// form the apps list reads to decide which host controls to draw.
func held(a hostops.Authority, id string) []string {
	set := a.Snapshot(id)
	return append(slices.Clone(set.Prefixes), set.Operations...)
}
