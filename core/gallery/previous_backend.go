package gallery

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/xlog"
)

// previousSuffix names the one previous build kept next to a backend, for a
// roll back: "<backend>.backup.kept-rollback". It has the form of a build
// that keepPreviousBuild moved aside, so an older LocalAI does not list it as
// a backend, and the storage reclaim removes it when the disk is full.
const previousSuffix = ".backup" + keptSuffix + "rollback"

// ErrNoPreviousVersion is returned when there is no previous version to roll
// back to.
var ErrNoPreviousVersion = errors.New("no previous version is kept")

// KeptBuild is what the metadata of a kept build says about the change that
// replaced it.
type KeptBuild struct {
	// ReplacedAt is when the build was replaced.
	ReplacedAt time.Time `json:"replaced_at"`
	// ChangeID is the operation that replaced it, empty when it had none.
	ChangeID string `json:"change_id,omitempty"`
	// Newer is true for a build that a roll back replaced: the newer one of the
	// two.
	Newer bool `json:"newer,omitempty"`
	// Size is what the build uses on the disk, in bytes.
	Size int64 `json:"size,omitempty"`
}

// PreviousBackend is the previous build kept of an installed backend.
type PreviousBackend struct {
	// Backend is the directory of the backend, its name when it is addressed
	// without an alias.
	Backend string
	// Current is the metadata of the installed build, Previous of the kept
	// one. Previous.Kept is never nil.
	Current  *BackendMetadata
	Previous *BackendMetadata
}

func previousBuildPath(backendPath string) string { return backendPath + previousSuffix }

// keepReplacedBuild keeps the build at backupPath, which the build at
// backendPath replaced, as the only previous one. A build that cannot be kept
// is removed: the backend that replaced it works, and a copy that nothing can
// find is only lost disk space.
func keepReplacedBuild(backendPath, backupPath string, kept KeptBuild) {
	err := func() error {
		md, err := readBackendMetadata(backupPath)
		if err != nil {
			return err
		}
		if md == nil {
			md = &BackendMetadata{Name: filepath.Base(backendPath)}
		}
		kept.ReplacedAt, kept.Size = time.Now().UTC(), treeSize(backupPath)
		md.Kept = &kept
		// Written before the move: from here on the sweep at start can finish
		// this step (see settlePrevious).
		if err := writeBackendMetadata(backupPath, md); err != nil {
			return err
		}
		return moveToPrevious(backendPath, backupPath)
	}()
	if err == nil {
		return
	}
	xlog.Warn("Could not keep the previous build of a backend", "backend", filepath.Base(backendPath), "error", err)
	if err := os.RemoveAll(backupPath); err != nil {
		xlog.Warn("Could not remove the previous build of a backend", "path", filepath.Base(backupPath), "error", err)
	}
}

func moveToPrevious(backendPath, backupPath string) error {
	previous := previousBuildPath(backendPath)
	if err := os.RemoveAll(previous); err != nil {
		return err
	}
	return renameBackend(backupPath, previous)
}

// settleReplacedBuild ends an install or an upgrade: the replaced build is
// kept, or removed together with the one kept before, which is no longer the
// version before this one.
func settleReplacedBuild(backendPath, backupPath string, keep *KeptBuild) {
	if keep != nil {
		keepReplacedBuild(backendPath, backupPath, *keep)
		return
	}
	for _, path := range []string{backupPath, previousBuildPath(backendPath)} {
		if err := os.RemoveAll(path); err != nil {
			xlog.Warn("Could not remove the replaced build", "path", filepath.Base(path), "error", err)
		}
	}
}

func treeSize(root string) int64 {
	var size int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				size += fi.Size()
			}
		}
		return nil
	})
	return size
}

// readPrevious returns the previous build kept of the backend in backendPath,
// or nil when there is none that can run.
func readPrevious(backendPath string) (*PreviousBackend, error) {
	dir := previousBuildPath(backendPath)
	if fi, err := os.Stat(filepath.Join(dir, runFile)); err != nil || fi.IsDir() {
		return nil, nil
	}
	previous, err := readBackendMetadata(dir)
	if err != nil || previous == nil || previous.Kept == nil {
		return nil, err
	}
	current, err := readBackendMetadata(backendPath)
	if err != nil {
		return nil, err
	}
	if current == nil {
		current = &BackendMetadata{Name: filepath.Base(backendPath)}
	}
	return &PreviousBackend{Backend: filepath.Base(backendPath), Current: current, Previous: previous}, nil
}

// ListPreviousBackends lists the previous builds kept of the installed
// backends, by name.
func ListPreviousBackends(systemState *system.SystemState) ([]PreviousBackend, error) {
	root := systemState.Backend.BackendsPath
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []PreviousBackend
	for _, e := range entries {
		name := trimSuffixOf(e.Name(), previousSuffix)
		if name == "" || !e.IsDir() {
			continue
		}
		if fi, err := os.Stat(filepath.Join(root, name)); err != nil || !fi.IsDir() {
			continue
		}
		p, err := readPrevious(filepath.Join(root, name))
		if err != nil {
			xlog.Warn("Could not read the previous build of a backend", "backend", name, "error", err)
			continue
		}
		if p != nil {
			out = append(out, *p)
		}
	}
	return out, nil
}

