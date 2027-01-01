// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/xlog"
)

// ErrGrantsConflict is what a GrantStore returns when the revision the
// approval saw is no longer the current one. The install is refused as stale.
var ErrGrantsConflict = errors.New("host grants changed")

// ApprovalStaleError says that the package the owner staged is not the one the
// administrator approved, or that the grants changed since. Summary holds the
// true request of the staged package, so the caller can ask again.
type ApprovalStaleError struct {
	Digest  string
	Summary hostops.RequestSummary
}

func (e *ApprovalStaleError) Error() string {
	return "the add-on changed since you reviewed it; review its host access again"
}

// OperationUnavailableError means the package requires a host operation that
// this deployment cannot run. No approval changes that, so nothing is granted.
type OperationUnavailableError struct {
	Op, Reason string
}

func (e *OperationUnavailableError) Error() string {
	return "this add-on asks for host operation " + e.Op + ", which this deployment cannot run: " + e.Reason
}

// GrantStage is what the manager asks a GrantStore to record for one lifecycle
// operation. The entry is pending: it takes effect only when the operation
// completes in the journal (see Manager.OperationCompleted).
type GrantStage struct {
	AddonID, Identity string
	// Generation is the generation the operation creates.
	Generation  uint64
	OperationID string
	// Action is "install" or "upgrade".
	Action, Version, Digest, SourceID string
	// Key is the grant key of the package; privileged operations are bound to it.
	Key string
	// Ops are exact operation names, all declared by the verified manifest and
	// registered by the host, none denied, none already held.
	Ops []string
	// CredentialHosts are the hosts a person approved with this operation.
	// The store keeps them with Key, for credentials.set and
	// p2p.relays.credential.set.
	CredentialHosts []string
	// ExpectedRevision is the revision of the grants the administrator saw. A
	// store that finds another revision returns ErrGrantsConflict. Zero means
	// no claim, as for a blanket grant.
	ExpectedRevision uint64
	// RequireRevision also binds revision zero, the initial empty document.
	RequireRevision bool
	// Blanket names the blanket switch that produced the grant, such as
	// "blanket:any@rev3", or is empty for an explicit approval.
	Blanket string
	Actor   contract.Actor
}

// BlanketQuery asks whether the blanket switch grants operations to a package.
type BlanketQuery struct {
	Receipt packages.PackageReceipt
	// Required and Optional are the declared operations the host registers and
	// no rule denies, and that the add-on does not hold yet.
	Required, Optional []string
}

// GrantStore is the owner's record of the grants made in the UI. The manager
// never reads grants from it: it reads the Authority. The store is written
// before the lifecycle journal commits an operation, so a crash between the two
// leaves a pending entry that Reconcile removes.
type GrantStore interface {
	// Stage records pending grants for an operation, idempotent by operation ID.
	Stage(ctx context.Context, g GrantStage) error
	// Abort removes the pending entry of an operation that did not complete.
	Abort(ctx context.Context, operationID string) error
	// Remove deletes the grants of an uninstalled add-on. When keepHint is set
	// the store keeps a non-authoritative hint to pre-tick a later install.
	Remove(ctx context.Context, addonID string, keepHint bool) error
	// Reconcile removes the entries of add-ons that are not installed and the
	// pending entries of operations that did not complete. installed maps an
	// add-on ID to its trusted identity.
	Reconcile(ctx context.Context, installed map[string]string, completed func(operationID string) bool) error
	// InstallDefaultsEnabled is false when deployment policy locks grant writes.
	InstallDefaultsEnabled() bool
	// StageInstallDefaults records only verified first-install egress, never a UI edit.
	StageInstallDefaults(context.Context, GrantStage, packages.PackageReceipt) error
	// Blanket returns the operations the blanket switch grants to the package
	// and the name of the switch for the audit, or nothing when the switch is
	// off or the package is out of its scope.
	Blanket(ctx context.Context, q BlanketQuery) (ops []string, name string)
}

