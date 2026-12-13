package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// ErrFullSync means SyncLower cannot bring a tree up to date from what
// changed, and the caller must build the whole view again. It is the answer
// for a store that cannot tell what changed, for a long list of changes, and
// for a change that touches too many paths. It says nothing is wrong.
var ErrFullSync = errors.New("sandbox: the changes cannot be applied one by one, the whole view is needed")

// Limits of SyncLower. Past them a full copy is the better way: the list of
// paths is itself work, and the host answers at most one page of change sets.
const (
	SyncMaxChangeSets = 1000
	SyncMaxPaths      = 2000
)

// SyncResult is what SyncLower did. Rev is the revision the tree is current
// to: the newest change set it applied, or the old base when nothing in the
// view changed. Paths is the number of paths it replaced and Files the number
// of files and links it put in place.
type SyncResult struct {
	Rev   int64
	Paths int
	Files int
	// Applied are the paths it replaced or removed, relative to lower, with
	// slashes and none under another. A holder of a second copy of the tree
	// (see CopyPaths) replaces the same paths.
	Applied []string
}

// Syncer is implemented by a store wrapper that wants to know when a tree it
// handed out was brought up to date to a revision, as it knows after a
// Materialize. SyncLower calls it after a successful sync.
type Syncer interface{ Synced(rev int64) }

// ErrSyncBudget means a sync of the changed paths ran out of the time its
// caller gave it (see WithSyncBudget) while the caller's own context was still
// alive. It is a deadline error: errors.Is(err, context.DeadlineExceeded)
// holds. A backend does not read the whole view then, which is slower still.
var ErrSyncBudget = fmt.Errorf("the sync of the changed paths ran out of its time: %w", context.DeadlineExceeded)

type syncBudgetKey struct{}

// WithSyncBudget returns ctx with a time limit for the sync of the changed
// paths alone. A refresh may have a larger limit overall, for the case that
// the whole view must be read; a backend bounds the sync by this one.
func WithSyncBudget(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, syncBudgetKey{}, d)
}

// SyncLowerBudget is SyncLower under the budget of WithSyncBudget, if ctx has
// one. When the budget is spent and ctx is not, it returns ErrSyncBudget.
func SyncLowerBudget(ctx context.Context, st workspace.Store, v workspace.View, base int64, lower, scratch string) (res SyncResult, err error) {
	err = UnderSyncBudget(ctx, func(ctx context.Context) error {
		res, err = SyncLower(ctx, st, v, base, lower, scratch)
		return err
	})
	if err != nil {
		return SyncResult{}, err
	}
	return res, nil
}

// UnderSyncBudget runs fn under the budget of WithSyncBudget, if ctx has one.
// A backend that brings a tree up to date in another way than SyncLower uses
// it. When the budget is spent and ctx is not, the error is ErrSyncBudget.
func UnderSyncBudget(ctx context.Context, fn func(context.Context) error) error {
	d, ok := ctx.Value(syncBudgetKey{}).(time.Duration)
	if !ok || d <= 0 {
		return fn(ctx)
	}
	sctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	err := fn(sctx)
	if err != nil && sctx.Err() != nil && ctx.Err() == nil {
		return errors.Join(ErrSyncBudget, err)
	}
	return err
}

// SyncLower brings the tree at lower, which Materialize built at revision
// base, up to date with the view v. It asks the store what changed after base
// and replaces only those paths with their current content, so the cost
// follows the change and not the size of the view. The tree must not be in
// use: a sandbox stops its guest first. Files that did not change are left as
// they are.
//
// scratch names a folder beside which SyncLower makes a folder of its own for
// the call (scratch-<random>) and removes it at the end; it must be on the
// same file system as lower. A cancel or a timeout ends the read of the new
// content, before lower changes: lower is as it was. Once the read is done
// the moves into place finish without looking at ctx. Only a failure of the
// file system in that last part (no room, no right) leaves lower partly
// updated; base is still right for it, and SyncLower again from base brings
// it to the end. A caller that cannot wait for that builds the whole view in
// a new folder. ErrFullSync means the changes cannot be applied one by one.
func SyncLower(ctx context.Context, st workspace.Store, v workspace.View, base int64, lower, scratch string) (SyncResult, error) {
	return SyncLowerLimit(ctx, st, v, base, lower, scratch, SyncMaxChangeSets, SyncMaxPaths)
}