// backendDirectory resolves the name of an installed backend (its directory,
// an alias or a meta backend) to the directory of the build it runs.
func backendDirectory(systemState *system.SystemState, name string) (string, error) {
	name = model.ResolveBrandName(name)
	if err := ValidateBackendName(name); err != nil {
		return "", err
	}
	installed, err := ListSystemBackends(systemState)
	if err != nil {
		return "", fmt.Errorf("listing the installed backends: %w", err)
	}
	b, ok := installed.Get(name)
	if !ok || b.IsSystem {
		return "", fmt.Errorf("backend %q: %w", name, ErrBackendNotFound)
	}
	dir := filepath.Dir(b.RunFile)
	if filepath.Dir(dir) != filepath.Clean(systemState.Backend.BackendsPath) {
		return "", fmt.Errorf("%w: backend %q is not a directory of the backends path", ErrInvalidBackendName, name)
	}
	return dir, nil
}

// RollBackBackend puts the previous build of a backend back, without a
// download. The build it replaces becomes the previous one, so a roll back
// can be undone the same way. When the previous build does not start, the
// build that was installed is put back, and the previous one stays kept.
//
// The restored build is held: the automatic updates leave it alone until a
// person updates the backend or releases the hold. Undoing a roll
// back ends the hold.
func RollBackBackend(ctx context.Context, systemState *system.SystemState, modelLoader *model.ModelLoader, name string, opts ...BackendInstallOption) error {
	if systemState.DisableBackendInstall {
		return fmt.Errorf("%w: %s", ErrBackendInstallDisabled, name)
	}
	backendPath, err := backendDirectory(systemState, name)
	if err != nil {
		return WithUpgradeCode(UpgradeFailureNotInstalled, err)
	}
	release, err := backendOperations.acquire(ctx, backendPath, false)
	if err != nil {
		return fmt.Errorf("backend %q: %w", name, err)
	}
	defer release()

	p, err := readPrevious(backendPath)
	if err != nil {
		return WithUpgradeCode(UpgradeFailureSwap, fmt.Errorf("reading the previous build: %w", err))
	}
	if p == nil {
		return WithUpgradeCode(UpgradeFailureNoPrevious, fmt.Errorf("backend %q: %w", name, ErrNoPreviousVersion))
	}
	options := applyBackendInstallOptions(opts)
	check := options.startCheck
	if check == nil {
		check = newUpgradeStartCheck(modelLoader, filepath.Base(backendPath))
	}

	previousPath, backupPath := previousBuildPath(backendPath), backendPath+".backup"
	if err := keepPreviousBuild(backupPath); err != nil {
		return WithUpgradeCode(UpgradeFailureSwap, err)
	}
	if err := renameBackend(backendPath, backupPath); err != nil {
		return WithUpgradeCode(UpgradeFailureSwap, fmt.Errorf("moving the installed build aside: %w", err))
	}
	if err := renameBackend(previousPath, backendPath); err != nil {
		if restoreErr := renameBackend(backupPath, backendPath); restoreErr != nil {
			return rollbackError(ctx, UpgradeFailureSwap, err, restoreErr, backendPath)
		}
		return WithUpgradeCode(UpgradeFailureSwap, fmt.Errorf("moving the previous build into place: %w", err))
	}
	// undo puts both builds back where they were. The metadata of the
	// previous one still says that it is a kept build.
	undo := func(code UpgradeFailureCode, cause error) error {
		restoreErr := undoRollBack(backendPath, backupPath, p.Previous)
		if err := registerBackends(systemState, modelLoader); err != nil && restoreErr == nil {
			restoreErr = fmt.Errorf("registering the restored build: %w", err)
		}
		if restoreErr == nil && !(ctx.Err() != nil && errors.Is(cause, ctx.Err())) {
			return &UpgradeError{Code: code, RolledBack: true, Err: fmt.Errorf("%w; the installed build was put back", cause)}
		}
		return rollbackError(ctx, code, cause, restoreErr, backendPath)
	}
	if err := check(ctx, filepath.Join(backendPath, runFile)); err != nil {
		return undo(UpgradeFailureStart, err)
	}
	restored := *p.Previous
	restored.Kept = nil
	restored.Held = !p.Previous.Kept.Newer
	if err := writeUpgradeMetadata(backendPath, &restored); err != nil {
		return undo(UpgradeFailureSwap, fmt.Errorf("writing the metadata of the previous build: %w", err))
	}
	if err := registerBackends(systemState, modelLoader); err != nil {
		return undo(UpgradeFailureSwap, fmt.Errorf("registering the backends: %w", err))
	}
	kept := KeptBuild{Newer: !p.Previous.Kept.Newer}
	if options.keep != nil {
		kept.ChangeID = options.keep.ChangeID
	}
	keepReplacedBuild(backendPath, backupPath, kept)
	xlog.Info("Backend rolled back", "backend", filepath.Base(backendPath), "version", cmp.Or(restored.Version, restored.Digest))
	return nil
}

