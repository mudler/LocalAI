// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/hostops"
	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/uploads"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/zipformat"
)

var errVerifiedPublisherRequired = errors.New("deployment requires a verified publisher")

var ErrManualReview = errors.New("this file review is no longer valid")

// ManualFileReview contains only bounded file metadata and host-defined states.
type ManualFileReview struct {
	Handle          string    `json:"handle"`
	Digest          string    `json:"digest"`
	AddonID         string    `json:"addonId"`
	Version         string    `json:"version"`
	Reason          string    `json:"reason"`
	Expires         time.Time `json:"expires"`
	State           string    `json:"state"`
	Required        []string  `json:"required"`
	Optional        []string  `json:"optional"`
	CredentialHosts []string  `json:"credentialHosts"`
}
type ManualFileConsent struct {
	Digest          string   `json:"digest"`
	ConfirmInstall  bool     `json:"confirmInstall"`
	Operations      []string `json:"operations"`
	CredentialHosts []string `json:"credentialHosts"`
}
type manualReview struct {
	ManualFileReview
	owner, file string
	operationID string
	outcome     OperationStatus
	retainUntil time.Time
	sources     [32]byte
	revision    uint64
	policy      hostops.RequestSummary
}
type manualCommitKey struct{}
type manualCommit struct {
	review  *manualReview
	consent ManualFileConsent
}

func manualOwner(a contract.Actor) string {
	return fmt.Sprintf("manual:%x", sha256.Sum256([]byte(a.UserID+"\x00"+a.CredentialID)))
}
func (m *Manager) manualAdmin(ctx context.Context, a contract.Actor) error {
	if a.Mode != "named-user" || a.UserID == "" || !strings.HasPrefix(a.CredentialID, "session:") || a.CredentialID == "session:" {
		return ErrForbidden
	}
	return m.authorize(ctx, a)
}

// RequireVerifiedFiles disables manual exceptions on this owner. An in-flight
// installation linearizes under the same lifecycle lock as this policy change.
func (m *Manager) RequireVerifiedFiles() {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.manualStrict.Store(true)
}
func (m *Manager) manualEnabled() bool { return !m.manualStrict.Load() && !m.grantsLocked.Load() }

// ReviewManualFile consumes a session's new input stream; it never reuses an
// upload staged by an API key or another session. The caller passes a file
// part, not a local path. Regular verified files use the ordinary file API.
func (m *Manager) ReviewManualFile(ctx context.Context, a contract.Actor, name string, src io.Reader) (ManualFileReview, error) {
	var none ManualFileReview
	if e := m.manualAdmin(ctx, a); e != nil {
		return none, e
	}
	store := m.uploadStore()
	if store == nil || m.installer == nil {
		return none, ErrNoFileInstall
	}
	m.manualMu.Lock()
	defer m.manualMu.Unlock()
	if len(m.manualReviews) >= 128 {
		return none, uploads.ErrBusy
	}
	owner := manualOwner(a)
	max, _ := m.installer.Limits()
	entry, e := store.Put(owner, packages.SafeFileName(name), max, src)
	if e != nil {
		return none, e
	}
	keep := false
	defer func() {
		if !keep {
			r := &manualReview{owner: owner, file: entry.ID}
			m.dropManual(r)
			if r.file != "" {
				key := rand.Text()
				r.finish("stale", time.Now())
				if m.manualReviews == nil {
					m.manualReviews = make(map[string]*manualReview)
				}
				m.manualReviews[key] = r
				m.scheduleManual(key, r, time.Minute)
			}
		}
	}()
	// Take the lifecycle lock before creating a private extraction (reconciliation cleans stage directories).
	m.opMu.Lock()
	defer m.opMu.Unlock()
	path, _, e := store.Open(entry.ID, owner)
	if e != nil {
		return none, e
	}
	digest := "sha256:" + entry.SHA256
	sources := m.manualSources()
	st, e := m.installer.StageManualReview(ctx, path, digest)
	if e != nil {
		return none, e
	}
	defer m.installer.Discard(st)
	rc := st.Receipt()
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.checkManualTarget(ctx, a, rc); e != nil {
		return none, e
	}
	if sources != m.manualSources() {
		return none, ErrManualReview
	}
	if !m.manualEnabled() {
		return none, errVerifiedPublisherRequired
	}
	policy := m.requests(rc)
	key := rand.Text()
	req, opt := declared(rc)
	v := ManualFileReview{Handle: key, Digest: digest, AddonID: rc.Manifest.ID, Version: rc.Manifest.Version, Reason: st.ManualReason(), Expires: time.Now().UTC().Add(5 * time.Minute), State: "review", Required: req, Optional: opt, CredentialHosts: slices.Clone(rc.Manifest.Capabilities.CredentialHosts)}
	if m.manualReviews == nil {
		m.manualReviews = make(map[string]*manualReview)
	}
	record := &manualReview{ManualFileReview: v, owner: owner, file: entry.ID, sources: sources, revision: m.manualRevision(rc), policy: policy}
	m.manualReviews[key] = record
	keep = true
	m.scheduleManual(key, record, time.Until(v.Expires))
	return record.view(), nil
}

