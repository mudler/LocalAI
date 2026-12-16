// SPDX-License-Identifier: MIT
package addons

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/addons/packages"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// SetRecovery attaches the data recovery of the owner. An add-on with data is
// then upgraded through it: backed up and verified, migrated while nothing
// else touches the data, and published only when it is healthy. Add-ons
// without data keep the plain upgrade. It is owner-only and set once, before
// commands are served.
func (m *Manager) SetRecovery(r *recovery.Recovery) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recovery = r
}

// RecoveryHost returns the manager as the recovery package reaches it. Each
// call takes the manager's lock; it is for use outside a command.
func (m *Manager) RecoveryHost() recovery.UpgradeHost { return &managerHost{m: m} }

// managerHost adapts the manager to recovery.UpgradeHost. With locked set the
// caller holds both locks during reconciliation. An upgrade holds opMu
// throughout and takes mu only for callbacks that touch manager state.
type managerHost struct {
	m       *Manager
	locked  bool
	publish func(ctx context.Context, receipt packages.PackageReceipt, number uint64) error
	// operationID and identity are those of the upgrade, when there is one.
	operationID, identity string
	beforeCommit          func(packages.PackageReceipt) error
	publisherRelease      func()
}

func (h *managerHost) lock() func() {
	if h.locked {
		return func() {}
	}
	h.m.lockState()
	return h.m.mu.Unlock
}

// A standalone recovery must join the lifecycle execution gate before it
// changes a process. Reads such as Info only need the state lock.
func (h *managerHost) lockRuntime() func() {
	if h.locked || h.operationID != "" {
		return h.lock()
	}
	h.m.opMu.Lock()
	h.m.lockState()
	return func() {
		h.m.mu.Unlock()
		h.m.opMu.Unlock()
	}
}

func lastReceipt(st Status) (packages.PackageReceipt, bool) {
	if r, ok := currentReceipt(st); ok {
		return r, true
	}
	if n := len(st.Generations); n > 0 {
		return st.Generations[n-1].Receipt, true
	}
	return packages.PackageReceipt{}, false
}

func (h *managerHost) Info(ctx context.Context, id string) (recovery.Info, error) {
	defer h.lock()()
	m := h.m
	if e := m.check(ctx); e != nil {
		return recovery.Info{}, e
	}
	if m.uncertain || m.runtimeRecoveryRequired {
		return recovery.Info{}, ErrRecoveryRequired
	}
	if !h.locked && h.operationID == "" && m.executing == id {
		return recovery.Info{}, recovery.ErrBusy
	}
	st := m.journal.Addons[id]
	info := recovery.Info{Installed: st.Installed, Enabled: st.DesiredEnabled, Generation: st.Generation, Required: m.protects(st)}
	if r, ok := lastReceipt(st); ok {
		info.Receipt = r
	}
	if _, ok := m.instances[id]; ok {
		info.Running = true
	}
	for _, g := range st.Generations {
		info.Published = append(info.Published, g.Number)
	}
	return info, nil
}

type quiesced struct {
	h  *managerHost
	id string
}

func (h *managerHost) Quiesce(ctx context.Context, id string) (recovery.Quiesced, error) {
	defer h.lockRuntime()()
	m := h.m
	if e := m.check(ctx); e != nil {
		return nil, e
	}
	if m.uncertain || m.runtimeRecoveryRequired {
		return nil, ErrRecoveryRequired
	}
	if m.quiesced == nil {
		m.quiesced = map[string]bool{}
	}
	if m.quiesced[id] {
		return nil, recovery.ErrBusy
	}
	m.quiesced[id] = true
	if instance, ok := m.instances[id]; ok && m.runtime != nil {
		// Stopping belongs to the owner, not to the request: a canceled
		// request must not leave a half stopped process.
		dctx, release := m.detached(ctx)
		defer release()
		if e := m.stopProcess(dctx, instance); e != nil {
			delete(m.quiesced, id)
			return nil, e
		}
		delete(m.instances, id)
	}
	return &quiesced{h: h, id: id}, nil
}

func (q *quiesced) Resume(ctx context.Context) error {
	defer q.h.lockRuntime()()
	m := q.h.m
	delete(m.quiesced, q.id)
	if m.closed || m.uncertain || m.runtimeRecoveryRequired {
		return nil
	}
	// The start failure of this add-on is an observation like any other.
	return m.syncRuntime(ctx, q.id)
}

func (q *quiesced) Release() {
	defer q.h.lockRuntime()()
	delete(q.h.m.quiesced, q.id)
}

func (h *managerHost) Commit(ctx context.Context, candidate recovery.Candidate) (packages.PackageReceipt, error) {
	staged, ok := candidate.(packages.StagedPackage)
	if !ok {
		return packages.PackageReceipt{}, ErrConflict
	}
	defer h.lockRuntime()()
	m := h.m
	if e := m.admit(staged.Receipt()); e != nil {
		return packages.PackageReceipt{}, e
	}
	if h.beforeCommit != nil {
		if err := h.beforeCommit(staged.Receipt()); err != nil {
			return packages.PackageReceipt{}, err
		}
	} else if staged.Receipt().RequiresPublisherLease() {
		return packages.PackageReceipt{}, ErrForbidden
	}
	installer := m.installer
	var receipt packages.PackageReceipt
	var e error
	m.outsideState("commit", func() {
		receipt, h.publisherRelease, e = installer.CommitForPublication(ctx, staged)
		if e == nil {
			e = syncPackage(receipt.Directory)
		}
	})
	if e != nil {
		return packages.PackageReceipt{}, e
	}
	if m.boundary != nil {
		if e = m.boundary("published"); e != nil {
			m.uncertain = true
			return packages.PackageReceipt{}, e
		}
	}
	return receipt, nil
}

