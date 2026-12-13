package jsonstore

import (
	"context"
	"maps"
	"slices"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
)

// Purge erases the nodes that the change sets revs deleted. See workspace.Purger.
func (s *Store) Purge(ctx context.Context, a workspace.Actor, p string, revs []int64, dryRun bool) (workspace.PurgeResult, error) {
	if dryRun {
		return s.preview(ctx, a, p, revs, false)
	}
	return s.purge(ctx, a, func(d *data) []int64 {
		scope, err := d.lookupPath(p)
		if err != nil {
			return nil
		}
		var roots []int64
		for _, rev := range revs {
			for _, ji := range d.byRev[rev] {
				r := d.journal[ji]
				if r.Op != workspace.OpDelete {
					continue
				}
				// A later change set that touched the node makes this
				// deletion no longer the last word on it.
				if last := d.byNode[r.Node]; d.journal[last[len(last)-1]].Rev != rev {
					continue
				}
				if !slices.Contains(d.ancestors(r.Node), scope.ID) {
					continue
				}
				roots = append(roots, r.Node)
			}
		}
		return roots
	})
}

// PurgeAll erases every deleted node at or under p. See workspace.Purger.
func (s *Store) PurgeAll(ctx context.Context, a workspace.Actor, p string, dryRun bool) (workspace.PurgeResult, error) {
	if dryRun {
		return s.preview(ctx, a, p, nil, true)
	}
	return s.purge(ctx, a, func(d *data) []int64 { return allDeletedRoots(d, p) })
}

func allDeletedRoots(d *data, p string) []int64 {
	n, err := d.lookupPath(p)
	if err != nil {
		return nil
	}
	var roots []int64
	var walk func(id int64)
	walk = func(id int64) {
		for kid := range d.kids[id] {
			if d.nodes[kid].Deleted {
				roots = append(roots, kid)
				continue
			}
			walk(kid)
		}
	}
	walk(n.ID)
	return roots
}

func (s *Store) purge(ctx context.Context, a workspace.Actor, pick func(d *data) []int64) (workspace.PurgeResult, error) {
	res, freed, err := s.purgeLocked(ctx, a, pick)
	if err != nil || len(freed) == 0 {
		return res, err
	}
	// Outside the lock: the check of the blobs takes the read lock.
	blob.Sweep{Store: s.blobs, Grace: blob.Grace(s.blobGrace), InUse: s.blobsInUse, Life: s.life}.
		RemoveLater(context.Background(), freed)
	return res, nil
}

// purgeLocked removes the nodes under the write lock and returns the blobs
// that nothing refers to any more.
func (s *Store) purgeLocked(ctx context.Context, a workspace.Actor, pick func(d *data) []int64) (workspace.PurgeResult, []string, error) {
	res := workspace.PurgeResult{ByRev: map[int64]workspace.PurgeCount{}}
	if err := ctx.Err(); err != nil {
		return res, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.d

	gone := s.measurePurge(d, a, pick(d), &res)
	if len(gone) == 0 {
		return res, nil, nil
	}

	// Asked before the rows go: they say where the purged nodes have been.
	scopes, placed := d.purgeScopes(gone)
	snap := d.snapshot()
	freed := map[string]struct{}{}
	touched := map[int64]bool{}
	kept := snap.Nodes[:0:0]
	for _, n := range snap.Nodes {
		if gone[n.ID] {
			freed[n.Blob] = struct{}{}
			continue
		}
		kept = append(kept, n)
	}
	snap.Nodes = kept
	var rows []journalRow
	for _, r := range snap.Journal {
		if gone[r.Node] {
			touched[r.Rev] = true
			freed[r.Old.Blob] = struct{}{}
			freed[r.New.Blob] = struct{}{}
			continue
		}
		r.ID = int64(len(rows)) + 1
		rows = append(rows, r)
	}
	snap.Journal = rows
	live := map[int64]bool{}
	for _, r := range rows {
		live[r.Rev] = true
	}
	var sets []changeRec
	for _, c := range snap.Sets {
		if touched[c.Rev] && !live[c.Rev] {
			continue
		}
		sets = append(sets, c)
	}
	snap.Sets = sets
	var grants []grantRec
	for _, g := range snap.Grants {
		if !gone[g.Node] {
			grants = append(grants, g)
		}
	}
	snap.Grants = grants
	// The purge takes a revision of its own: see workspace.ViewDeltaOf.
	snap.Rev++
	snap.Purged = snap.Rev
	if !placed {
		snap.PurgedAll = snap.Rev
	}
	if snap.PurgedAt == nil {
		snap.PurgedAt = map[int64]int64{}
	}
	for _, id := range scopes {
		snap.PurgedAt[id] = snap.Rev
	}

	if s.dir != "" {
		if err := s.writeSnapshot(snap); err != nil {
			return workspace.PurgeResult{}, nil, err
		}
	}
	nd := newData()
	nd.restore(snap)
	s.d = nd
	s.rebuildPreview()

	delete(freed, "")
	return res, slices.Collect(maps.Keys(freed)), nil
}

// purgeScopes returns the purged nodes and every node that one of them has been
// under: its folders now and before each move, and theirs, and so on. See
// Store.PurgedRev. placed is false when the journal does not say where some
// node has been, so that the purge counts for every view.
func (d *data) purgeScopes(purged map[int64]bool) (scopes []int64, placed bool) {
	placed = true
	seen := map[int64]bool{}
	next := slices.Collect(maps.Keys(purged))
	for len(next) > 0 {
		id := next[len(next)-1]
		next = next[:len(next)-1]
		if seen[id] {
			continue
		}
		seen[id] = true
		scopes = append(scopes, id)
		n, ok := d.nodes[id]
		if !ok {
			// Gone already: the purge that removed it counted the views it
			// was in, and nothing was in it since.
			placed = placed && d.purgedAt[id] != 0
			continue
		}
		if id == rootID {
			continue
		}
		rows := d.byNode[id]
		placed = placed && n.Parent != 0 && len(rows) > 0
		if n.Parent != 0 {
			next = append(next, n.Parent)
		}
		for _, ji := range rows {
			r := d.journal[ji]
			placed = placed && (r.Old.Parent != 0 || r.New.Parent != 0)
			for _, p := range []int64{r.Old.Parent, r.New.Parent} {
				if p != 0 {
					next = append(next, p)
				}
			}
		}
	}
	return scopes, placed
}

// measurePurge is shared by the committed preview and the locked mutation.
func (s *Store) measurePurge(d *data, a workspace.Actor, roots []int64, res *workspace.PurgeResult) map[int64]bool {
	gone := map[int64]bool{}
	for _, root := range roots {
		n, ok := d.nodes[root]
		if !ok || gone[root] || !n.Deleted || s.needWrite(d, a, *n) != nil {
			continue
		}
		ids, whole := deletedSubtree(d, root)
		if !whole {
			continue
		}
		for _, id := range ids {
			gone[id] = true
		}
	}
	for id := range gone {
		n := d.nodes[id]
		res.Add(n.Rev, n.Kind == workspace.KindDir, n.Size)
	}
	return gone
}

// deletedSubtree returns the node and everything below it in any state. whole
// is false when a node below is live, which a purge keeps.
func deletedSubtree(d *data, root int64) (ids []int64, whole bool) {
	stack := []int64{root}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if !d.nodes[id].Deleted {
			return nil, false
		}
		ids = append(ids, id)
		for kid := range d.kids[id] {
			stack = append(stack, kid)
		}
	}
	return ids, true
}