// One timer per bounded slot. Failed removal keeps the slot and the private
// upload identity, retries at a fixed rate, and cannot revive authorization.
func (m *Manager) scheduleManual(key string, r *manualReview, delay time.Duration) {
	time.AfterFunc(delay, func() {
		m.manualMu.Lock()
		defer m.manualMu.Unlock()
		if m.manualReviews[key] != r {
			return
		}
		now := time.Now()
		if r.State == "review" || r.State == "permissions" {
			r.finish("stale", now)
		}
		m.dropManual(r)
		m.resolveManual(r)
		if r.file != "" || r.State == "unknown" {
			m.scheduleManual(key, r, time.Minute)
			return
		}
		if remain := time.Until(r.retainUntil); remain > 0 {
			m.scheduleManual(key, r, remain)
			return
		}
		delete(m.manualReviews, key)
	})
}

func (r *manualReview) view() ManualFileReview {
	v := r.ManualFileReview
	v.Required = slices.Clone(v.Required)
	v.Optional = slices.Clone(v.Optional)
	v.CredentialHosts = slices.Clone(v.CredentialHosts)
	return v
}

// A change of a source or signer policy requires fresh inspection. Hash the
// owner records in their stable order; do not retain credentials in a review.
func (m *Manager) manualSources() [32]byte {
	if m.catalog.Sources == nil {
		return [32]byte{}
	}
	return m.catalog.Sources.PolicyStamp()
}

func (m *Manager) manualRevision(rc packages.PackageReceipt) uint64 {
	return hostops.ForPackage(m.hostAuthority(), rc.HostPackage()).Snapshot(rc.Manifest.ID).Revision
}

// This path is for a new target only. Never transfer existing data, prior
// grants, preinstall identity or running generations into an unverified file.
func (m *Manager) checkManualTarget(ctx context.Context, a contract.Actor, rc packages.PackageReceipt) error {
	if m.closed || m.uncertain || m.runtimeRecoveryRequired || m.admin == nil || m.admin(ctx, a) != nil {
		return ErrForbidden
	}
	id := rc.Manifest.ID
	if _, ok := m.journal.Addons[id]; ok || !m.emptyAddonData(id) {
		return ErrManualReview
	}
	if required := m.required.Load(); required != nil {
		if _, ok := (*required)[id]; ok {
			return ErrManualReview
		}
	}
	eff := hostops.ForPackage(m.hostAuthority(), rc.HostPackage()).Snapshot(id)
	s := m.requests(rc)
	if len(eff.Operations)+len(eff.Prefixes)+len(s.Granted)+len(s.DeniedRequired) > 0 {
		return ErrManualReview
	}
	for _, op := range s.Required {
		if !slices.Contains(hostops.SupportedOperations(), op) {
			return ErrManualReview
		}
	}
	return nil
}

// Only ENOENT or a readable empty directory is evidence of no retained data.
// Check the parent too: a dangling link must not look like a missing target.
func (m *Manager) emptyAddonData(id string) bool {
	parent := filepath.Join(m.config.Root, "data")
	p := filepath.Join(parent, id)
	for _, path := range []string{parent, p} {
		info, e := os.Lstat(path)
		if os.IsNotExist(e) {
			return true
		}
		if e != nil || !info.IsDir() {
			return false
		}
	}
	f, e := os.Open(p)
	if e != nil {
		return false
	}
	defer f.Close()
	_, e = f.Readdirnames(1)
	return e == io.EOF
}

const manualOutcomeTTL = 10 * time.Minute

func (r *manualReview) finish(state string, now time.Time) {
	r.State = state
	r.retainUntil = now.Add(manualOutcomeTTL)
}