// LockHostGrants restricts installs and upgrades to existing host access. The
// owner calls it at startup before accepting work. There is no runtime unlock.
func (m *Manager) LockHostGrants() {
	m.grantsLocked.Store(true)
}

// SetGrantStore sets the store of UI grants. The first call wins. Without one,
// an approval can grant nothing and the deployment's policy is the only source.
func (m *Manager) SetGrantStore(s GrantStore) {
	if s == nil {
		return
	}
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	if m.grants == nil {
		m.grants = s
	}
}

// SetOperationRefusal sets the function that says why this deployment cannot
// run a host operation, or "" when it can. The install checks the verified
// manifest against it: an unavailable optional operation is never granted, an
// unavailable required one stops the install. Without it nothing is refused.
func (m *Manager) SetOperationRefusal(f func(op string) string) {
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	m.opRefusal = f
}

// unavailableOps lists the declared operations this deployment cannot run, in
// the order given, with the reason of each.
func (m *Manager) unavailableOps(names ...[]string) (ops, reasons []string) {
	m.grantsMu.Lock()
	f := m.opRefusal
	m.grantsMu.Unlock()
	if f == nil {
		return nil, nil
	}
	for _, list := range names {
		for _, op := range list {
			if why := f(op); why != "" && !slices.Contains(ops, op) {
				ops, reasons = append(ops, op), append(reasons, why)
			}
		}
	}
	return ops, reasons
}

// AddonRecords is what the host keeps for an add-on beside its grants, such as
// what people delegated to it and the answers it did not read yet. It goes
// with the grants: an uninstall deletes it, so a package installed later
// under the same ID starts with nothing.
type AddonRecords interface {
	// Addons lists the add-ons that have a record.
	Addons(ctx context.Context) ([]string, error)
	// DeleteAddon deletes the records of an add-on.
	DeleteAddon(ctx context.Context, addonID string) error
}

// SetAddonRecords sets the records to delete with the grants. The first call
// wins.
func (m *Manager) SetAddonRecords(r AddonRecords) {
	if r == nil {
		return
	}
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	if m.records == nil {
		m.records = r
	}
}

func (m *Manager) addonRecords() AddonRecords {
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	return m.records
}

func (m *Manager) grantStore() GrantStore {
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	return m.grants
}

// OperationCompleted reports whether a lifecycle operation completed in the
// journal. A grant staged by an operation counts only after this is true.
//
// It never takes the manager lock, so an Authority may call it from inside a
// check that the manager itself makes while it holds that lock.
func (m *Manager) OperationCompleted(operationID string) bool {
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	return m.completed[operationID]
}

func (m *Manager) markCompleted(operationID string) {
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	if m.completed == nil {
		m.completed = map[string]bool{}
	}
	m.completed[operationID] = true
}

// rebuildCompleted reads the completed operations and the identities of the
// installed add-ons from the journal just loaded.
func (m *Manager) rebuildCompleted() {
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	m.completed = map[string]bool{}
	for id, op := range m.journal.Operations {
		if op.Status.Phase == string(lifecycleCompleted) {
			m.completed[id] = true
		}
	}
	m.identities = map[string]string{}
	m.packageIdentities = map[string]hostops.Package{}
	m.enabled = map[string]bool{}
	m.setupPages = map[string]string{}
	for id, st := range m.journal.Addons {
		if st.Installed {
			m.setupPages[id] = setupPage(st)
			m.identities[id] = st.Identity
			m.packageIdentities[id] = hostPackage(st)
			m.enabled[id] = st.DesiredEnabled
		}
	}
}

// TrustedIdentity returns the trusted identity of the installed package of an
// add-on, or empty when it is not installed. A grant of the owner is bound to
// it. Like OperationCompleted it never takes the manager lock, so an Authority
// may call it from inside a check that the manager makes under that lock.
func (m *Manager) TrustedIdentity(addonID string) string {
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	return m.identities[addonID]
}