// blobsInUse tells which of shas a node or a journal row refers to.
func (s *Store) blobsInUse(ctx context.Context, shas []string) (map[string]bool, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	want := make(map[string]bool, len(shas))
	for _, sha := range shas {
		want[sha] = false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	mark := func(sha string) {
		if _, ok := want[sha]; ok {
			want[sha] = true
		}
	}
	for _, n := range s.d.nodes {
		mark(n.Blob)
	}
	for _, r := range s.d.journal {
		mark(r.Old.Blob)
		mark(r.New.Blob)
	}
	return want, nil, nil
}

// PruneVersions drops the oldest write rows of the file p. See workspace.Purger.
func (s *Store) PruneVersions(ctx context.Context, a workspace.Actor, p string, keep int) (int, error) {
	if keep < 1 {
		return 0, workspace.ErrInvalid
	}
	dropped, freed, err := s.pruneLocked(ctx, a, p, keep)
	if err != nil || len(freed) == 0 {
		return dropped, err
	}
	// Outside the lock: the check of the blobs takes the read lock.
	blob.Sweep{Store: s.blobs, Grace: blob.Grace(s.blobGrace), InUse: s.blobsInUse, Life: s.life}.
		RemoveLater(context.Background(), freed)
	return dropped, nil
}

func (s *Store) pruneLocked(ctx context.Context, a workspace.Actor, p string, keep int) (int, []string, error) {
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.d
	n, err := d.lookupPath(p)
	if err != nil || n.Kind != workspace.KindFile {
		return 0, nil, nil // missing or not a file; a bad path is missing too
	}
	if err := s.needWrite(d, a, n); err != nil {
		return 0, nil, err
	}
	// Newest first. A write that shares its change set with another node
	// stays, because dropping its row would change what an undo of that
	// change set does to the other node.
	drop := map[int64]bool{}
	freed := map[string]struct{}{}
	seen := 0
	for _, ji := range slices.Backward(d.byNode[n.ID]) {
		r := d.journal[ji]
		if r.Op != workspace.OpWrite {
			continue
		}
		seen++
		if seen <= keep || len(d.byRev[r.Rev]) != 1 {
			continue
		}
		drop[r.ID] = true
		freed[r.Old.Blob], freed[r.New.Blob] = struct{}{}, struct{}{}
	}
	if len(drop) == 0 {
		return 0, nil, nil
	}

	snap := d.snapshot()
	touched := map[int64]bool{}
	var rows []journalRow
	for _, r := range snap.Journal {
		if drop[r.ID] {
			touched[r.Rev] = true
			continue
		}
		r.ID = int64(len(rows)) + 1
		rows = append(rows, r)
	}
	snap.Journal = rows
	live := map[int64]bool{}
	for _, r := range rows {
		live[r.Rev] = true
	}
	var sets []changeRec
	for _, c := range snap.Sets {
		if touched[c.Rev] && !live[c.Rev] {
			continue
		}
		sets = append(sets, c)
	}
	snap.Sets = sets
	if s.dir != "" {
		if err := s.writeSnapshot(snap); err != nil {
			return 0, nil, err
		}
	}
	nd := newData()
	nd.restore(snap)
	s.d = nd
	s.rebuildPreview()

	delete(freed, "")
	return len(drop), slices.Collect(maps.Keys(freed)), nil
}
