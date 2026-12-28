package modelupdates

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/core/services/modeladmin"
	"github.com/mudler/LocalAI/pkg/modelartifacts"
	"github.com/mudler/LocalAI/pkg/utils"
	"github.com/mudler/xlog"
)

// Why a model with a kept version cannot go back to it now.
const (
	// NoRollbackBusy: an upgrade or a roll back of the model runs.
	NoRollbackBusy = "busy"
	// NoRollbackFiles: files of the kept version are gone, and cannot be
	// downloaded again.
	NoRollbackFiles = "files_missing"
	// NoRollbackShared: another model uses files that the roll back would
	// replace.
	NoRollbackShared = "files_shared"
	// NoRollbackBackend: the backend of the kept version is not installed.
	NoRollbackBackend = "backend_missing"
	// NoRollbackRecord: only old files are left, without the config that used
	// them (an upgrade by an older release, or a reinstall since).
	NoRollbackRecord = "no_record"
)

// ErrNoRollback refuses a roll back that cannot work.
type ErrNoRollback struct {
	// Reason is one of the NoRollback codes.
	Reason string
	Detail string
}

func (e *ErrNoRollback) Error() string {
	return "the model cannot be rolled back: " + e.Detail
}

// PreviousModel is the kept version of a model and what a roll back to it
// does.
type PreviousModel struct {
	gallery.PreviousVersion
	// Reason says why it cannot be rolled back now (a NoRollback code), empty
	// when it can.
	Reason string
	// Download is true when files of the kept version are no longer on disk
	// and must be downloaded again. DownloadSize is their size in bytes.
	Download     bool
	DownloadSize int64
	// ConfigEdited is true when the model config was edited after the change
	// that kept the version: the roll back undoes these edits.
	ConfigEdited bool
}

type keptCopy struct{ path, sha256 string }

// keptCopies is the replaced files of a kept version that are still on disk
// as they were, by their place in that version.
func (u *Upgrader) keptCopies(k *gallery.KeptModel) map[string]keptCopy {
	out := map[string]keptCopy{}
	if k == nil {
		return out
	}
	managed := managedIndex(k.Previous.Managed)
	for _, f := range k.Files {
		if utils.VerifyPath(f.Copy, u.modelsPath()) != nil || !u.fs().Exists(u.path(f.Copy)) || fileSize(u.path(f.Copy)) != f.Size {
			continue
		}
		out[f.Path] = keptCopy{path: f.Copy, sha256: managed[f.Path].SHA256}
	}
	return out
}

func fileSize(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}

// keptModel is the record of the version that a confirmed change replaced, or
// nil when previous versions are not kept. before is the version kept until
// now.
func (u *Upgrader) keptModel(j *gallery.Journal, before *gallery.KeptModel) *gallery.KeptModel {
	if j.Previous == nil || u.KeepPrevious != nil && !u.KeepPrevious() {
		return nil
	}
	k := &gallery.KeptModel{ReplacedAt: u.now(), ChangeID: j.OpID, Newer: j.Rollback && (before == nil || !before.Newer), Previous: *j.Previous, NextConfigSHA256: j.ToConfigSHA256}
	// The version kept before this one goes, so its record does too.
	if sc, err := decodeSidecar(k.Previous.Sidecar); err == nil {
		sc.Kept = nil
		if data, err := yaml.Marshal(sc); err == nil {
			k.Previous.Sidecar = base64.StdEncoding.EncodeToString(data)
		}
	}
	for _, f := range j.Files {
		if f.Prev != "" && u.fs().Exists(u.path(f.Prev)) {
			k.Files = append(k.Files, gallery.KeptFile{Path: f.Path, Copy: f.Prev, Size: fileSize(u.path(f.Prev))})
		}
	}
	return k
}

func decodeSidecar(encoded string) (*gallery.ModelConfig, error) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	var sc gallery.ModelConfig
	return &sc, yaml.Unmarshal(data, &sc)
}

// dropOlder deletes the old files that do not belong to the kept version: one
// previous version is kept, or none. A file that cannot go (another model uses
// it) stays listed for RemoveOld. The caller holds the lock of the model.
func (u *Upgrader) dropOlder(name string) {
	defer gallery.LockSidecar(name)()
	sc, err := gallery.ReadSidecar(u.modelsPath(), name)
	if err != nil || sc.Upgrade == nil || !sc.Upgrade.Terminal() {
		return
	}
	inUse := gallery.FilesInUse(u.SystemState, name)
	kept := []string{}
	for _, rel := range sc.Upgrade.RetainedFiles {
		if utils.VerifyPath(rel, u.modelsPath()) == nil && !u.fs().Exists(u.path(rel)) {
			continue // moved back in place, or already removed
		}
		if sc.Kept != nil && slices.ContainsFunc(sc.Kept.Files, func(f gallery.KeptFile) bool { return f.Copy == rel }) {
			kept = append(kept, rel)
			continue
		}
		if err := utils.VerifyPath(rel, u.modelsPath()); err != nil || len(inUse[rel]) > 0 {
			kept = append(kept, rel)
			continue
		}
		if err := u.fs().Remove(u.path(rel)); err != nil {
			xlog.Warn("Could not remove an old file of a model", "model", name, "file", rel, "error", err)
			kept = append(kept, rel)
		}
	}
	if slices.Equal(kept, sc.Upgrade.RetainedFiles) {
		return
	}
	sc.Upgrade.RetainedFiles = kept
	if err := gallery.WriteSidecar(u.modelsPath(), name, sc); err != nil {
		xlog.Warn("Could not write the gallery file of a model", "model", name, "error", err)
	}
}