// Query the journal only, never Submit. In-memory phases can be ahead of disk
// on a failed persist, so defer judgement until the owner reconciles.
func (m *Manager) resolveManual(r *manualReview) {
	if r.State != "unknown" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.uncertain || m.runtimeRecoveryRequired {
		return
	}
	op, ok := m.journal.Operations[r.operationID]
	switch {
	case !ok || op.Status.Phase == string(lifecycleFailed):
		r.finish("stale", time.Now())
	case op.Status.Phase == string(lifecycleCompleted) && op.ManualApproval != nil && op.ManualApproval.Digest == r.Digest && m.OperationCompleted(r.operationID):
		r.outcome = op.Status
		r.finish("installed", time.Now())
	}
}

// A lookup key commits to both the high-entropy handle and its current
// session. Nothing in the journal can be presented as a handle or session.
func outcomeKey(handle, owner string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("file-outcome\x00"+handle+"\x00"+owner)))
}

type manualOutcomeLink struct {
	Digest      string
	OperationID string `json:",omitempty"`
	Until       time.Time
}

// Caller holds m.mu. Links contain no consent and cannot stage a package.
func (m *Manager) linkOutcome(r *manualReview) error {
	now := time.Now()
	for k, l := range m.journal.ManualOutcomes {
		if !l.Until.IsZero() && !now.Before(l.Until) {
			delete(m.journal.ManualOutcomes, k)
		}
	}
	if len(m.journal.ManualOutcomes) >= 128 {
		return uploads.ErrBusy
	}
	if m.journal.ManualOutcomes == nil {
		m.journal.ManualOutcomes = make(map[string]manualOutcomeLink)
	}
	link := manualOutcomeLink{Digest: r.Digest, OperationID: r.operationID}
	if r.operationID == "" {
		link.Until = now.Add(manualOutcomeTTL)
	}
	m.journal.ManualOutcomes[outcomeKey(r.Handle, r.owner)] = link
	return nil
}
func (m *Manager) recoverManual(key, owner string) *manualReview {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.journal.ManualOutcomes[outcomeKey(key, owner)]
	if !ok || (!l.Until.IsZero() && !time.Now().Before(l.Until)) {
		return nil
	}
	state := "unknown"
	if l.OperationID == "" {
		if m.uncertain {
			return &manualReview{ManualFileReview: ManualFileReview{Handle: key, Digest: l.Digest, State: "unknown"}, owner: owner, retainUntil: l.Until}
		}
		state = "cancelled"
	}
	return &manualReview{ManualFileReview: ManualFileReview{Handle: key, Digest: l.Digest, State: state}, owner: owner, retainUntil: l.Until, operationID: l.OperationID}
}