// SyncLowerLimit is SyncLower with the limits given.
func SyncLowerLimit(ctx context.Context, st workspace.Store, v workspace.View, base int64, lower, scratch string, maxSets, maxPaths int) (res SyncResult, err error) {
	ds, ok := st.(workspace.DeltaStore)
	if !ok {
		return SyncResult{}, fmt.Errorf("%w: the store does not list changes by path", ErrFullSync)
	}
	d, err := ds.ViewDelta(ctx, v, base, maxSets)
	if err != nil {
		return SyncResult{}, fmt.Errorf("%w: %v", ErrFullSync, err)
	}
	if d.Truncated {
		return SyncResult{}, fmt.Errorf("%w: %d or more change sets", ErrFullSync, maxSets)
	}
	paths := d.Paths()
	// The paths may come from a remote host: none may leave the tree.
	if err := workspace.CheckViewPaths(paths); err != nil {
		return SyncResult{}, fmt.Errorf("the changed paths are not valid: %w", err)
	}
	if len(paths) == 0 {
		return SyncResult{Rev: base}, nil
	}
	defer func() {
		if sy, ok := st.(Syncer); ok && err == nil {
			sy.Synced(res.Rev)
		}
	}()
	if len(paths) > maxPaths {
		return SyncResult{}, fmt.Errorf("%w: %d paths changed", ErrFullSync, len(paths))
	}
	// A folder of its own for each call: a read that a cancel cut short may
	// still be writing (a remote host answers late), and it must not reach the
	// read of the next call, nor be removed by it.
	// #nosec G301 -- a folder beside the tree, for this call only
	if err := os.MkdirAll(filepath.Dir(scratch), 0o755); err != nil {
		return SyncResult{}, err
	}
	scratch, err = os.MkdirTemp(filepath.Dir(scratch), filepath.Base(scratch)+"-")
	if err != nil {
		return SyncResult{}, err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	if _, err := ds.MaterializePaths(ctx, v, scratch, paths); err != nil {
		return SyncResult{}, fmt.Errorf("reading the changed paths: %w", err)
	}
	res = SyncResult{Rev: d.Rev(), Paths: len(paths), Applied: paths}
	// From here on only local moves are left, bounded by the number of paths.
	// They do not look at ctx: a tree with half of the paths replaced would
	// not match the revision it is said to be at, nor a second copy that
	// follows it. A timeout or a cancel ends the read above, before anything
	// changed.
	//
	// Everything goes before anything is put back: on a file system that does
	// not tell case apart, removing "a.txt" after "A.txt" was moved in would
	// remove the file that was just put there.
	done := make(map[string]bool, len(paths))
	var roots []string
	for _, p := range paths { // sorted: a folder comes before what is under it
		if underApplied(done, p) {
			// Its folder is replaced as a whole, with this path in it.
			continue
		}
		done[p] = true
		roots = append(roots, p)
		if err := removeTree(filepath.Join(lower, filepath.FromSlash(p))); err != nil {
			return SyncResult{}, err
		}
	}
	built := newNames(scratch)
	for _, p := range roots {
		rel := filepath.FromSlash(p)
		dst, src := filepath.Join(lower, rel), filepath.Join(scratch, rel)
		there, err := built.has(rel)
		if err != nil {
			return SyncResult{}, err
		}
		if !there {
			continue // deleted: nothing to put back
		}
		fresh, err := os.Lstat(src)
		if err != nil {
			return SyncResult{}, err
		}
		if fresh.IsDir() {
			err = filepath.WalkDir(src, func(_ string, e fs.DirEntry, err error) error {
				if err == nil && !e.IsDir() {
					res.Files++
				}
				return err
			})
			if err != nil {
				return SyncResult{}, err
			}
		} else {
			res.Files++
		}
		// #nosec G301 -- the tree is read by the sandbox process
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return SyncResult{}, err
		}
		if err := os.Rename(src, dst); err != nil {
			return SyncResult{}, err
		}
	}
	return res, nil
}