func (h *managerHost) StartCandidate(ctx context.Context, id string, receipt packages.PackageReceipt, number uint64) error {
	defer h.lockRuntime()()
	m := h.m
	if e := m.admit(receipt); e != nil {
		return e
	}
	if h.operationID != "" {
		m.noteCandidate(id, number, h.operationID, h.identity)
	}
	if m.runtime == nil {
		return nil
	}
	started, e := m.startProcess(ctx, receipt, number)
	if e != nil {
		return e
	}
	m.instances[id] = started
	delete(m.startFailed, id)
	return nil
}

func (h *managerHost) StopCandidate(ctx context.Context, id string) error {
	defer h.lockRuntime()()
	m := h.m
	instance, ok := m.instances[id]
	if !ok || m.runtime == nil {
		return nil
	}
	if e := m.stopProcess(ctx, instance); e != nil {
		return e
	}
	delete(m.instances, id)
	return nil
}

func (h *managerHost) Publish(ctx context.Context, id string, receipt packages.PackageReceipt, number uint64) error {
	if h.publish == nil {
		return errors.New("no publication in progress")
	}
	return h.publish(ctx, receipt, number)
}

func (m *Manager) dataBlocked(id string) bool { return m.recovery != nil && m.recovery.Blocked(id) }

// reconcileData finishes or undoes what a crash left in the data recovery
// journals, before any process is started. An error leaves the add-on
// blocked, which is the safe state: nothing here starts anything.
func (m *Manager) reconcileData(ctx context.Context) {
	if m.recovery == nil {
		return
	}
	_ = m.recovery.With(&managerHost{m: m, locked: true}).Reconcile(ctx)
}

// upgradeWithRecovery runs the upgrade of an add-on with data through the
// recovery package. The caller holds the lock. The generation is published
// with the journal ordering of a plain upgrade, from inside the recovery
// sequence, once the candidate has migrated the data and is healthy.
func (m *Manager) upgradeWithRecovery(ctx context.Context, cmd LifecycleCommand, op journalOperation, next *Status, staged packages.StagedPackage, automatic bool, fail func(...error) (OperationStatus, error)) (OperationStatus, error) {
	var result OperationStatus
	var applyErr error
	applied := false
	host := &managerHost{m: m, operationID: cmd.OperationID, identity: next.Identity}
	baseGeneration := next.Generation
	host.beforeCommit = func(r packages.PackageReceipt) error { return m.checkPublisherPublication(ctx, op, r, automatic) }
	defer func() {
		if host.publisherRelease != nil {
			host.publisherRelease()
		}
	}()
	host.publish = func(_ context.Context, receipt packages.PackageReceipt, number uint64) error {
		defer host.lock()()
		if err := m.checkOperation(op, baseGeneration); err != nil {
			return err
		}
		if !m.quiesced[cmd.AddonID] || m.recovery.StateOf(cmd.AddonID) != recovery.StateUpgrading {
			return ErrRecoveryRequired
		}
		if number != baseGeneration+1 {
			return ErrConflict
		}
		next.Generation = number
		next.Generations = append(next.Generations, Generation{Number: number, Receipt: receipt})
		next.Installed = true
		if e := os.MkdirAll(filepath.Dir(next.GrantsPath), 0700); e != nil {
			return e
		}
		op.Next = next
		op.Status.Generation = next.Generation
		op.Status.Phase = string(lifecyclePrepared)
		m.journal.Operations[cmd.OperationID] = op
		if e := m.persist(string(lifecyclePrepared)); e != nil {
			applyErr = e
			result = op.Status
			return e
		}
		var e error
		result, e = m.applyCurrent(ctx, op, automatic)
		if e != nil {
			applyErr = e
			return e
		}
		applied = true
		return nil
	}
	rec := m.recovery.With(host).WithProgress(func(stage string) error {
		defer host.lock()()
		if err := m.checkOperation(op, baseGeneration); err != nil {
			return err
		}
		return m.upgradeStage(cmd.OperationID, stage)
	})
	run := rec.UpgradeReceipt
	if cmd.MoveFrom != "" {
		run = rec.MoveReceipt
	}
	var e error
	m.outsideState("recovery", func() {
		_, e = run(ctx, cmd.AddonID, staged)
	})
	switch {
	case applyErr != nil:
		if errors.Is(applyErr, ErrOperationFailed) {
			m.forgetCandidate(cmd.AddonID)
			m.sweepPackages()
			return result, e
		}
		if m.runtime != nil {
			m.runtimeRecoveryRequired = true
			_ = m.runtime.Close(context.Background())
		}
		return result, applyErr
	case applied:
		m.syncSkills(ctx, cmd.AddonID)
		e = m.syncFor(ctx, cmd.AddonID)
		m.sweepPackages()
		return result, e
	case e != nil:
		return fail(e)
	}
	return fail(logOnly("the upgrade ended without publishing a generation and without an error"))
}

// Recovery returns the data recovery of the owner for an administrator. It
// is the one entry the management routes use: the administrator check is the
// manager's own, never the request's.
func (m *Manager) Recovery(ctx context.Context, actor contract.Actor) (*recovery.Recovery, error) {
	if e := m.authorize(ctx, actor); e != nil {
		return nil, e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.recovery == nil {
		return nil, ErrNotOwner
	}
	if m.uncertain || m.runtimeRecoveryRequired {
		return nil, ErrRecoveryRequired
	}
	return m.recovery, nil
}

// DataRecovery returns the data recovery without an administrator check. It
// is for the owner's own startup wiring, never for a request.
func (m *Manager) DataRecovery() *recovery.Recovery {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.recovery
}
