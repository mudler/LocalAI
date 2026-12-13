package jsonstore

import (
	"context"
	"os"
	"path/filepath"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// MaterializeRoot builds the view in dir: one folder per mount, named by its At,
// with folders as real folders and files with the bytes of their blobs. dir
// must be empty. It returns the revision it used.
func (s *Store) MaterializeRoot(ctx context.Context, v workspace.View, dir *os.Root) (int64, error) {
	return s.materializeRoot(ctx, v, dir, nil)
}

// materializeRoot is MaterializeRoot for the items keep accepts; a nil keep
// accepts all of them.
func (s *Store) materializeRoot(ctx context.Context, v workspace.View, dir *os.Root, keep func(string) bool) (int64, error) {
	pts, err := workspace.CheckMountPoints(v)
	if err != nil {
		return 0, err
	}
	if err := workspace.CheckEmptyRoot(dir); err != nil {
		return 0, err
	}
	// One read lock covers the whole tree, so the revision is consistent. The
	// files are linked after it ends: linking can copy from an object store,
	// and a lock held for that long would make writers wait.
	type item struct {
		path, blob string
		dir        bool
	}
	var items []item
	var base int64
	err = s.readLocked(ctx, func(d *data) error {
		base = d.rev
		for i, m := range v.Mounts {
			if m.Mode < workspace.ModeRead {
				continue
			}
			top, err := d.get(m.NodeID)
			if err != nil {
				return err
			}
			if top.Deleted || top.Kind != workspace.KindDir || s.access(d, v.Actor, top.ID) < workspace.ModeRead {
				return workspace.ErrNotFound
			}
			mp := filepath.FromSlash(pts[i])
			if !filepath.IsLocal(mp) {
				return workspace.ErrInvalid
			}
			hostPath := map[int64]string{top.ID: mp}
			items = append(items, item{path: mp, dir: true})
			for _, n := range d.subtree(top.ID, false) {
				if n.ID == top.ID {
					continue
				}
				hp := filepath.Join(hostPath[n.Parent], n.Name)
				hostPath[n.ID] = hp
				items = append(items, item{path: hp, blob: n.Blob, dir: n.Kind == workspace.KindDir})
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	// Folders first, in tree order, then the files, several at a time.
	var files []workspace.FileLink
	for _, it := range items {
		if keep != nil && !keep(it.path) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if it.dir {
			if err := dir.MkdirAll(it.path, 0o755); err != nil { // #nosec G301 -- the materialized tree is read by the sandbox process
				return 0, err
			}
			continue
		}
		files = append(files, workspace.FileLink{Blob: it.blob, Path: it.path})
	}
	if err := workspace.LinkFiles(ctx, s.blobs.LinkTo, dir, files); err != nil {
		return 0, err
	}
	return base, nil
}

// Materialize builds the view in the folder dir, which is made when missing.
func (s *Store) Materialize(ctx context.Context, v workspace.View, dir string) (int64, error) {
	return workspace.MaterializeAt(ctx, s, v, dir)
}

// ViewDelta lists the change sets after since that touch v.
func (s *Store) ViewDelta(ctx context.Context, v workspace.View, since int64, limit int) (workspace.Delta, error) {
	return workspace.ViewDeltaOf(ctx, s, v, since, limit)
}

// PurgedRev is the revision of the last purge that may have removed something
// that was in a mount of v, or 0.
func (s *Store) PurgedRev(ctx context.Context, v workspace.View) (rev int64, err error) {
	err = s.readLocked(ctx, func(d *data) error {
		rev = d.purgedRev(v)
		return nil
	})
	return rev, err
}

func (d *data) purgedRev(v workspace.View) int64 {
	if len(v.Mounts) == 0 {
		return d.purged // no telling what such a view held
	}
	rev := d.purgedAll
	for _, m := range v.Mounts {
		if m.NodeID == 0 {
			return d.purged
		}
		rev = max(rev, d.purgedAt[m.NodeID])
	}
	return rev
}

// MaterializePaths builds only the given paths of v in the folder dir, which
// is made when missing.
func (s *Store) MaterializePaths(ctx context.Context, v workspace.View, dir string, paths []string) (int64, error) {
	if err := workspace.CheckViewPaths(paths); err != nil {
		return 0, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil { // #nosec G301 -- the materialized tree is read by the sandbox process
		return 0, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, err
	}
	defer func() { _ = root.Close() }()
	return s.materializeRoot(ctx, v, root, workspace.PathKeeper(paths))
}

// MaterializeRootPaths builds only the given paths of v in dir, through the
// open folder. dir must be empty.
func (s *Store) MaterializeRootPaths(ctx context.Context, v workspace.View, dir *os.Root, paths []string) (int64, error) {
	if err := workspace.CheckViewPaths(paths); err != nil {
		return 0, err
	}
	return s.materializeRoot(ctx, v, dir, workspace.PathKeeper(paths))
}
