package gormstore

import (
	. "github.com/mudler/LocalAI/core/services/studio/workspace"

	"context"
	"errors"
	"slices"
	"strings"
)

var _ FolderWalker = (*Workspace)(nil)

// walkBatch bounds the folders of one query of WalkFolders.
const walkBatch = 500

// walkDir is a folder that WalkFolders is to list.
type walkDir struct {
	id     int64
	segs   []string
	hidden bool // the gate hides it: it is listed, with no entries
}

// WalkFolders implements FolderWalker with one query for each level of the
// tree (each walkBatch folders of it), in place of the queries of one List for
// each folder.
//
// The access check is made once, on p: what reads a folder reads all of it, for
// grants and for the fence. The one exception is the gate, which is asked for
// each child of the gated folder here as in List and access.
func (s *Workspace) WalkFolders(ctx context.Context, a Actor, p string, limit int, enter func(dir string, level int) bool) (int, bool, error) {
	if limit <= 0 {
		return 0, true, nil
	}
	top, err := s.find(ctx, s.db, a, p, ModeRead)
	if errors.Is(err, ErrNotFound) {
		return 1, false, nil
	}
	if err != nil {
		return 1, false, err
	}
	if top.kind != KindDir {
		return 1, false, ErrInvalid
	}
	dir, err := pathOf(ctx, s.db, top.id)
	if err != nil {
		return 1, false, err
	}
	segs, err := splitPath(dir)
	if err != nil {
		return 1, false, err
	}
	var gid int64
	if s.gated(a) {
		if gid, err = s.gateID(ctx, s.db); err != nil {
			return 1, false, err
		}
	}
	listed := 0
	queue := []walkDir{{id: top.id, segs: segs}}
	for level := 1; len(queue) > 0; level++ {
		if listed >= limit {
			return listed, true, nil
		}
		now := queue[:min(len(queue), limit-listed)]
		listed += len(now)
		kids, err := s.childDirs(ctx, now)
		if err != nil {
			return listed, false, err
		}
		var next []walkDir
		for _, d := range now {
			gated := s.gated(a) && s.isGateFolder(d.segs)
			for _, k := range kids[d.id] {
				hidden := gated && !s.allowed(ctx, a, k.name)
				if hidden && d.id == gid {
					continue // List leaves it out
				}
				segs := append(slices.Clip(d.segs), k.name)
				if enter(joinPath(segs), level) {
					next = append(next, walkDir{id: k.id, segs: segs, hidden: hidden})
				}
			}
		}
		if len(now) < len(queue) {
			return listed, true, nil
		}
		queue = next
	}
	return listed, false, nil
}

// childDirs returns the live child folders of each folder, sorted by name as
// List sorts them.
func (s *Workspace) childDirs(ctx context.Context, dirs []walkDir) (map[int64][]nodeRow, error) {
	var ids []any
	for _, d := range dirs {
		if !d.hidden {
			ids = append(ids, d.id)
		}
	}
	out := map[int64][]nodeRow{}
	for part := range slices.Chunk(ids, walkBatch) {
		rows, err := scanNodes(s.db.QueryContext(ctx, `SELECT `+nodeCols+` FROM studio_ws_nodes
			WHERE parent_id IN (?`+strings.Repeat(", ?", len(part)-1)+`) AND deleted = 0 AND kind = 'dir'`, part...))
		if err != nil {
			return nil, err
		}
		for _, n := range rows {
			out[n.parent] = append(out[n.parent], n)
		}
	}
	for _, kids := range out {
		slices.SortFunc(kids, func(a, b nodeRow) int { return strings.Compare(a.name, b.name) })
	}
	return out, nil
}
