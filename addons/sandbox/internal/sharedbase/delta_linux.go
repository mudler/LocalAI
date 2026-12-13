// SPDX-License-Identifier: MIT

//go:build linux

package sharedbase

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// Delta is what BuildDelta wrote.
type Delta struct {
	Rev       int64 // the revision that base and delta together are at
	Paths     int   // changed paths since the base
	Files     int
	Whiteouts int
	Bytes     int64 // size of the files in the delta
}

// BuildDelta writes into the empty folder delta an overlay layer that, above
// the read-only tree base (built by Materialize at revision baseRev), shows
// the view v at its current revision. base is only read.
//
// A path that is gone becomes a whiteout (the character device 0/0, which an
// unprivileged process may make since Linux 5.8). A folder that changed is
// copied whole into the delta, and each entry of base below it that is gone
// gets a whiteout of its own, so that no opaque attribute, which only root may
// set, is needed. The delta is always computed from baseRev, so one delta per
// sandbox is enough: a refresh builds a new one and swaps it in.
//
// scratch names a folder beside which a temporary folder is made, on the file
// system of delta. sandbox.ErrFullSync means the changes cannot be listed one
// by one, and a new base is needed.
func BuildDelta(ctx context.Context, st workspace.Store, v workspace.View, baseRev int64, base, delta, scratch string) (Delta, error) {
	ds, ok := st.(workspace.DeltaStore)
	if !ok {
		return Delta{}, fmt.Errorf("%w: the store does not list changes by path", sandbox.ErrFullSync)
	}
	d, err := ds.ViewDelta(ctx, v, baseRev, sandbox.SyncMaxChangeSets)
	if err != nil {
		return Delta{}, fmt.Errorf("%w: %w", sandbox.ErrFullSync, err)
	}
	if d.Truncated {
		return Delta{}, fmt.Errorf("%w: too many change sets", sandbox.ErrFullSync)
	}
	paths := d.Paths()
	// The paths may come from a remote host: none may leave the tree.
	if err := workspace.CheckViewPaths(paths); err != nil {
		return Delta{}, fmt.Errorf("the changed paths are not valid: %w", err)
	}
	res := Delta{Rev: baseRev, Paths: len(paths)}
	if len(paths) == 0 {
		return res, nil
	}
	if len(paths) > sandbox.SyncMaxPaths {
		return Delta{}, fmt.Errorf("%w: %d paths changed", sandbox.ErrFullSync, len(paths))
	}
	res.Rev = d.Rev()
	scratch, err = os.MkdirTemp(filepath.Dir(scratch), filepath.Base(scratch)+"-")
	if err != nil {
		return Delta{}, err
	}
	defer func() { _ = removeTree(scratch) }()
	if _, err := ds.MaterializePaths(ctx, v, scratch, paths); err != nil {
		return Delta{}, fmt.Errorf("reading the changed paths: %w", err)
	}
	for _, p := range paths { // none lies under another
		if err := ctx.Err(); err != nil {
			return Delta{}, err
		}
		rel := filepath.FromSlash(p)
		src, dst := filepath.Join(scratch, rel), filepath.Join(delta, rel)
		old, err := lstatIn(base, rel)
		if err != nil {
			return Delta{}, err
		}
		fresh, err := os.Lstat(src)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			if old == nil {
				continue // the base never had it
			}
			if err := mkParents(base, delta, rel); err != nil {
				return Delta{}, err
			}
			if err := whiteout(dst); err != nil {
				return Delta{}, err
			}
			res.Whiteouts++
			continue
		}
		if err != nil {
			return Delta{}, err
		}
		if err := mkParents(base, delta, rel); err != nil {
			return Delta{}, err
		}
		if err := os.Rename(src, dst); err != nil {
			return Delta{}, err
		}
		// A folder in both layers is merged by the overlay: hide what of the
		// base folder is gone now. Anything else hides what is below it.
		if fresh.IsDir() && old != nil && old.IsDir() {
			n, err := hideGone(filepath.Join(base, rel), dst)
			if err != nil {
				return Delta{}, err
			}
			res.Whiteouts += n
		}
		err = filepath.WalkDir(dst, func(_ string, e fs.DirEntry, err error) error {
			if err != nil || !e.Type().IsRegular() {
				return err
			}
			fi, err := e.Info()
			if err != nil {
				return err
			}
			res.Files++
			res.Bytes += fi.Size()
			return nil
		})
		if err != nil {
			return Delta{}, err
		}
	}
	return res, nil
}

// lstatIn is Lstat of root/rel, and nil when rel is not there. A link or a file
// on the way means it is not there: nothing outside root is looked at.
func lstatIn(root, rel string) (fs.FileInfo, error) {
	cur := root
	parts := strings.Split(rel, string(filepath.Separator))
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if i == len(parts)-1 {
			return fi, nil
		}
		if !fi.IsDir() {
			return nil, nil
		}
	}
	return nil, nil
}

// mkParents makes the folders above rel in delta. A folder of the delta gives
// its mode to the merged folder, so it takes the mode of the one in base.
func mkParents(base, delta, rel string) error {
	dir := filepath.Dir(rel)
	if dir == "." {
		return nil
	}
	cur := ""
	for _, part := range strings.Split(dir, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		p := filepath.Join(delta, cur)
		if err := os.Mkdir(p, 0o755); errors.Is(err, fs.ErrExist) { // #nosec G301 -- read by the sandbox
			continue
		} else if err != nil {
			return err
		}
		mode := fs.FileMode(0o755)
		old, err := lstatIn(base, cur)
		if err != nil {
			return err
		}
		if old != nil && old.IsDir() {
			mode = old.Mode().Perm()
		}
		// The owner keeps the write bit, to fill the folder and remove it.
		if err := os.Chmod(p, mode|0o200); err != nil {
			return err
		}
	}
	return nil
}

// hideGone puts a whiteout in the delta folder dst for every entry of the base
// folder old that dst lacks, and recurses into folders that both have.
func hideGone(old, dst string) (int, error) {
	list, err := os.ReadDir(old)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range list {
		o, d := filepath.Join(old, e.Name()), filepath.Join(dst, e.Name())
		fi, err := os.Lstat(d)
		if errors.Is(err, fs.ErrNotExist) {
			if err := whiteout(d); err != nil {
				return n, err
			}
			n++
			continue
		}
		if err != nil {
			return n, err
		}
		if e.IsDir() && fi.IsDir() {
			m, err := hideGone(o, d)
			n += m
			if err != nil {
				return n, err
			}
		}
	}
	return n, nil
}

// whiteout makes the overlay whiteout p: the character device 0/0. A data
// directory that is itself on overlayfs, as in a container with no volume for
// it, refuses this, and the sandbox then copies its files.
func whiteout(p string) error {
	if err := syscall.Mknod(p, syscall.S_IFCHR, 0); err != nil {
		return fmt.Errorf("sharedbase: making a whiteout (needs Linux 5.8, and a data directory that is not on overlayfs): %w", err)
	}
	return nil
}