// planRollback works out the change back to the kept version of a model. It
// reads the disk only, and returns an *ErrNoRollback when it cannot work.
func (u *Upgrader) planRollback(name string, sc *gallery.ModelConfig) (*change, error) {
	k := sc.Kept
	if k == nil {
		return nil, gallery.ErrNoPreviousVersion
	}
	target, err := decodeSidecar(k.Previous.Sidecar)
	if err != nil || k.Previous.Origin == nil {
		return nil, &ErrNoRollback{Reason: NoRollbackRecord, Detail: "the record of its previous version cannot be read"}
	}
	config, err := base64.StdEncoding.DecodeString(k.Previous.ConfigYAML)
	if err != nil {
		return nil, &ErrNoRollback{Reason: NoRollbackRecord, Detail: "the config of its previous version cannot be read"}
	}
	disk, err := u.fs().ReadFile(u.path(name + ".yaml"))
	if err != nil {
		return nil, fmt.Errorf("read the model config: %w", err)
	}
	final, err := carryOperatorState(disk, config)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Backend   string                `yaml:"backend"`
		Artifacts []modelartifacts.Spec `yaml:"artifacts"`
	}
	if err := yaml.Unmarshal(config, &parsed); err != nil {
		return nil, &ErrNoRollback{Reason: NoRollbackRecord, Detail: "the config of its previous version cannot be read"}
	}
	for _, a := range parsed.Artifacts {
		if a.Resolved == nil {
			continue
		}
		rel, err := modelartifacts.RelativeSnapshotPath(a.Resolved.CacheKey)
		if err != nil || !u.fs().Exists(u.path(rel)) {
			return nil, &ErrNoRollback{Reason: NoRollbackFiles, Detail: "the files of its previous version are no longer on disk"}
		}
	}
	staged, err := u.stageList(name, sc, target, true)
	if err != nil {
		return nil, &ErrNoRollback{Reason: NoRollbackFiles, Detail: err.Error()}
	}
	current := managedIndex(sc.Managed)
	inUse := gallery.FilesInUse(u.SystemState, name)
	for _, f := range staged {
		if users := inUse[f.Path]; len(users) > 0 {
			return nil, &ErrNoRollback{Reason: NoRollbackShared, Detail: fmt.Sprintf("%s is also used by %s", f.Path, strings.Join(users, ", "))}
		}
		if f.Next == "" || f.Keep || f.Content != "" {
			continue
		}
		// The same address with another checksum serves the new file now.
		if now := current[f.Path]; f.URI == "" || now.URI == f.URI && !strings.EqualFold(now.SHA256, f.SHA256) {
			return nil, &ErrNoRollback{Reason: NoRollbackFiles, Detail: f.Path + " of its previous version is no longer on disk and cannot be downloaded again"}
		}
	}
	origin := *k.Previous.Origin
	return &change{
		sc: sc, gallery: target, disk: disk, finalYAML: final, staged: staged, attempts: 1, rollback: true, backend: parsed.Backend,
		to: &gallery.Previous{Origin: &origin, ConfigSHA256: gallery.SHA256Hex(final), Managed: k.Previous.Managed},
		// Held, so that no update brings the replaced version back. Undoing a
		// roll back restores the hold the version had.
		hold: !k.Newer || target.Hold, heldByRollback: !k.Newer || target.HeldByRollback,
	}, nil
}

// carryOperatorState returns target with the operator state (pinned,
// disabled) of the config on disk, byte for byte when it has it already.
func carryOperatorState(disk, target []byte) ([]byte, error) {
	mine, err := parseConfig(disk)
	if err != nil {
		return nil, err
	}
	out, err := parseConfig(target)
	if err != nil {
		return nil, err
	}
	changed := false
	for _, key := range modeladmin.OperatorStateKeys {
		v, has := mine[key]
		old, had := out[key]
		if has == had && sameValue(v, old) {
			continue
		}
		changed = true
		if has {
			out[key] = v
		} else {
			delete(out, key)
		}
	}
	if !changed {
		return target, nil
	}
	return yaml.Marshal(out)
}