// undoRollBack puts the build at backupPath back at backendPath, and the one
// that is there back to the kept ones, with its metadata.
func undoRollBack(backendPath, backupPath string, previous *BackendMetadata) error {
	previousPath := previousBuildPath(backendPath)
	if err := renameBackend(backendPath, previousPath); err != nil {
		return fmt.Errorf("moving the previous build aside: %w", err)
	}
	if err := writeBackendMetadata(previousPath, previous); err != nil {
		xlog.Warn("Could not write the metadata of a kept build", "path", filepath.Base(previousPath), "error", err)
	}
	if err := renameBackend(backupPath, backendPath); err != nil {
		return fmt.Errorf("putting the installed build back: %w", err)
	}
	return nil
}

// settlePrevious finishes, at start, a swap that a crash interrupted while
// both builds were on the disk. The metadata of the builds says how far it
// got; without that word nothing is touched. It returns true when it did.
func settlePrevious(backendPath, backupPath string) (bool, error) {
	live, err := readBackendMetadata(backendPath)
	if err != nil {
		return false, err
	}
	replaced, err := readBackendMetadata(backupPath)
	if err != nil {
		return false, err
	}
	switch {
	case live != nil && live.Kept != nil:
		// A roll back whose previous build was never found to start.
		return true, undoRollBack(backendPath, backupPath, live)
	case replaced != nil && replaced.Kept != nil:
		// The build in place works; only the move of the replaced one is left.
		return true, moveToPrevious(backendPath, backupPath)
	}
	return false, nil
}

// ForgetPreviousBackend removes the previous build kept of a backend.
func ForgetPreviousBackend(ctx context.Context, systemState *system.SystemState, name string) error {
	return withBackendDirectory(ctx, systemState, name, func(backendPath string) error {
		return os.RemoveAll(previousBuildPath(backendPath))
	})
}

// ReleaseBackendHold lets the automatic updates move a held backend again.
func ReleaseBackendHold(ctx context.Context, systemState *system.SystemState, name string) error {
	return withBackendDirectory(ctx, systemState, name, func(backendPath string) error {
		md, err := readBackendMetadata(backendPath)
		if err != nil || md == nil || !md.Held {
			return err
		}
		md.Held = false
		return writeBackendMetadata(backendPath, md)
	})
}

func withBackendDirectory(ctx context.Context, systemState *system.SystemState, name string, work func(backendPath string) error) error {
	backendPath, err := backendDirectory(systemState, name)
	if err != nil {
		return err
	}
	release, err := backendOperations.acquire(ctx, backendPath, false)
	if err != nil {
		return err
	}
	defer release()
	return work(backendPath)
}

// removeBackendDirectory removes a backend and the previous build kept of it.
func removeBackendDirectory(path string) error {
	return errors.Join(os.RemoveAll(path), os.RemoveAll(previousBuildPath(path)))
}

// PreviousVersion is the previous version kept of a backend or a model, on
// one node or on this server, as the API lists it.
type PreviousVersion struct {
	Name string `json:"name"`
	// Current is the version that runs, Version the kept one: a version, or a
	// digest when there is no version. Empty when it is not known.
	Current string `json:"current,omitempty"`
	Version string `json:"version,omitempty"`
	// ReplacedAt is when the kept version was replaced, and ChangeID the
	// change that did it.
	ReplacedAt time.Time `json:"replaced_at"`
	ChangeID   string    `json:"change_id,omitempty"`
	// Newer is true when the kept version is the newer one of the two: a roll
	// back replaced it.
	Newer bool `json:"newer,omitempty"`
	// Size is what the kept version uses on the disk, in bytes.
	Size int64 `json:"size"`
	// Held is true when the automatic updates leave the running version alone.
	Held bool `json:"held,omitempty"`
}

// Summary is the previous build as the API lists it.
func (p PreviousBackend) Summary() PreviousVersion {
	return PreviousVersion{
		Name: p.Backend, Current: p.Current.version(), Version: p.Previous.version(),
		ReplacedAt: p.Previous.Kept.ReplacedAt, ChangeID: p.Previous.Kept.ChangeID, Newer: p.Previous.Kept.Newer,
		Size: p.Previous.Kept.Size, Held: p.Current.Held,
	}
}

func (m *BackendMetadata) version() string {
	if m == nil {
		return ""
	}
	return cmp.Or(m.Version, m.Digest)
}

// HeldBackends returns the names under which the held backends of a listing
// are known: a hold is on the build, which an alias or a meta backend can
// name too.
func HeldBackends(backends SystemBackends) []string {
	held := map[string]bool{}
	for name, b := range backends {
		if b.Metadata != nil && b.Metadata.Held || slices.ContainsFunc(b.Nodes, func(n NodeBackendRef) bool { return n.Held }) {
			held[name] = true
		}
	}
	for name, b := range backends {
		if b.Metadata != nil && held[b.Metadata.MetaBackendFor] {
			held[name] = true
		}
	}
	names := make([]string, 0, len(held))
	for name := range held {
		names = append(names, name)
	}
	slices.SortFunc(names, strings.Compare)
	return names
}