// underApplied reports whether a folder above p is in done.
func underApplied(done map[string]bool, p string) bool {
	for q := p; ; {
		i := strings.LastIndex(q, "/")
		if i < 0 {
			return false
		}
		q = q[:i]
		if done[q] {
			return true
		}
	}
}

// CopyPaths makes the paths of the folder to equal those of the folder from:
// each path is removed from to, then copied from from when it exists there.
// A backend that keeps a writable copy of the tree uses it to follow SyncLower.
//
// A path must be "." (the whole tree) or a clean relative path. A link in a
// folder above a path of to stops the copy with an error: to is writable by
// the sandbox's code, and a copy must not follow its links out of the tree.
func CopyPaths(from, to string, paths []string) error {
	// Everything goes before anything is copied: see SyncLower.
	for _, p := range paths {
		if p != "." {
			if err := workspace.CheckViewPaths([]string{p}); err != nil {
				return fmt.Errorf("the path %q is not valid: %w", p, err)
			}
		}
		rel := filepath.FromSlash(p)
		if err := noLinkAbove(to, rel); err != nil {
			return err
		}
		if err := removeTree(filepath.Join(to, rel)); err != nil {
			return err
		}
	}
	source := newNames(from)
	for _, p := range paths {
		rel := filepath.FromSlash(p)
		dst, src := filepath.Join(to, rel), filepath.Join(from, rel)
		there, err := source.has(rel)
		if err != nil {
			return err
		}
		if !there {
			continue
		}
		// Again: what was copied meanwhile may have put a link there.
		if err := noLinkAbove(to, rel); err != nil {
			return err
		}
		// #nosec G301 -- the work copy is the user's folder
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		err = filepath.WalkDir(src, func(q string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			r, _ := filepath.Rel(src, q)
			out := filepath.Join(dst, r)
			if e.IsDir() {
				return os.MkdirAll(out, 0o755) // #nosec G301 -- the work copy is the user's folder
			}
			b, err := os.ReadFile(q) // #nosec G122 G304 -- the walk reads the tree that the backend itself built
			if err != nil {
				return err
			}
			return os.WriteFile(out, b, 0o644) // #nosec G306 G703 -- the work copy is the user's folder
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// names tells which paths exist below a folder under exactly that name. Lstat
// would also answer for a name that differs only in case, on the default file
// system of macOS.
type names struct {
	root string
	dirs map[string]map[string]bool // folder -> its names; read once
}

func newNames(root string) names { return names{root: root, dirs: map[string]map[string]bool{}} }

// has reports whether rel is below the root; "." is the root.
func (n names) has(rel string) (bool, error) {
	if rel == "." {
		_, err := os.Lstat(n.root)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return err == nil, err
	}
	dir := n.root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		list, read := n.dirs[dir]
		if !read {
			entries, err := os.ReadDir(dir)
			// A file on the way means the path is not there.
			if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
				return false, err
			}
			list = make(map[string]bool, len(entries))
			for _, e := range entries {
				list[e.Name()] = true
			}
			n.dirs[dir] = list
		}
		if !list[part] {
			return false, nil
		}
		dir = filepath.Join(dir, part)
	}
	return true, nil
}

// noLinkAbove fails when a folder between root and rel (rel itself excluded)
// is a link: a write below it would land outside root.
func noLinkAbove(root, rel string) error {
	cur := root
	dir := filepath.Dir(rel)
	if dir == "." {
		return nil
	}
	for _, part := range strings.Split(dir, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil // MkdirAll makes the rest
		}
		if err != nil {
			return err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("sandbox: %q is a link, not copying below it", cur)
		}
	}
	return nil
}

// removeTree removes p and what is below it. A tree that Materialize built has
// read-only files in folders the owner can write, so a plain removal works;
// a folder that lost its write bit gets it back once and the removal is
// tried again.
func removeTree(p string) error {
	err := os.RemoveAll(p)
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		return err
	}
	_ = filepath.WalkDir(p, func(q string, e fs.DirEntry, err error) error {
		if err == nil && e.IsDir() {
			_ = os.Chmod(q, 0o755) // #nosec G302 -- a folder of the sandbox's own tree
		}
		return nil
	})
	return os.RemoveAll(p)
}