// RollBack puts the kept version of a model back, through the same steps as an
// upgrade: a version that does not load is taken back out. The version it
// replaces is kept in its turn. The model is held after it.
func (u *Upgrader) RollBack(ctx context.Context, req Request) error {
	if err := utils.VerifyPath(req.Name+".yaml", u.modelsPath()); err != nil {
		return ErrNotFound
	}
	unlock, err := u.acquire(ctx, req.Name)
	if err != nil {
		return err
	}
	defer unlock()
	sc, err := u.readUpgradable(req.Name)
	if err != nil {
		return err
	}
	if sc.Upgrade != nil && !sc.Upgrade.Terminal() {
		return ErrBusy
	}
	c, err := u.planRollback(req.Name, sc)
	if err != nil {
		return u.relErr(err)
	}
	c.req = req
	_, err = u.apply(ctx, *c)
	return u.relErr(err)
}

// PreviousVersion returns the version kept of a model and whether it can come
// back, or nil when nothing is kept.
func (u *Upgrader) PreviousVersion(ctx context.Context, name string) (*PreviousModel, error) {
	sc, err := u.readUpgradable(name)
	if err != nil {
		return nil, err
	}
	return u.previousVersion(ctx, name, sc), nil
}

// PreviousVersions lists the versions kept of the models.
func (u *Upgrader) PreviousVersions(ctx context.Context) ([]PreviousModel, error) {
	names, err := gallery.SidecarNames(u.modelsPath())
	if err != nil {
		return nil, err
	}
	var out []PreviousModel
	for _, name := range names {
		sc, err := u.readUpgradable(name)
		if err != nil {
			continue
		}
		if p := u.previousVersion(ctx, name, sc); p != nil {
			out = append(out, *p)
		}
	}
	return out, nil
}

func (u *Upgrader) previousVersion(ctx context.Context, name string, sc *gallery.ModelConfig) *PreviousModel {
	busy := !sc.Upgrade.Terminal()
	p := &PreviousModel{PreviousVersion: gallery.PreviousVersion{Name: name, Current: sc.Origin.EntryDigest, Held: sc.Hold}}
	if sc.Upgrade != nil {
		for _, rel := range sc.Upgrade.RetainedFiles {
			if utils.VerifyPath(rel, u.modelsPath()) == nil {
				p.Size += fileSize(u.path(rel))
			}
		}
		p.ReplacedAt = sc.Upgrade.UpdatedAt
	}
	if sc.Kept == nil {
		if sc.Upgrade == nil || len(sc.Upgrade.RetainedFiles) == 0 || busy {
			return nil
		}
		p.Reason = NoRollbackRecord
		return p
	}
	p.ReplacedAt, p.ChangeID, p.Newer = sc.Kept.ReplacedAt, sc.Kept.ChangeID, sc.Kept.Newer
	if sc.Kept.Previous.Origin != nil {
		p.Version = sc.Kept.Previous.Origin.EntryDigest
	}
	if busy {
		p.Reason = NoRollbackBusy
		return p
	}
	c, err := u.planRollback(name, sc)
	if err != nil {
		p.Reason = NoRollbackFiles
		var refused *ErrNoRollback
		if errors.As(err, &refused) {
			p.Reason = refused.Reason
		}
		return p
	}
	if c.backend != "" && u.BackendAvailable != nil {
		if ok, err := u.BackendAvailable(c.backend); err == nil && !ok {
			p.Reason = NoRollbackBackend
			return p
		}
	}
	p.ConfigEdited = gallery.SHA256Hex(c.disk) != sc.Kept.NextConfigSHA256
	for _, f := range c.staged {
		if f.Next == "" || f.Keep || f.Content != "" {
			continue
		}
		size := u.remoteSize(ctx, f.URI)
		if size <= 0 {
			p.Reason, p.Download, p.DownloadSize = NoRollbackFiles, false, 0
			return p
		}
		p.Download = true
		p.DownloadSize += size
	}
	return p
}

// remoteSizeFor is how long the answer about a remote file is used again.
const remoteSizeFor = 5 * time.Minute

type remoteSize struct {
	size int64
	at   time.Time
}

// remoteSize asks for the size of a file to download again, 0 when it cannot
// be had. The list of kept versions is read often, so it remembers the answer
// for a while.
func (u *Upgrader) remoteSize(ctx context.Context, uri string) int64 {
	u.mu.Lock()
	known, ok := u.remote[uri]
	u.mu.Unlock()
	if ok && u.now().Sub(known.at) < remoteSizeFor {
		return known.size
	}
	size := u.contentLength(ctx, uri)
	if ctx.Err() != nil {
		return size
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.remote == nil {
		u.remote = map[string]remoteSize{}
	}
	u.remote[uri] = remoteSize{size: size, at: u.now()}
	return size
}
