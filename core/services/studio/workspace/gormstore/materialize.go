package gormstore

import (
	. "github.com/mudler/LocalAI/core/services/studio/workspace"

	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
)

func (s *Workspace) currentRev(ctx context.Context, q querier) (int64, error) {
	var rev int64
	err := q.QueryRowContext(ctx, `SELECT CAST(value AS BIGINT) FROM studio_ws_meta WHERE key = 'rev'`).Scan(&rev)
	return rev, err
}

// PurgedRev is the revision of the last purge that may have removed something
// that was in a mount of v, or 0.
func (s *Workspace) PurgedRev(ctx context.Context, v View) (int64, error) {
	last, err := s.metaRev(ctx, "purged_rev")
	if err != nil || last == 0 {
		return 0, err
	}
	ids := make([]int64, 0, len(v.Mounts))
	for _, m := range v.Mounts {
		if m.NodeID != 0 {
			ids = append(ids, m.NodeID)
		}
	}
	if len(ids) == 0 || len(ids) != len(v.Mounts) {
		return last, nil // no telling what such a view held
	}
	// The purges that could not be placed count for every view.
	rev, err := s.metaRev(ctx, "purged_all_rev")
	if err != nil {
		return 0, err
	}
	err = chunks(ids, func(part []int64) error {
		var n int64
		err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(rev), 0) FROM studio_ws_purged WHERE node_id IN (`+inList(len(part))+`)`, idArgs(part)...).Scan(&n)
		rev = max(rev, n)
		return err
	})
	return rev, err
}

// metaRev reads a revision kept under key, 0 when there is none.
func (s *Workspace) metaRev(ctx context.Context, key string) (int64, error) {
	var rev int64
	err := s.db.QueryRowContext(ctx, `SELECT CAST(value AS BIGINT) FROM studio_ws_meta WHERE key = ?`, key).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return rev, err
}

// history is the History of a view.
func (s *Workspace) history(ctx context.Context, v View) (string, error) {
	id, err := s.metaValue(ctx, "store_id")
	if err != nil {
		return "", err
	}
	purged, err := s.PurgedRev(ctx, v)
	if err != nil {
		return "", err
	}
	return id + "/" + strconv.FormatInt(purged, 10), nil
}

// MaterializeRoot builds the view in dir: one folder per mount, named by its At,
// with folders as real folders and files with the bytes of their blobs. dir
// must be empty. It returns the revision it used.
func (s *Workspace) MaterializeRoot(ctx context.Context, v View, dir *os.Root) (int64, error) {
	return s.materializeRoot(ctx, v, dir, nil)
}

// materializeRoot is MaterializeRoot for the items keep accepts; a nil keep
// accepts all of them.
func (s *Workspace) materializeRoot(ctx context.Context, v View, dir *os.Root, keep func(string) bool) (int64, error) {
	pts, err := CheckMountPoints(v)
	if err != nil {
		return 0, err
	}
	if err := CheckEmptyRoot(dir); err != nil {
		return 0, err
	}
	// One transaction reads the whole tree, so the revision is consistent. The
	// files are linked after it ends: linking can copy from an object store, and
	// a transaction held for that long would make writers wait.
	type item struct {
		path, blob string
		dir        bool
	}
	var items []item
	// The gate is asked before the transaction (see gate.go), and only when a
	// mount's folder holds the gated folder or lies inside it.
	var gid int64
	var shown map[string]bool
	gated := false
	if s.gated(v.Actor) {
		g, err := s.gateID(ctx, s.db)
		if err != nil {
			return 0, err
		}
		for _, m := range v.Mounts {
			if m.Mode < ModeRead {
				continue
			}
			rel, err := s.relatesToGate(ctx, g, m.NodeID)
			if err != nil {
				return 0, err
			}
			if rel {
				if gid, shown, gated, err = s.shownChildren(ctx, v.Actor); err != nil {
					return 0, err
				}
				ctx = withGateAnswers(ctx, v.Actor.Principal, shown)
				break
			}
		}
	}
	base, err := func() (int64, error) {
		tx, err := s.db.BeginTx(ctx)
		if err != nil {
			return 0, err
		}
		defer func() { _ = tx.Rollback() }()
		base, err := s.currentRev(ctx, tx)
		if err != nil {
			return 0, err
		}
		for i, m := range v.Mounts {
			if m.Mode < ModeRead {
				continue
			}
			top, err := getNode(ctx, tx, m.NodeID)
			if err != nil {
				return 0, err
			}
			if top.deleted || top.kind != KindDir {
				return 0, ErrNotFound
			}
			if mode, err := s.access(ctx, tx, v.Actor, top.id); err != nil {
				return 0, err
			} else if mode < ModeRead {
				return 0, ErrNotFound
			}
			rows, err := subtree(ctx, tx, top.id, false)
			if err != nil {
				return 0, err
			}
			mp := filepath.FromSlash(pts[i])
			if !filepath.IsLocal(mp) {
				return 0, ErrInvalid
			}
			hostPath := map[int64]string{top.id: mp}
			items = append(items, item{path: mp, dir: true})
			for _, n := range rows {
				if n.id == top.id {
					continue
				}
				parent, ok := hostPath[n.parent]
				if !ok || (gated && n.parent == gid && !shown[n.name]) {
					continue // a child the gate hides, or below one
				}
				hp := filepath.Join(parent, n.name)
				hostPath[n.id] = hp
				items = append(items, item{path: hp, blob: n.blob, dir: n.kind == KindDir})
			}
		}
		return base, nil
	}()
	if err != nil {
		return 0, err
	}
	// Folders first, in tree order, then the files, several at a time.
	var files []FileLink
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
		files = append(files, FileLink{Blob: it.blob, Path: it.path})
	}
	if err := LinkFiles(ctx, s.blobs.LinkTo, dir, files); err != nil {
		return 0, err
	}
	return base, nil
}

// Materialize builds the view in the folder dir, which is made when missing.
func (s *Workspace) Materialize(ctx context.Context, v View, dir string) (int64, error) {
	return MaterializeAt(ctx, s, v, dir)
}

// ViewDelta lists the change sets after since that touch v.
func (s *Workspace) ViewDelta(ctx context.Context, v View, since int64, limit int) (Delta, error) {
	return ViewDeltaOf(ctx, s, v, since, limit)
}

// MaterializePaths builds only the given paths of v in the folder dir, which
// is made when missing.
func (s *Workspace) MaterializePaths(ctx context.Context, v View, dir string, paths []string) (int64, error) {
	if err := CheckViewPaths(paths); err != nil {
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
	return s.materializeRoot(ctx, v, root, PathKeeper(paths))
}

// MaterializeRootPaths builds only the given paths of v in dir, through the
// open folder. dir must be empty.
func (s *Workspace) MaterializeRootPaths(ctx context.Context, v View, dir *os.Root, paths []string) (int64, error) {
	if err := CheckViewPaths(paths); err != nil {
		return 0, err
	}
	return s.materializeRoot(ctx, v, dir, PathKeeper(paths))
}
