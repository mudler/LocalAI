// SPDX-License-Identifier: MIT

package sharedbase

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// Clone makes dst, which must not exist, hold the current files of the view v:
// a clone of a base, brought up to date in place. When the changes since the
// newest base are large, it takes a newer base first. dst is the caller's own:
// no reference to a base stays. holder names the folder of the sandbox that
// dst is made for, and scratch a folder beside which the changes are read.
func (c *Cache) Clone(ctx context.Context, st workspace.Store, v workspace.View, holder, dst, scratch string) (sandbox.SyncResult, error) {
	base, err := c.Acquire(ctx, st, v, holder, -1)
	if err != nil {
		return sandbox.SyncResult{}, err
	}
	res, bytes, err := c.cloneFrom(ctx, st, v, base, dst, scratch)
	// A base that is too far behind: take a newer one, for this sandbox and
	// for the ones after it.
	if errors.Is(err, sandbox.ErrFullSync) || (err == nil && TooLarge(res.Paths, bytes, base.Bytes)) {
		// Released first, so that it does not count against the bound.
		c.Release(base.Dir, holder)
		if err := removeTree(dst); err != nil {
			return sandbox.SyncResult{}, err
		}
		next, aerr := c.Acquire(ctx, st, v, holder, base.Rev)
		if aerr != nil {
			return sandbox.SyncResult{}, aerr
		}
		base = next
		res, _, err = c.cloneFrom(ctx, st, v, base, dst, scratch)
	}
	c.Release(base.Dir, holder)
	if err != nil {
		return sandbox.SyncResult{}, errors.Join(err, removeTree(dst))
	}
	if sy, ok := st.(sandbox.Syncer); ok {
		sy.Synced(res.Rev)
	}
	return res, nil
}

// cloneFrom clones base to dst and applies what changed since. bytes is the
// size of the files it had to read for that.
func (c *Cache) cloneFrom(ctx context.Context, st workspace.Store, v workspace.View, base Base, dst, scratch string) (sandbox.SyncResult, int64, error) {
	if err := c.o.Clone(base.Tree, dst); err != nil {
		return sandbox.SyncResult{}, 0, fmt.Errorf("sharedbase: cloning a base: %w", errors.Join(err, removeTree(dst)))
	}
	ds, ok := st.(workspace.DeltaStore)
	if !ok {
		return sandbox.SyncResult{}, 0, fmt.Errorf("%w: the store does not list changes by path", ErrNotShareable)
	}
	m := &meter{DeltaStore: ds}
	res, err := sandbox.SyncLower(ctx, m, v, base.Rev, dst, scratch)
	return res, m.bytes, err
}

// meter counts the bytes of the files that are read path by path.
type meter struct {
	workspace.DeltaStore
	bytes int64
}

func (m *meter) MaterializePaths(ctx context.Context, v workspace.View, dir string, paths []string) (int64, error) {
	rev, err := m.DeltaStore.MaterializePaths(ctx, v, dir, paths)
	_ = filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			if fi, err := e.Info(); err == nil {
				m.bytes += fi.Size()
			}
		}
		return nil
	})
	return rev, err
}
