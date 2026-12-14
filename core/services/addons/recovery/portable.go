// SPDX-License-Identifier: MIT
package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strconv"
	"unicode/utf8"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"golang.org/x/mod/semver"
)

func (r *Recovery) bindings(ctx context.Context, action string, q PortableRequest, data json.RawMessage) (BindingResult, error) {
	if action == "preview" && len(data) == 0 {
		return BindingResult{}, nil
	}
	if r.cfg.Bindings == nil {
		if len(data) != 0 {
			return BindingResult{}, ErrUnavailable
		}
		return BindingResult{}, nil
	}
	return r.cfg.Bindings(ctx, action, q.IDs, data, q.Users, q.Agents, q.RestoreID)
}

func (r *Recovery) inventory(ctx context.Context, ids []string, out *PortableResult) (map[string]Info, error) {
	infos := map[string]Info{}
	for _, id := range ids {
		info, e := r.cfg.Host.Info(ctx, id)
		if e != nil {
			return nil, e
		}
		infos[id] = info
		m := info.Receipt.Manifest
		row := PortableAddon{ID: id, Version: m.Version, Format: strconv.FormatUint(m.DataFormat.Max, 10), Omissions: append([]string{"exports", "tmp"}, m.Data.CachePaths()...)}
		if !info.Installed || m.ID != id {
			row.Unsupported = "Install the matching package first."
		} else if r.cfg.SplitConnectors && m.Capabilities.Connector != nil {
			row.Unsupported = "Connector recovery requires a single LocalAI process."
		} else if m.LibrarySources != nil {
			row.Unsupported = "Instance activation and library credentials stay on the source."
		} else if (m.Capabilities.OwnerData || m.Capabilities.Delegation != nil || m.Capabilities.ExecutionProvider != nil || slices.ContainsFunc(m.Capabilities.Events, func(d contract.EventDeclaration) bool { return d.Recipients != "" })) && (m.Data == nil || m.Data.Portable == nil) {
			row.Unsupported = "Install a package that declares its embedded account and agent references."
		} else if m.Data != nil && m.Data.Portable != nil {
			p := m.Data.Portable
			if p.Validate() != nil {
				return nil, ErrIncompatibleFormat
			}
			row.Unsupported = p.Unsupported
			for _, d := range p.Dependencies {
				row.Dependencies = append(row.Dependencies, d.ID)
				dep, e := r.cfg.Host.Info(ctx, d.ID)
				if e != nil {
					return nil, e
				}
				if !dep.Installed {
					if d.Optional {
						row.Omissions = append(row.Omissions, d.ID)
					} else {
						row.Unsupported += " Requires " + d.ID + "."
					}
				}
			}
		}
		if row.Unsupported != "" {
			out.Blockers = append(out.Blockers, id+": "+row.Unsupported)
		}
		out.Addons = append(out.Addons, row)
	}
	return infos, nil
}

func portableCompatible(item portableItem, info Info) error {
	if e := checkRestoreCompatibility(item.Package, info); e != nil {
		return e
	}
	m := info.Receipt.Manifest
	if !info.Installed || m.ID != item.ID || item.Package.DataFormat < m.DataFormat.Min || !reflect.DeepEqual(item.Data, m.Data) {
		return ErrIncompatibleFormat
	}
	if item.Package.Version != m.Version {
		src, dst := "v"+item.Package.Version, "v"+m.Version
		if !semver.IsValid(src) || !semver.IsValid(dst) || semver.Compare(src, dst) > 0 {
			return ErrIncompatibleFormat
		}
	}
	if item.Package.PublisherPrincipal == "" && item.Package.Digest != info.Receipt.Digest {
		return ErrIdentityChanged
	}
	return nil
}

