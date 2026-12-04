// SPDX-License-Identifier: MIT
package jsonstore

import (
	"context"
	"maps"
	"slices"

	"github.com/benbjohnson/immutable"
	ws "github.com/mudler/LocalAI/core/services/studio/workspace"
)

// The live data is edited in place, including during transactions that roll
// back. Publish only committed values. A persistent map shares unchanged
// nodes between versions; ordinary writes never copy the workspace tree.
// A preview pins a version with one load, even while a writer is open.
type previewState struct {
	nodes  *immutable.Map[int64, previewNode]
	grants map[grantKey]ws.Mode // immutable after publication
}

type previewNode struct {
	node nodeRow
	// A delete in the last revision to touch this node is still selectable.
	// Undo and a second operation in the same revision follow Purge's rules.
	selectable bool
}

func (d *data) previewNode(n nodeRow) previewNode {
	p := previewNode{node: n}
	if n.Deleted {
		rows := d.byNode[n.ID]
		for _, i := range slices.Backward(rows) {
			r := d.journal[i]
			if r.Rev != n.Rev {
				break
			}
			if r.Op == ws.OpDelete {
				p.selectable = true
				break
			}
		}
	}
	return p
}

// Initial load, purge, and prune install a newly restored data set. Its
// journal positions (and even the set of nodes) may differ from before.
func (s *Store) rebuildPreview() {
	b := immutable.NewMapBuilder[int64, previewNode](nil)
	for id, n := range s.d.nodes {
		b.Set(id, s.d.previewNode(*n))
	}
	s.previewState.Store(&previewState{nodes: b.Map(), grants: maps.Clone(s.d.grants)})
}

func (s *Store) publishPreviewNodes(changed []nodeRow) {
	p := *s.previewState.Load()
	for _, n := range changed {
		p.nodes = p.nodes.Set(n.ID, s.d.previewNode(n))
	}
	s.previewState.Store(&p)
}

func (s *Store) publishPreviewGrants() {
	p := *s.previewState.Load()
	p.grants = maps.Clone(s.d.grants)
	s.previewState.Store(&p)
}

func (s *Store) preview(ctx context.Context, a ws.Actor, path string, revs []int64, all bool) (ws.PurgeResult, error) {
	p := s.previewState.Load()
	res := ws.PurgeResult{ByRev: map[int64]ws.PurgeCount{}}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if !all && len(revs) == 0 {
		return res, nil
	}
	// Build just the tree indexes needed by the shared permission and purge
	// checks, outside the store lock. Never copy or replay change history.
	d := newData()
	d.grants = p.grants
	wanted := map[int64]bool{}
	for _, r := range revs {
		wanted[r] = true
	}
	var roots []int64
	for it := p.nodes.Iterator(); !it.Done(); {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		_, entry, _ := it.Next()
		n := entry.node
		d.nodes[n.ID] = &n
		d.index(&n)
		if entry.selectable && wanted[n.Rev] {
			roots = append(roots, n.ID)
		}
	}
	if all {
		roots = allDeletedRoots(d, path)
	} else {
		scope, err := d.lookupPath(path)
		if err != nil {
			return res, nil
		}
		roots = slices.DeleteFunc(roots, func(id int64) bool { return !slices.Contains(d.ancestors(id), scope.ID) })
	}
	s.measurePurge(d, a, roots, &res)
	return res, ctx.Err()
}
