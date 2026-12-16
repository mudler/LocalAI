// SPDX-License-Identifier: MIT
package gormstore

import (
	"context"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/mudler/xlog"
)

// Updating the checkpoint conditionally is important: an older writer can
// advance rev without maintaining Trash. Never leapfrog that gap. Readers
// compare both revisions within their snapshot and fail closed until catch-up.
func maintainTrash(ctx context.Context, t *tx, rev int64) error {
	if err := refreshTrashRange(ctx, t, rev, rev); err != nil {
		return err
	}
	_, err := t.ExecContext(ctx, `UPDATE studio_ws_meta SET value=? WHERE key='trash_rev' AND value=?`, strconv.FormatInt(rev, 10), strconv.FormatInt(rev-1, 10))
	return err
}

func trashState(ctx context.Context, q querier) (enabled, caughtUp bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM studio_ws_meta WHERE key='trash_enabled' AND value='1'), (SELECT value FROM studio_ws_meta WHERE key='rev')=(SELECT value FROM studio_ws_meta WHERE key='trash_rev')`).Scan(&enabled, &caughtUp)
	return
}

// Re-read current tombstones, not just historical delete operations. This is
// idempotent even if a newer writer has already restored or purged the root.
func refreshTrashRange(ctx context.Context, t *tx, lo, hi int64) error {
	const changed = `SELECT j.node_id,j.op,j.old_deleted,j.new_deleted FROM studio_ws_journal j WHERE j.rev BETWEEN ? AND ?`
	// Pure file writes and ordinary creates cannot affect any Trash member.
	var relevant bool
	err := t.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM (`+changed+`) j WHERE op IN ('delete','move') OR (old_deleted=1 AND op='create' AND EXISTS (SELECT 1 FROM studio_ws_trash x WHERE x.node_id=j.node_id)) OR (op='create' AND EXISTS(SELECT 1 FROM studio_ws_nodes c WHERE c.parent_id=j.node_id AND c.deleted=1)))`, lo, hi).Scan(&relevant)
	if err != nil || !relevant {
		return err
	}
	// Only folder moves need to revisit existing roots deeper than one level.
	rows, err := t.QueryContext(ctx, `WITH RECURSIVE changed AS (`+changed+`), moved(id) AS (
 SELECT j.node_id FROM changed j JOIN studio_ws_nodes n ON n.id=j.node_id WHERE j.op='move' AND n.kind='dir'
 UNION SELECT n.id FROM studio_ws_nodes n JOIN moved m ON n.parent_id=m.id), affected(id) AS (
 SELECT node_id FROM changed UNION SELECT n.id FROM changed j JOIN studio_ws_nodes n ON n.parent_id=j.node_id WHERE j.old_deleted<>j.new_deleted AND n.deleted=1 UNION SELECT id FROM moved)
 SELECT n.id FROM affected a JOIN studio_ws_nodes n ON n.id=a.id WHERE n.deleted=1 OR EXISTS(SELECT 1 FROM studio_ws_trash x WHERE x.node_id=n.id)`, lo, hi)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return err
	}
	return chunks(ids, func(part []int64) error {
		args := idArgs(part)
		list := inList(len(part))
		if _, err := t.ExecContext(ctx, `DELETE FROM studio_ws_trash WHERE node_id IN (`+list+`)`, args...); err != nil {
			return err
		}
		rs, err := t.QueryContext(ctx, `SELECT j.id,j.node_id,j.rev,j.old_path,j.old_parent FROM studio_ws_nodes n JOIN studio_ws_journal j ON j.id=(SELECT MAX(l.id) FROM studio_ws_journal l WHERE l.node_id=n.id) JOIN studio_ws_changesets s ON s.rev=j.rev JOIN studio_ws_nodes p ON p.id=j.old_parent WHERE n.id IN (`+list+`) AND n.deleted=1 AND j.op='delete' AND s.kind<>'undo' AND NOT (p.deleted=1 AND p.rev=j.rev)`, args...)
		if err != nil {
			return err
		}
		type root struct {
			journal, node, rev, parent int64
			p                          string
		}
		var roots []root
		for rs.Next() {
			var r root
			if err := rs.Scan(&r.journal, &r.node, &r.rev, &r.p, &r.parent); err != nil {
				_ = rs.Close()
				return err
			}
			roots = append(roots, r)
		}
		err = rs.Err()
		_ = rs.Close()
		if err != nil {
			return err
		}
		for _, r := range roots {
			current, err := pathOf(ctx, t, r.parent)
			if err != nil {
				return err
			}
			anc, err := ancestors(ctx, t, r.parent)
			if err != nil {
				return err
			}
			curScope := current
			// Use the live scope identity, not just its name. Recreating
			// a home must never inherit tombstones of the former home.
			parent := path.Dir(r.p)
			for _, scopeID := range anc {
				sc := curScope
				curScope = path.Dir(curScope)
				if parent == sc || strings.HasPrefix(parent, strings.TrimSuffix(sc, "/")+"/") {
					if _, err := t.ExecContext(ctx, `INSERT INTO studio_ws_trash(scope_id,rev,node_id,journal_id,path,unmoved) VALUES(?,?,?,?,?,?)`, scopeID, r.rev, r.node, r.journal, r.p, b2i(current == parent)); err != nil {
						return err
					}
				}
				if sc == "/" {
					break
				}
			}
		}
		return nil
	})
}

func (s *Workspace) trashBatch(ctx context.Context, size int64) (bool, error) {
	t, err := s.db.BeginTx(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = t.Rollback() }()
	if _, err = t.ExecContext(ctx, `UPDATE studio_ws_meta SET value=value WHERE key='rev'`); err != nil {
		return false, err
	}
	var lo, head int64
	err = t.QueryRowContext(ctx, `SELECT CAST((SELECT value FROM studio_ws_meta WHERE key='trash_rev') AS BIGINT), CAST((SELECT value FROM studio_ws_meta WHERE key='rev') AS BIGINT)`).Scan(&lo, &head)
	if err != nil {
		return false, err
	}
	hi := min(head, lo+size)
	if hi > lo {
		if err = refreshTrashRange(ctx, t, lo+1, hi); err != nil {
			return false, err
		}
		if _, err = t.ExecContext(ctx, `UPDATE studio_ws_meta SET value=? WHERE key='trash_rev'`, strconv.FormatInt(hi, 10)); err != nil {
			return false, err
		}
	}
	return hi == head, t.Commit()
}

// Schedule one repair per frontend when startup or a committed read detects
// a gap. Healthy frontends need no timer or background lock acquisition.
func (s *Workspace) scheduleTrashRepair() {
	if s.trashRepair.CompareAndSwap(false, true) {
		go func() { defer s.trashRepair.Store(false); s.catchUpTrash() }()
	}
}

func (s *Workspace) catchUpTrash() {
	for s.life.Err() == nil {
		done, err := s.trashBatch(s.life, 256)
		if err == nil {
			if done {
				return
			}
			continue
		}
		if s.life.Err() != nil {
			return
		}
		xlog.Warn("workspace: retrying trash backfill", "error", err)
		select {
		case <-s.life.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