// Portable serializes archive processing across requests to bound memory and
// ensure a single durable decision for every selected group of add-ons.
func (r *Recovery) Portable(ctx context.Context, actor Actor, action string, q PortableRequest) (out PortableResult, err error) {
	if err = r.admin(ctx, actor); err != nil {
		return out, err
	}
	if !r.locks.portable.TryLock() {
		return out, ErrBusy
	}
	defer r.locks.portable.Unlock()
	policy, ok := r.cfg.Policy.(PortablePolicy)
	if !ok {
		return out, ErrUnavailable
	}
	if err = r.settlePortable(ctx); err != nil {
		return out, err
	}
	if action == "handoff" {
		return r.handoff(ctx, q)
	}
	var archive portableArchive
	switch action {
	case "inventory":
	case "export", "preview", "restore":
		if utf8.RuneCountInString(q.Passphrase) < 12 || len(q.Passphrase) > 1024 {
			return out, ErrInvalid
		}
		if action != "export" {
			archive, err = openPortable(q.Archive, q.Passphrase)
			if err != nil {
				return out, err
			}
			out.RestoreID = portableHash(q.Archive)
			if action == "restore" && q.RestoreID != out.RestoreID {
				return out, ErrConfirmation
			}
			q.RestoreID = out.RestoreID
			q.IDs = nil
			for _, item := range archive.Items {
				q.IDs = append(q.IDs, item.ID)
			}
			if action == "restore" {
				done, e := r.portableReceipt(q.RestoreID)
				if e == nil {
					return done.Result, nil
				}
				if !errors.Is(e, fs.ErrNotExist) {
					return out, e
				}
			}
		}
	default:
		return out, ErrInvalid
	}
	if len(q.IDs) == 0 || len(q.IDs) > 64 {
		return out, ErrInvalid
	}
	seen := map[string]bool{}
	for _, id := range q.IDs {
		if seen[id] || validID(id) != nil {
			return out, ErrInvalid
		}
		seen[id] = true
		unlock, e := r.lock(id)
		if e != nil {
			return out, e
		}
		defer unlock()
		if r.Blocked(id) {
			return out, ErrNeedsRecovery
		}
	}
	infos, e := r.inventory(ctx, q.IDs, &out)
	if e != nil {
		return out, e
	}
	if action == "inventory" {
		out.Handoffs, err = r.pendingHandoffs(q.IDs)
		return out, err
	}
	for _, item := range archive.Items {
		if e = portableCompatible(item, infos[item.ID]); e != nil {
			out.Blockers = append(out.Blockers, item.ID+": "+e.Error())
		}
	}
	if len(out.Blockers) > 0 {
		if action == "preview" {
			return out, nil
		}
		return out, ErrIncompatibleFormat
	}
	if action == "preview" {
		return r.preparePortable(ctx, q, archive, infos, out, nil)
	}
	drain, cancel := context.WithTimeout(ctx, r.cfg.DrainTimeout)
	_, e = r.bindings(drain, "hold", q, nil)
	cancel()
	if e != nil {
		return out, e
	}
	defer func() {
		d, cancel := r.detached(ctx)
		defer cancel()
		_, e := r.bindings(d, "release", q, nil)
		err = errors.Join(err, e)
	}()
	for _, id := range q.IDs {
		hold, cancel := context.WithTimeout(ctx, r.cfg.DrainTimeout)
		pause := r.cfg.Policy.Hold
		if action == "export" {
			pause = policy.HoldExport
		}
		release, e := pause(hold, id)
		cancel()
		if e != nil {
			return out, e
		}
		defer release()
		stopped, e := r.cfg.Host.Quiesce(ctx, id)
		if e != nil {
			return out, e
		}
		defer func() {
			if r.Blocked(id) || action == "restore" && (err != nil || !infos[id].Running) {
				stopped.Release()
				return
			}
			d, stop := r.detached(ctx)
			defer stop()
			err = errors.Join(err, stopped.Resume(d))
		}()
	}
	if err = r.admin(ctx, actor); err != nil {
		return out, err
	}
	if action == "restore" {
		return r.preparePortable(ctx, q, archive, infos, out, policy)
	}
	remaining := int64(PortableLimit)
	archive.Version = 1
	for _, id := range q.IDs {
		item, e := r.capturePortable(ctx, id, infos[id], &remaining)
		if e != nil {
			return out, e
		}
		archive.Items = append(archive.Items, item)
	}
	b, e := r.bindings(ctx, "export", q, nil)
	if e != nil {
		return out, e
	}
	if len(b.Blockers) > 0 {
		return out, ErrUnavailable
	}
	archive.Bindings = b.Data
	archive.Omissions = b.Omissions
	out.Omissions = b.Omissions
	out.Archive, err = sealPortable(archive, q.Passphrase)
	return out, err
}