// noteIdentity records the identity an applied operation left behind.
func (m *Manager) noteIdentity(addonID string, st Status) {
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	if m.identities == nil {
		m.identities = map[string]string{}
	}
	if m.packageIdentities == nil {
		m.packageIdentities = map[string]hostops.Package{}
	}
	if m.enabled == nil {
		m.enabled = map[string]bool{}
	}
	m.enabled[addonID] = st.Installed && st.DesiredEnabled
	if m.setupPages == nil {
		m.setupPages = map[string]string{}
	}
	if st.Installed {
		m.setupPages[addonID] = setupPage(st)
		m.identities[addonID] = st.Identity
		m.packageIdentities[addonID] = hostPackage(st)
		return
	}
	delete(m.identities, addonID)
	delete(m.packageIdentities, addonID)
	delete(m.setupPages, addonID)
}

func setupPage(st Status) string {
	r, ok := currentReceipt(st)
	if !ok || r.Manifest.Capabilities.UI == nil {
		return ""
	}
	return r.Manifest.Capabilities.UI.Setup
}

// SetupPage returns the setup page that the manifest of the installed package
// declares, or empty. Like TrustedPackage it never takes the manager lock.
func (m *Manager) SetupPage(addonID string) string {
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	return m.setupPages[addonID]
}

func hostPackage(st Status) hostops.Package {
	r, ok := currentReceipt(st)
	if !ok {
		return hostops.Package{}
	}
	return r.HostPackage()
}

// TrustedPackage returns what privileged grants know of the installed package
// of an add-on, or zero when it is not installed. Like TrustedIdentity it never takes the manager lock.
func (m *Manager) TrustedPackage(addonID string) hostops.Package {
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	return m.packageIdentities[addonID]
}

// CredentialPackage is TrustedPackage and whether the add-on is on, as the
// journal last said. Like it, it never takes the manager lock.
func (m *Manager) CredentialPackage(addonID string) (hostops.Package, bool) {
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	return m.packageIdentities[addonID], m.enabled[addonID]
}

// InstalledLibraryRequest returns only a committed enabled package's signed request.
// A callback must not wait on a manager that may be waiting for the process.
func (m *Manager) InstalledLibraryRequest(id, key string) json.RawMessage {
	if !m.mu.TryLock() {
		return nil
	}
	defer m.mu.Unlock()
	st := m.journal.Addons[id]
	r, ok := currentReceipt(st)
	if !ok || !st.Installed || !st.DesiredEnabled || r.Verification != "sha256+sigstore" || r.GrantKey() != key {
		return nil
	}
	return slices.Clone(r.Manifest.LibrarySources)
}

// candidateGeneration is a generation that runs before its operation commits.
type candidateGeneration struct {
	generation            uint64
	operationID, identity string
}

func (m *Manager) noteCandidate(addonID string, generation uint64, operationID, identity string) {
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	if m.candidates == nil {
		m.candidates = map[string]candidateGeneration{}
	}
	m.candidates[addonID] = candidateGeneration{generation: generation, operationID: operationID, identity: identity}
}

// CandidateGeneration reports whether this generation of an add-on belongs to
// an upgrade that has not committed, and which operation and identity it will
// commit under. A generation that was dropped keeps its number until the next
// attempt: its process is stopped by then. Like OperationCompleted it never
// takes the manager lock.
func (m *Manager) CandidateGeneration(addonID string, generation uint64) (operationID, identity string, ok bool) {
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	c, found := m.candidates[addonID]
	if !found || c.generation != generation {
		return "", "", false
	}
	return c.operationID, c.identity, true
}

func (m *Manager) forgetCandidate(addonID string) {
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	delete(m.candidates, addonID)
}

// pendingAuthority adds the operations an install or upgrade in flight is
// about to be granted. It lets admission see them before the operation
// completes, and nothing else does: the broker asks the real Authority.
type pendingAuthority struct {
	hostops.Authority
	addonID string
	extra   []string
}

// ForPackage implements hostops.PackageScoped.
func (p pendingAuthority) ForPackage(pkg hostops.Package) hostops.Authority {
	p.Authority = hostops.ForPackage(p.Authority, pkg)
	return p
}

