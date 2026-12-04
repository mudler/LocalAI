// SPDX-License-Identifier: MIT
package jsonstore

import (
	"context"
	"maps"
	"path"
	"slices"
	"strings"

	ws "github.com/mudler/LocalAI/core/services/studio/workspace"
)

// Keep only roots: a recursive delete journals every descendant, but the
// badge and page must not pay for them. If a parent is partially restored,
// its remaining deleted children become roots in their original revision.
func (d *data) updateTrash(rec record) {
	touched := map[int64]bool{}
	for _, r := range rec.Journal {
		if r.Op != ws.OpDelete && !r.Old.Deleted {
			continue
		}
		touched[r.Node] = true
		if r.Old.Deleted != r.New.Deleted {
			for child := range d.kids[r.Node] {
				if d.nodes[child].Deleted {
					touched[child] = true
				}
			}
		}
	}
	for id := range touched {
		d.refreshTrash(id)
	}
}

func (d *data) refreshTrash(id int64) {
	if i, ok := d.trashNode[id]; ok {
		d.indexTrash(i, false)
	}
	n := d.nodes[id]
	if n == nil || !n.Deleted {
		return
	}
	rows := d.byNode[id]
	if len(rows) == 0 {
		return
	}
	i := rows[len(rows)-1]
	r := d.journal[i]
	if r.Op != ws.OpDelete || d.sets[r.Rev].Kind == ws.ChangeUndo {
		return
	}
	if p := d.nodes[r.Old.Parent]; p != nil && p.Deleted && p.Rev == r.Rev {
		return
	}
	d.indexTrash(i, true)
}

func (d *data) indexTrash(i int, add bool) {
	r := d.journal[i]
	if add {
		d.trashNode[r.Node] = i
	} else {
		delete(d.trashNode, r.Node)
	}
	for scope := path.Dir(r.Old.Path); ; scope = path.Dir(scope) {
		sets := d.trash[scope]
		if add {
			if sets == nil {
				sets = map[int64]map[int64]int{}
				d.trash[scope] = sets
			}
			if sets[r.Rev] == nil {
				sets[r.Rev] = map[int64]int{}
			}
			sets[r.Rev][r.Node] = i
		} else {
			delete(sets[r.Rev], r.Node)
			if len(sets[r.Rev]) == 0 {
				delete(sets, r.Rev)
			}
			if len(sets) == 0 {
				delete(d.trash, scope)
			}
		}
		if scope == "/" {
			break
		}
	}
}

func (s *Store) trashRead(ctx context.Context, a ws.Actor, home string, before int64, limit int, list bool) (count int64, out []ws.ChangeSet, err error) {
	err = s.readLocked(ctx, func(d *data) error {
		h, err := s.find(d, a, home, ws.ModeRead)
		if err != nil {
			return err
		}
		home = d.pathOf(h.ID)
		sets := d.trash[home]
		visit := func(rev int64) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if before != 0 && rev >= before {
				return nil
			}
			rec := d.sets[rev]
			cs := ws.ChangeSet{Rev: rev, Actor: rec.Actor, ChatID: rec.ChatID, Kind: rec.Kind, Title: rec.Title, CreatedAt: msTime(rec.CreatedAt)}
			storedTitle := cs.Title
			cs.Title = ws.GenericTitle(cs)
			for _, i := range sets[rev] {
				r := d.journal[i]
				if !slices.Contains(d.ancestors(r.Old.Parent), h.ID) {
					continue
				}
				if ws.HasFence(a) && d.pathOf(r.Old.Parent) != path.Dir(r.Old.Path) {
					continue
				}
				if !list {
					count++
					return nil
				}
				if storedTitle == "Delete "+r.Old.Path {
					cs.Title = storedTitle
				}
				cs.Ops = append(cs.Ops, ws.Op{Kind: ws.OpDelete, NodeID: r.Node, OldPath: r.Old.Path, NewPath: r.Old.Path})
			}
			if len(cs.Ops) > 0 {
				slices.SortFunc(cs.Ops, func(x, y ws.Op) int { return strings.Compare(x.OldPath, y.OldPath) })
				out = append(out, cs)
			}
			return nil
		}
		if !list {
			for rev := range sets {
				if err := visit(rev); err != nil {
					return err
				}
			}
			return nil
		}
		revs := slices.Sorted(maps.Keys(sets))
		for _, rev := range slices.Backward(revs) {
			if err := visit(rev); err != nil {
				return err
			}
			if len(out) >= limit {
				break
			}
		}
		return nil
	})
	return
}
func (s *Store) TrashCount(ctx context.Context, a ws.Actor, home string) (int64, error) {
	n, _, err := s.trashRead(ctx, a, home, 0, 0, false)
	return n, err
}
func (s *Store) TrashEntries(ctx context.Context, a ws.Actor, home string, before int64, limit int) ([]ws.ChangeSet, error) {
	if limit <= 0 {
		limit = 50
	}
	_, out, err := s.trashRead(ctx, a, home, before, limit, true)
	return out, err
}