func (r *Recovery) preparePortable(ctx context.Context, q PortableRequest, a portableArchive, infos map[string]Info, out PortableResult, apply PortablePolicy) (PortableResult, error) {
	if !uniqueTargets(q.Users) || !uniqueTargets(q.Agents) {
		out.Blockers = append(out.Blockers, "Map each identity to a different destination.")
	}
	op, e := r.newBackupID()
	if e != nil {
		return out, e
	}
	j := portableJournal{IDs: q.IDs, Op: op, Prior: map[string]json.RawMessage{}, WithBindings: len(a.Bindings) > 0}
	for _, item := range a.Items {
		id := item.ID
		stage := r.stagedPath(id, op)
		defer func() { _ = os.RemoveAll(stage) }()
		p := referencePlan{rec: r, ctx: ctx, id: id, request: q, out: &out, hashes: map[string]string{}}
		if e = p.stage(item, stage, infos[id].Receipt.Manifest.Data); e != nil {
			return out, e
		}
		current, e := r.cfg.Policy.Export(ctx, id)
		if e != nil {
			return out, e
		}
		if apply != nil {
			j.Prior[id], e = apply.CaptureRollback(id)
			if e != nil {
				return out, e
			}
		}
		var state struct{ Resources map[string]json.RawMessage }
		if e = json.Unmarshal(current.Policy, &state); e != nil {
			return out, e
		}
		files, e := os.ReadDir(r.dataDir(id))
		if e != nil && !errors.Is(e, fs.ErrNotExist) {
			return out, e
		}
		if len(files) > 0 || len(state.Resources) > 0 {
			out.Conflicts = append(out.Conflicts, id+": replace existing data and access rules")
		}
		if len(out.Blockers) == 0 {
			if e = r.applyPolicy(ctx, item, q.Users, true); e != nil {
				out.Blockers = append(out.Blockers, id+": destination policy rejects access")
			}
		}
	}
	b, e := r.bindings(ctx, "preview", q, a.Bindings)
	if e != nil {
		return out, e
	}
	out.Agents = unique(append(out.Agents, b.Agents...))
	out.Users = unique(append(out.Users, b.Users...))
	out.Omissions = unique(append(append(out.Omissions, a.Omissions...), b.Omissions...))
	out.Conflicts = unique(append(out.Conflicts, b.Conflicts...))
	out.Blockers = unique(append(out.Blockers, b.Blockers...))
	out.Paused = b.Paused
	if apply == nil {
		return out, nil
	}
	if len(out.Blockers) > 0 {
		return out, ErrMappingInvalid
	}
	if len(out.Conflicts) > 0 && !q.Replace {
		return out, ErrConfirmation
	}
	j.Result = out
	return r.commitPortable(ctx, j, q, a)
}

func (r *Recovery) applyPolicy(ctx context.Context, item portableItem, users map[string]string, preview bool) error {
	_, e := r.cfg.Policy.Restore(ctx, item.ID, PolicyExport{Policy: item.Policy}, RestoreOptions{Mapping: users, Portable: true, Preview: preview, Account: func(ctx context.Context, user string) error { return r.checkUser(ctx, item.ID, user) }})
	return e
}