// CredentialScope implements hostops.CredentialScoper.
func (p pendingAuthority) CredentialScope(addonID string) hostops.CredentialScope {
	return hostops.CredentialScopeOf(p.Authority, addonID)
}

func (p pendingAuthority) Allows(addonID, op string) (bool, hostops.Reason) {
	ok, why := p.Authority.Allows(addonID, op)
	if !ok && !why.Denied() && addonID == p.addonID && slices.Contains(p.extra, op) {
		return true, hostops.ReasonNone
	}
	return ok, why
}

func (p pendingAuthority) Snapshot(addonID string) hostops.EffectiveSet {
	set := p.Authority.Snapshot(addonID)
	if addonID == p.addonID {
		set.Operations = append(slices.Clone(set.Operations), p.extra...)
		slices.Sort(set.Operations)
	}
	return set
}

func (p pendingAuthority) Entitled(addonID string) bool {
	return p.Authority.Entitled(addonID) || (addonID == p.addonID && len(p.extra) > 0)
}

// pendingFor returns the Authority admission uses for an add-on: the real one
// plus the grants of the operation in flight for that add-on.
func (m *Manager) pendingFor(id string) hostops.Authority {
	base := m.hostAuthority()
	m.grantsMu.Lock()
	extra := m.pending[id]
	m.grantsMu.Unlock()
	if len(extra) == 0 {
		return base
	}
	return pendingAuthority{Authority: base, addonID: id, extra: extra}
}

func (m *Manager) setPending(id string, ops []string) {
	m.grantsMu.Lock()
	defer m.grantsMu.Unlock()
	if m.pending == nil {
		m.pending = map[string][]string{}
	}
	if len(ops) == 0 {
		delete(m.pending, id)
		return
	}
	m.pending[id] = slices.Clone(ops)
}

// These exact grants are shipped host policy, never read from a library or
// package. They are first-install choices, not standing grants.
//
//go:embed install-defaults.json
var installDefaultsJSON []byte

var officialInstallDefaults = func() map[string][]string {
	var defaults map[string][]string
	if err := json.Unmarshal(installDefaultsJSON, &defaults); err != nil {
		panic(err)
	}
	return defaults
}()

func firstInstallDefaults(id string, official bool, st Status) []string {
	if official && !st.Installed && st.Generation == 0 {
		return slices.Clone(officialInstallDefaults[id])
	}
	return nil
}

// VerifiedInstallDefaults validates the restricted stage at the owner store.
func VerifiedInstallDefaults(s GrantStage, r packages.PackageReceipt) bool {
	if s.Blanket != "" || s.Action != "install" || s.Generation != 1 || r.Manifest.ID != s.AddonID || !OfficialReceipt(r) || s.Digest != r.Digest || s.SourceID != r.SourceID || len(s.Ops) == 0 {
		return false
	}
	allowed := officialInstallDefaults[s.AddonID]
	req, opt := declared(r)
	for _, op := range s.Ops {
		if !slices.Contains(allowed, op) || (!slices.Contains(req, op) && !slices.Contains(opt, op)) {
			return false
		}
	}
	return true
}

