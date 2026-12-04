// SPDX-License-Identifier: MIT
package gormstore

import (
	"context"
	"encoding/json"
	"errors"

	. "github.com/mudler/LocalAI/core/services/studio/workspace"
)

// preview sizes the same wholly tombstoned subtrees as purge. Only the
// aggregate rows cross the store boundary, even when a folder's delete
// journal contains a row for each of its descendants.
func (s *Workspace) preview(ctx context.Context, a Actor, p string, revs []int64, all bool) (PurgeResult, error) {
	res := PurgeResult{ByRev: map[int64]PurgeCount{}}
	t, err := s.db.beginRead(ctx)
	if err != nil {
		return res, err
	}
	defer func() { _ = t.Rollback() }()
	scope, err := lookupPath(ctx, t, p)
	if errors.Is(err, ErrNotFound) {
		return res, nil
	}
	if err != nil {
		return res, err
	}
	if (!all && len(revs) == 0) || a.Principal == "" || CheckFence(a) != nil {
		return res, nil
	}
	q := `WITH RECURSIVE sub(id) AS (
		SELECT id FROM studio_ws_nodes WHERE id = ?
		UNION ALL
		SELECT n.id FROM studio_ws_nodes n JOIN sub ON n.parent_id = sub.id
	), candidates(id) AS (
		SELECT n.id FROM sub JOIN studio_ws_nodes n ON n.id = sub.id WHERE n.deleted = 1`
	args := []any{scope.id}
	if !all {
		// One bound argument even for legacy callers sizing many revisions.
		list := `SELECT value FROM json_each(?)`
		if t.d.name == "postgres" {
			list = `SELECT CAST(value AS BIGINT) FROM jsonb_array_elements_text(CAST(? AS jsonb))`
		}
		ids, err := json.Marshal(revs)
		if err != nil {
			return res, err
		}
		args = append(args, string(ids))
		q += ` AND n.id IN (
			SELECT j.node_id FROM studio_ws_journal j WHERE j.rev IN (` + list + `) AND j.op = 'delete'
			AND j.id = (SELECT MAX(l.id) FROM studio_ws_journal l WHERE l.node_id = j.node_id))`
	}
	q += `)`
	roots := "candidates"
	if !s.isAdmin(a) {
		// Grants on deleted folders still apply. The fence is separate: only
		// live fence roots count and every layer must permit writes.
		ps := principals(a)
		q += `, up(candidate,id,parent_id) AS (
			SELECT c.id, n.id, n.parent_id FROM candidates c JOIN studio_ws_nodes n ON n.id=c.id
			UNION ALL
			SELECT up.candidate, n.id, n.parent_id FROM up JOIN studio_ws_nodes n ON n.id=up.parent_id
		), writable(id) AS (
			SELECT DISTINCT up.candidate FROM up JOIN studio_ws_grants g ON g.node_id = up.id
			WHERE g.mode = ? AND g.principal IN (` + inList(len(ps)) + `)`
		args = append(args, StoredMode(ModeWrite))
		args = append(args, idArgs(ps)...)
		if HasFence(a) {
			ids, err := writeFenceRoots(ctx, t, a)
			if err != nil {
				return res, err
			}
			if len(ids) == 0 {
				return res, nil
			}
			q += ` AND up.candidate IN (SELECT candidate FROM up WHERE id IN (` + inList(len(ids)) + `))`
			args = append(args, idArgs(ids)...)
		}
		q += `)`
		roots = "writable"
	}
	// A live child invalidates each deleted ancestor, not its deleted
	// siblings. UNION marks a shared ancestor (or covered child) only once.
	q += `, mixed(id) AS (
		SELECT DISTINCT n.parent_id FROM sub JOIN studio_ws_nodes n ON n.id = sub.id
		JOIN studio_ws_nodes parent ON parent.id = n.parent_id WHERE n.deleted = 0 AND parent.deleted = 1
		UNION
		SELECT n.parent_id FROM mixed JOIN studio_ws_nodes n ON n.id = mixed.id WHERE n.parent_id IS NOT NULL
	), covered(id) AS (
		SELECT id FROM ` + roots + ` WHERE id NOT IN (SELECT id FROM mixed)
		UNION
		SELECT n.id FROM covered JOIN studio_ws_nodes n ON n.parent_id = covered.id
	)
	SELECT n.rev, COUNT(CASE WHEN n.kind = 'file' THEN 1 END), COUNT(CASE WHEN n.kind = 'dir' THEN 1 END),
		SUM(CASE WHEN n.kind = 'file' THEN n.size ELSE 0 END)
	FROM covered JOIN studio_ws_nodes n ON n.id = covered.id GROUP BY n.rev`
	rows, err := t.QueryContext(ctx, q, args...)
	if err != nil {
		return res, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var rev int64
		var c PurgeCount
		if err := rows.Scan(&rev, &c.Files, &c.Dirs, &c.Bytes); err != nil {
			return res, err
		}
		res.ByRev[rev] = c
		res.Files += c.Files
		res.Dirs += c.Dirs
		res.Bytes += c.Bytes
	}
	return res, rows.Err()
}

// Fence coverage can start only at a live fence root. Evaluate the shared
// layer rules there, not once per candidate in a large deleted tree.
func writeFenceRoots(ctx context.Context, t *tx, a Actor) ([]int64, error) {
	var ids []int64
	for _, id := range FenceNodes(a) {
		anc, live, err := liveAncestors(ctx, t, id)
		if err != nil {
			return nil, err
		}
		if live[id] && FenceMode(a, anc, func(id int64) bool { return live[id] }) == ModeWrite {
			ids = append(ids, id)
		}
	}
	return ids, nil
}