func (m *Manager) record(ctx context.Context, a contract.Actor, key string) (*manualReview, error) {
	if e := m.manualAdmin(ctx, a); e != nil {
		return nil, e
	}
	r := m.manualReviews[key]
	if r == nil {
		r = m.recoverManual(key, manualOwner(a))
	}
	if r == nil || r.owner != manualOwner(a) {
		return nil, ErrManualReview
	}
	now := time.Now()
	if (r.State == "review" || r.State == "permissions") && !now.Before(r.Expires) {
		r.finish("stale", now)
		m.dropManual(r)
	}
	if !r.retainUntil.IsZero() && !now.Before(r.retainUntil) {
		return nil, ErrManualReview
	}
	m.resolveManual(r)
	return r, nil
}
func (m *Manager) dropManual(r *manualReview) {
	if r.file != "" {
		if e := m.uploadStore().Release(r.file, r.owner); e == nil {
			r.file = ""
		}
	}
}
func (m *Manager) ManualFileStatus(ctx context.Context, a contract.Actor, key string) (ManualFileReview, error) {
	m.manualMu.Lock()
	defer m.manualMu.Unlock()
	r, e := m.record(ctx, a, key)
	if e != nil {
		return ManualFileReview{}, e
	}
	return r.view(), nil
}
func (m *Manager) AllowManualFile(ctx context.Context, a contract.Actor, key, digest string) error {
	m.manualMu.Lock()
	defer m.manualMu.Unlock()
	r, e := m.record(ctx, a, key)
	if e != nil {
		return e
	}
	if r.State != "review" || digest != r.Digest || !m.manualEnabled() {
		return ErrManualReview
	}
	r.State = "permissions"
	return nil
}
func (m *Manager) CancelManualFile(ctx context.Context, a contract.Actor, key string) error {
	m.manualMu.Lock()
	defer m.manualMu.Unlock()
	r, e := m.record(ctx, a, key)
	if e != nil {
		return e
	}
	if r.State == "cancelled" || r.State == "installed" || r.State == "unknown" {
		return nil
	}
	if r.State != "review" && r.State != "permissions" {
		return ErrManualReview
	}
	// Revocation is unconditional. The outcome link is only for later reads;
	// its capacity and durability cannot determine whether consent survives.
	r.finish("cancelled", time.Now())
	m.dropManual(r)
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.uncertain || m.closed {
		return ErrRecoveryRequired
	}
	if e := m.linkOutcome(r); e != nil {
		return e
	}
	if e := m.persist("manual-cancelled"); e != nil {
		return e
	}
	r.finish("cancelled", time.Now())
	return nil
}
func (m *Manager) CommitManualFile(ctx context.Context, a contract.Actor, key string, c ManualFileConsent) (OperationStatus, error) {
	m.manualMu.Lock()
	defer m.manualMu.Unlock()
	var none OperationStatus
	r, e := m.record(ctx, a, key)
	if e != nil {
		return none, e
	}
	if r.State == "installed" {
		return r.outcome, nil
	}
	if r.State == "cancelled" || r.State == "unknown" {
		return OperationStatus{Phase: r.State}, nil
	}
	if r.State != "permissions" {
		return none, ErrManualReview
	}
	r.finish("stale", time.Now())
	defer m.dropManual(r)
	if !m.manualEnabled() || c.Digest != r.Digest || !c.ConfirmInstall || c.Operations == nil || len(c.Operations) > len(r.Required)+len(r.Optional) {
		return none, ErrManualReview
	}
	c.Operations = slices.Clone(c.Operations)
	slices.Sort(c.Operations)
	for i, op := range c.Operations {
		if i > 0 && op == c.Operations[i-1] || !slices.Contains(r.Required, op) && !slices.Contains(r.Optional, op) {
			return none, ErrManualReview
		}
	}
	for _, op := range r.Required {
		if !slices.Contains(c.Operations, op) {
			return none, ErrManualReview
		}
	}
	var hosts []string
	if slices.ContainsFunc(c.Operations, contract.IsCredentialSetOp) {
		hosts = r.CredentialHosts
	}
	if !slices.Equal(c.CredentialHosts, hosts) {
		return none, ErrManualReview
	}
	c.CredentialHosts = slices.Clone(c.CredentialHosts)
	mc := &manualCommit{r, c}
	ctx = context.WithValue(ctx, manualCommitKey{}, mc)
	cmd := LifecycleCommand{OperationID: "manual-" + rand.Text(), AddonID: r.AddonID, Action: "install", SourceID: zipformat.SourceID, Version: r.Version, Approval: &HostApproval{Digest: r.Digest, Ops: c.Operations, Revision: r.revision, AcknowledgeUnsigned: true}}
	r.operationID = cmd.OperationID
	r.State = "unknown"
	r.retainUntil = time.Time{}
	_, e = m.Submit(ctx, a, cmd)
	m.resolveManual(r)
	switch r.State {
	case "installed":
		return r.outcome, nil
	case "unknown":
		return OperationStatus{Phase: "unknown"}, nil
	}
	if e == nil {
		e = ErrManualReview
	}
	return none, e
}
func (m *Manager) validateManual(ctx context.Context, a contract.Actor, mc *manualCommit, staged packages.StagedPackage) error {
	rc := staged.Receipt()
	r := mc.review
	if !m.manualEnabled() || staged.ManualReason() != r.Reason || r.sources != m.manualSources() {
		return ErrManualReview
	}
	if !time.Now().Before(r.Expires) || rc.Verification != packages.ManualVerification || rc.Digest != r.Digest || rc.Manifest.ID != r.AddonID || rc.Manifest.Version != r.Version || m.manualRevision(rc) != r.revision || !reflect.DeepEqual(r.policy, m.requests(rc)) {
		return ErrManualReview
	}
	return m.checkManualTarget(ctx, a, rc)
}

// A source writer can keep the commit waiting past logout or expiry. Validate
// only after obtaining the publication lock and retain the lock on success.
func (m *Manager) holdManualPolicy(ctx context.Context, a contract.Actor, r *manualReview) (func(), error) {
	unlock, ok := m.catalog.Sources.HoldPolicy(r.sources)
	if !ok {
		return nil, ErrManualReview
	}
	if !m.manualEnabled() || m.admin == nil || m.admin(ctx, a) != nil || !time.Now().Before(r.Expires) {
		unlock()
		return nil, ErrManualReview
	}
	return unlock, nil
}