// approvedGrant decides what an install or upgrade grants: the approved
// operations, cut to those the verified manifest declares, the host registers,
// no rule denies and the add-on does not already hold. The blanket switch adds
// its operations by the same cut. It also returns the summary of what the add-on
// would still miss, for the refusal.
func (m *Manager) approvedGrant(ctx context.Context, cmd LifecycleCommand, r packages.PackageReceipt) (grant []string, blanket string, err error) {
	m.setPending(r.Manifest.ID, nil)
	s := m.requests(r)
	if ctx.Value(queuedDigestOnlyKey{}) == true && r.RequiresPublisherLease() {
		return nil, "", &ApprovalStaleError{Digest: r.Digest, Summary: s}
	}
	// The verified manifest decides, not the dialog or the index: it may
	// declare more than either listed. A required operation that cannot run
	// stops the install before any blanket is asked or grant planned.
	required, optional := declared(r)
	if un, why := m.unavailableOps(required); len(un) > 0 {
		return nil, "", &OperationUnavailableError{Op: un[0], Reason: why[0]}
	}
	unavailable, _ := m.unavailableOps(optional)
	declared := append(slices.Clone(s.Required), s.Optional...)
	// A name that is held, denied or unregistered cannot be granted. Missing
	// holds exactly the declared, registered names that the add-on lacks.
	grantable := func(names []string) []string {
		var out []string
		for _, n := range names {
			if !slices.Contains(declared, n) || !slices.Contains(hostops.SupportedOperations(), n) || slices.Contains(unavailable, n) {
				continue
			}
			missing := slices.Contains(s.MissingRequired, n) || slices.Contains(s.MissingOptional, n)
			denied := slices.Contains(s.DeniedRequired, n) || slices.Contains(s.DeniedOptional, n)
			if missing && !denied && !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
		slices.Sort(out)
		return out
	}
	store := m.grantStore()
	st := m.journal.Addons[r.Manifest.ID]
	// A preinstalled package gets what the deployment's host policy grants and
	// nothing more: no first-install default and no blanket approval.
	_, seeded := seedFrom(ctx)
	var defaults []string
	if !seeded && cmd.Action == "install" && cmd.AddonID == r.Manifest.ID && store != nil && store.InstallDefaultsEnabled() {
		defaults = firstInstallDefaults(r.Manifest.ID, OfficialReceipt(r), st)
	}
	if prev, ok := currentReceipt(st); ok && (store != nil || m.grantsLocked.Load()) {
		// Grants are bound to storage and add-on ID. Even a fresh review
		// cannot make an in-place replacement forget grants it already holds.
		// Require uninstall (which removes them) before moving an official
		// package with install defaults to an unofficial source.
		if st.Installed && len(officialInstallDefaults[r.Manifest.ID]) > 0 && OfficialReceipt(prev) && !OfficialReceipt(r) {
			return nil, "", fmt.Errorf("uninstall the official add-on %q before installing it from another source", r.Manifest.ID)
		}
		// A package from another library or signer must not inherit the
		// grants without a person looking at it: it is held like an upgrade
		// that asks for more. Under a lock the existing grants are the only
		// authority, so a changed library URL or signer counts too. The
		// address and signer of the official library name the LocalAI release,
		// so they change with every release and are not another library.
		if cmd.Approval == nil && (prev.SourceID != r.SourceID || prev.Verification != r.Verification ||
			(m.grantsLocked.Load() && (prev.SourceURL != r.SourceURL || prev.Signer != r.Signer) && !prev.SameOfficialLibrary(r))) {
			return nil, "", &HostRequirementsRefusal{Summary: s, SourceChanged: true}
		}
		// A package of another grant key loses the privileged grants of this
		// one, so a person must look before it takes its place.
		if cmd.Approval == nil && st.Installed && prev.GrantKey() != r.GrantKey() &&
			slices.ContainsFunc(hostops.ForPackage(m.hostAuthority(), prev.HostPackage()).Snapshot(r.Manifest.ID).Operations, hostops.Privileged) {
			return nil, "", &HostRequirementsRefusal{Summary: s, SourceChanged: true}
		}
	}
	// A release that asks for a credential host the approval does not cover
	// is held like one that asks for a new operation.
	if hosts := r.Manifest.Capabilities.CredentialHosts; cmd.Approval == nil && st.Installed && store != nil && !m.grantsLocked.Load() && len(hosts) > 0 {
		auth := hostops.ForPackage(m.hostAuthority(), r.HostPackage())
		heldIdx := slices.IndexFunc(contract.CredentialSetOps, func(op string) bool { ok, _ := auth.Allows(r.Manifest.ID, op); return ok })
		if heldIdx >= 0 {
			if scope := hostops.CredentialScopeOf(auth, r.Manifest.ID); !scope.Deployment {
				missing := slices.DeleteFunc(slices.Clone(hosts), func(h string) bool { return slices.Contains(scope.Hosts, h) })
				if len(missing) > 0 {
					return nil, "", &HostRequirementsRefusal{Summary: s, CredentialHosts: missing, CredentialOp: contract.CredentialSetOps[heldIdx]}
				}
			}
		}
	}
	if ap := cmd.Approval; ap != nil {
		if !approvalMatches(*ap, r) || (ap.SandboxDefaults && len(defaults) == 0) ||
			(m.grantsLocked.Load() && (ap.ReviewedSourceID == "" || ap.ReviewedSourceFingerprint == "")) {
			return nil, "", &ApprovalStaleError{Digest: r.Digest, Summary: s}
		}
	}
	if m.grantsLocked.Load() {
		// The review authenticates the package, not a grant. MissingRequired
		// includes denied and unsupported operations, so a required operation
		// the add-on does not hold stops the install; optional ones stay off.
		if len(s.MissingRequired) != 0 {
			return nil, "", &HostRequirementsRefusal{Summary: s}
		}
		// Only the verified first-install egress defaults can still be staged,
		// and stageGrants sends them through the store's restricted path.
		switch ap := cmd.Approval; {
		case ap == nil:
			grant = grantable(defaults)
		case ap.SandboxDefaults:
			for _, op := range grantable(ap.Ops) {
				if slices.Contains(defaults, op) {
					grant = append(grant, op)
				}
			}
		}
	} else if cmd.Approval != nil {
		if store != nil {
			grant = grantable(cmd.Approval.Ops)
		}
	} else if store != nil && !seeded {
		q := BlanketQuery{Receipt: r}
		q.Required = grantable(s.Required)
		q.Optional = grantable(s.Optional)
		if len(q.Required)+len(q.Optional) > 0 {
			ops, name := store.Blanket(ctx, q)
			blanket = name
			// An explicit approval above is exhaustive (unticked means no).
			// Likewise, leave an active blanket plan and its audit source intact.
			if name == "" {
				ops = defaults
			}
			grant = grantable(ops)
		}
	}
	m.setPending(r.Manifest.ID, grant)
	if refusal := m.admit(r); refusal != nil {
		m.setPending(r.Manifest.ID, nil)
		return nil, "", refusal
	}
	// After admission, so that a deny rule is what the administrator hears of.
	if needsUnsignedAck(r) && !m.lockedOut(r) && (cmd.Approval == nil || !cmd.Approval.AcknowledgeUnsigned) {
		m.setPending(r.Manifest.ID, nil)
		// With no approval nobody was asked yet, as in an unattended upgrade:
		// that waits for a person instead of failing.
		if cmd.Approval == nil {
			return nil, "", &HostRequirementsRefusal{Summary: s, Unacknowledged: true}
		}
		return nil, "", &FailureCause{Code: CauseUnsignedNotAcknowledged}
	}
	return grant, blanket, nil
}

// lockedOut reports whether a lock of the UI grants leaves every privileged
// operation of the package off. There is then no control to confirm, and
// nobody who could confirm it.
func (m *Manager) lockedOut(r packages.PackageReceipt) bool {
	// A theme holds no privileged operation, so a lock of the grants leaves
	// nothing off: the acknowledgement stays.
	if !m.grantsLocked.Load() || r.Manifest.IsTheme() {
		return false
	}
	auth := hostops.ForPackage(m.hostAuthority(), r.HostPackage())
	required, optional := declared(r)
	return !slices.ContainsFunc(append(required, optional...), func(op string) bool {
		if !hostops.Privileged(op) {
			return false
		}
		held, _ := auth.Allows(r.Manifest.ID, op)
		return held
	})
}

// approvalMatches reports whether an approval covers the verified package: the
// digest the administrator saw, and for an approval reviewed from the index
// hint, a manifest that requests nothing outside the reviewed operations. An
// index that lists fewer operations than the package requests is never a
// grant of the rest.
func approvalMatches(a HostApproval, r packages.PackageReceipt) bool {
	if a.PublisherDecision != publisherDecision(r) {
		return false
	}
	if a.ReviewedSourceID != "" && (a.ReviewedSourceID != r.SourceID || a.ReviewedSourceFingerprint != sourceFingerprint(r.SourceURL) ||
		a.ReviewedSigner != r.Signer || a.ReviewedOfficial != OfficialReceipt(r)) {
		return false
	}
	if a.Unpinned && !a.FromIndex {
		return false
	}
	if !a.Unpinned && a.Digest != r.Digest {
		return false
	}
	if !a.FromIndex {
		return true
	}
	required, optional := declared(r)
	for _, op := range append(required, optional...) {
		if !slices.Contains(a.Reviewed, op) {
			return false
		}
	}
	return true
}

// approvedCredentialHosts are the hosts this operation's approval covers: the
// ones of the very package the person reviewed, when it holds or is granted
// credentials.set or p2p.relays.credential.set. An answer from the library index names no host, and a
// locked UI approves none.
func (m *Manager) approvedCredentialHosts(cmd LifecycleCommand, r packages.PackageReceipt, grant []string) []string {
	ap := cmd.Approval
	hosts := r.Manifest.Capabilities.CredentialHosts
	if ap == nil || ap.FromIndex || ap.Digest != r.Digest || m.grantsLocked.Load() || m.grantStore() == nil || len(hosts) == 0 {
		return nil
	}
	if !slices.ContainsFunc(grant, contract.IsCredentialSetOp) {
		auth := hostops.ForPackage(m.hostAuthority(), r.HostPackage())
		if !slices.ContainsFunc(contract.CredentialSetOps, func(op string) bool { ok, _ := auth.Allows(r.Manifest.ID, op); return ok }) {
			return nil
		}
	}
	return slices.Clone(hosts)
}

func (m *Manager) stageGrants(ctx context.Context, cmd LifecycleCommand, actor contract.Actor, r packages.PackageReceipt, next Status, grant, hosts []string, blanket string) error {
	store := m.grantStore()
	if store == nil || len(grant)+len(hosts) == 0 {
		return nil
	}
	stage := GrantStage{
		AddonID: cmd.AddonID, Identity: next.Identity, Generation: next.Generation + 1,
		OperationID: cmd.OperationID, Action: cmd.Action, Version: r.Manifest.Version, Digest: r.Digest, SourceID: r.SourceID,
		Key: r.GrantKey(), Ops: grant, CredentialHosts: hosts, ExpectedRevision: expectedRevision(cmd), RequireRevision: r.Verification == packages.ManualVerification, Blanket: blanket, Actor: actor,
	}
	var e error
	if (cmd.Approval == nil || cmd.Approval.SandboxDefaults) && VerifiedInstallDefaults(stage, r) {
		e = store.StageInstallDefaults(ctx, stage, r)
	} else if m.grantsLocked.Load() {
		// Defense in depth: approvedGrant plans nothing else under a lock.
		return &HostRequirementsRefusal{Summary: m.requests(r)}
	} else {
		e = store.Stage(ctx, stage)
	}
	if errors.Is(e, ErrGrantsConflict) {
		return &ApprovalStaleError{Digest: r.Digest, Summary: m.requests(r)}
	}
	if e != nil {
		return fmt.Errorf("record host grants: %w", e)
	}
	return nil
}

func expectedRevision(cmd LifecycleCommand) uint64 {
	if cmd.Approval == nil {
		return 0
	}
	return cmd.Approval.Revision
}

// removeGrants deletes the grants of an uninstalled add-on, and its records
// (AddonRecords). The data stays unless the administrator purges it, and then
// only a hint of the grants stays.
//
// It runs before the journal commits the uninstall, and an error stops the
// uninstall: grants that cannot be deleted must not stay for the next package
// installed under the same ID. A crash after the delete leaves an installed
// add-on without grants, which is the safe side.
func (m *Manager) removeGrants(id string) error {
	if store := m.grantStore(); store != nil {
		keep := m.recovery != nil && m.recovery.HasData(id)
		if e := store.Remove(context.Background(), id, keep); e != nil {
			xlog.Warn("Could not delete the host grants of an add-on to uninstall", "addon", id, "error", e)
			return e
		}
	}
	if r := m.addonRecords(); r != nil {
		if e := r.DeleteAddon(context.Background(), id); e != nil {
			xlog.Warn("Could not delete the host records of an add-on to uninstall", "addon", id, "error", e)
			return e
		}
	}
	return nil
}

// ReconcileGrants lets the store drop what no longer matches the journal: the
// grants of add-ons that are not installed, and pending entries of operations
// that did not complete. Call it once the journal is loaded.
func (m *Manager) ReconcileGrants(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reconcileGrantsLocked(ctx)
}

// reconcileGrantsLocked is ReconcileGrants for a caller that holds mu.
func (m *Manager) reconcileGrantsLocked(ctx context.Context) error {
	installed := map[string]string{}
	for id, st := range m.journal.Addons {
		if st.Installed {
			installed[id] = st.Identity
		}
	}
	var errs []error
	if store := m.grantStore(); store != nil {
		errs = append(errs, store.Reconcile(ctx, installed, m.OperationCompleted))
	}
	// The records of an add-on that is not installed, such as one removed
	// while the records could not be reached, go now.
	if r := m.addonRecords(); r != nil {
		ids, e := r.Addons(ctx)
		errs = append(errs, e)
		for _, id := range ids {
			if _, ok := installed[id]; !ok {
				errs = append(errs, r.DeleteAddon(ctx, id))
			}
		}
	}
	return errors.Join(errs...)
}

// HostGrantsChanged tells the manager that the grants or the deny rules
// changed. An add-on that runs without an operation it requires is stopped, and
// one that was refused for a missing operation gets another try. A running call
// is not interrupted.
func (m *Manager) HostGrantsChanged(ctx context.Context) error {
	_, _, e := m.HostGrantsChangedReport(ctx)
	return e
}

// HostGrantsChangedReport is HostGrantsChanged that also says which add-ons
// the change started and which it stopped, so the owner can record it.
func (m *Manager) HostGrantsChangedReport(ctx context.Context) (started, stopped []string, err error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.check(ctx); e != nil {
		return nil, nil, e
	}
	// A revoke or a new deny rule takes the credentials out of use.
	m.syncCredentials()
	if m.uncertain || m.runtimeRecoveryRequired || m.runtime == nil {
		return nil, nil, nil
	}
	before := map[string]bool{}
	for id := range m.instances {
		before[id] = true
	}
	for id, failure := range m.startFailed {
		var refusal *HostRequirementsRefusal
		if errors.As(failure, &refusal) {
			delete(m.startFailed, id)
		}
	}
	err = m.syncRuntime(ctx, "")
	for id := range m.instances {
		if !before[id] {
			started = append(started, id)
		}
	}
	for id := range before {
		if _, ok := m.instances[id]; !ok {
			stopped = append(stopped, id)
		}
	}
	slices.Sort(started)
	slices.Sort(stopped)
	return started, stopped, err
}

// endGrants runs when an install or upgrade that staged grants returns. If the
// operation did not reach the point the journal commits, the pending entry is
// removed. A canceled upgrade that the same operation ID continues keeps it.
func (m *Manager) endGrants(operationID, addonID string) {
	m.setPending(addonID, nil)
	phase := m.journal.Operations[operationID].Status.Phase
	if phase == string(lifecyclePrepared) || phase == string(lifecycleApplied) || phase == string(lifecycleCompleted) {
		return
	}
	if _, again := m.canceled[operationID]; again {
		return
	}
	if store := m.grantStore(); store != nil {
		if e := store.Abort(context.Background(), operationID); e != nil {
			xlog.Warn("Could not remove the pending host grants of a failed operation", "operationId", operationID, "error", e)
		}
	}
}
