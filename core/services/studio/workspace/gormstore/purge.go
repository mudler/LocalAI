package gormstore

import (
	. "github.com/mudler/LocalAI/core/services/studio/workspace"

	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
)

// purgeChunk is how many ids go into one IN list.
const purgeChunk = 200

func inList(n int) string { return strings.Repeat(",?", n)[1:] }

// chunks calls fn with slices of at most purgeChunk ids.
func chunks[T any](ids []T, fn func([]T) error) error {
	for len(ids) > 0 {
		n := min(len(ids), purgeChunk)
		if err := fn(ids[:n]); err != nil {
			return err
		}
		ids = ids[n:]
	}
	return nil
}

func idArgs[T any](ids []T) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

// Purge erases the nodes that the change sets revs deleted. See Purger.
func (s *Workspace) Purge(ctx context.Context, a Actor, p string, revs []int64, dryRun bool) (PurgeResult, error) {
	if dryRun {
		return s.preview(ctx, a, p, revs, false)
	}
	return s.purge(ctx, a, func(q querier) ([]int64, error) {
		scope, err := lookupPath(ctx, q, p)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		var roots []int64
		err = chunks(revs, func(part []int64) error {
			// Only a deletion that is the last word on its node counts.
			rows, err := q.QueryContext(ctx, `SELECT j.node_id FROM studio_ws_journal j
				WHERE j.rev IN (`+inList(len(part))+`) AND j.op = 'delete'
				AND j.id = (SELECT MAX(l.id) FROM studio_ws_journal l WHERE l.node_id = j.node_id)`, idArgs(part)...)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					return err
				}
				roots = append(roots, id)
			}
			return rows.Err()
		})
		if err != nil {
			return nil, err
		}
		// Keep the nodes inside the scope.
		in := roots[:0]
		for _, id := range roots {
			up, err := ancestors(ctx, q, id)
			if err != nil {
				return nil, err
			}
			if slices.Contains(up, scope.id) {
				in = append(in, id)
			}
		}
		return in, nil
	})
}

// PurgeAll erases every deleted node at or under p. See Purger.
func (s *Workspace) PurgeAll(ctx context.Context, a Actor, p string, dryRun bool) (PurgeResult, error) {
	if dryRun {
		return s.preview(ctx, a, p, nil, true)
	}
	return s.purge(ctx, a, func(q querier) ([]int64, error) {
		n, err := lookupPath(ctx, q, p)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, nil
			}
			return nil, err
		}
		rows, err := q.QueryContext(ctx, `WITH RECURSIVE sub(id) AS (
				SELECT id FROM studio_ws_nodes WHERE id = ?
				UNION ALL
				SELECT n.id FROM studio_ws_nodes n JOIN sub ON n.parent_id = sub.id)
			SELECT n.id FROM studio_ws_nodes n JOIN sub ON n.id = sub.id WHERE n.deleted = 1`, n.id)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		var roots []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			roots = append(roots, id)
		}
		return roots, rows.Err()
	})
}

func (s *Workspace) purge(ctx context.Context, a Actor, pick func(q querier) ([]int64, error)) (PurgeResult, error) {
	res := PurgeResult{ByRev: map[int64]PurgeCount{}}
	t, err := s.db.BeginTx(ctx)
	if err != nil {
		return res, err
	}
	defer func() { _ = t.Rollback() }()
	// The revision row lock makes writers and purges wait for each other.
	if _, err := t.ExecContext(ctx, `UPDATE studio_ws_meta SET value = value WHERE key = 'rev'`); err != nil {
		return res, err
	}
	roots, err := pick(t)
	if err != nil {
		return res, err
	}

	var order []nodeRow // parents before children
	gone := map[int64]bool{}
	for _, root := range roots {
		if gone[root] {
			continue
		}
		n, err := getNode(ctx, t, root)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return res, err
		}
		if !n.deleted || s.needWrite(ctx, t, a, n) != nil {
			continue
		}
		nodes, err := scanNodes(t.QueryContext(ctx, `WITH RECURSIVE sub(id, depth) AS (
				SELECT id, 0 FROM studio_ws_nodes WHERE id = ?
				UNION ALL
				SELECT n.id, sub.depth + 1 FROM studio_ws_nodes n JOIN sub ON n.parent_id = sub.id)
			SELECT `+nodeCols+` FROM studio_ws_nodes JOIN sub ON studio_ws_nodes.id = sub.id ORDER BY sub.depth, studio_ws_nodes.id`, root))
		if err != nil {
			return res, err
		}
		whole := true
		for _, c := range nodes {
			if !c.deleted {
				whole = false
				break
			}
		}
		if !whole {
			continue
		}
		for _, c := range nodes {
			if !gone[c.id] {
				gone[c.id] = true
				order = append(order, c)
			}
		}
	}
	for _, n := range order {
		res.Add(n.rev, n.kind == KindDir, n.size)
	}
	if len(order) == 0 {
		return res, nil
	}

	ids := make([]int64, len(order))
	freed := map[string]struct{}{}
	for i, n := range order {
		ids[i] = n.id
		freed[n.blob] = struct{}{}
	}
	touched := map[int64]bool{}
	err = chunks(ids, func(part []int64) error {
		rows, err := t.QueryContext(ctx, `SELECT rev, old_blob, new_blob FROM studio_ws_journal WHERE node_id IN (`+inList(len(part))+`)`, idArgs(part)...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var rev int64
			var ob, nb string
			if err := rows.Scan(&rev, &ob, &nb); err != nil {
				return err
			}
			touched[rev] = true
			freed[ob], freed[nb] = struct{}{}, struct{}{}
		}
		return rows.Err()
	})
	if err != nil {
		return res, err
	}
	delete(freed, "")

	// Asked before the rows go: they say where the purged nodes have been.
	scopes, placed, err := purgeScopes(ctx, t, ids)
	if err != nil {
		return res, err
	}

	for _, table := range []string{"studio_ws_page_grants", "studio_ws_grants", "studio_ws_journal"} {
		err := chunks(ids, func(part []int64) error {
			_, err := t.ExecContext(ctx, `DELETE FROM `+table+` WHERE node_id IN (`+inList(len(part))+`)`, idArgs(part)...)
			return err
		})
		if err != nil {
			return res, err
		}
	}
	// Children go before their parents: the ids are in the order of depth.
	rev := make([]int64, len(ids))
	for i, id := range ids {
		rev[len(ids)-1-i] = id
	}
	err = chunks(rev, func(part []int64) error {
		_, err := t.ExecContext(ctx, `DELETE FROM studio_ws_nodes WHERE id IN (`+inList(len(part))+`)`, idArgs(part)...)
		return err
	})
	if err != nil {
		return res, err
	}
	revs := make([]int64, 0, len(touched))
	for r := range touched {
		revs = append(revs, r)
	}
	err = chunks(revs, func(part []int64) error {
		_, err := t.ExecContext(ctx, `DELETE FROM studio_ws_changesets WHERE rev IN (`+inList(len(part))+`)
			AND NOT EXISTS (SELECT 1 FROM studio_ws_journal j WHERE j.rev = studio_ws_changesets.rev)`, idArgs(part)...)
		return err
	})
	if err != nil {
		return res, err
	}
	// The purge takes a revision of its own, with no change set, and records
	// it: a tree built before cannot be brought up to date from the journal.
	cur, err := s.currentRev(ctx, t)
	if err != nil {
		return res, err
	}
	next := strconv.FormatInt(cur+1, 10)
	if _, err := t.ExecContext(ctx, `UPDATE studio_ws_meta SET value = ? WHERE key = 'rev'`, next); err != nil {
		return res, err
	}
	if err := recordPurge(ctx, t, cur+1, scopes, placed); err != nil {
		return res, err
	}
	// The revision has nothing for the Trash index, which must not fall behind.
	if err := maintainTrash(ctx, t, cur+1); err != nil {
		return res, err
	}
	if err := t.Commit(); err != nil {
		return res, err
	}

	shas := make([]string, 0, len(freed))
	for sha := range freed {
		shas = append(shas, sha)
	}
	s.removeBlobs(ctx, shas)
	return res, nil
}

// purgeScopes returns the purged nodes and every node that one of them has
// been under: its folders now and before each move, and theirs, and so on. A
// view holds something of a purged node only when one of these is a mount of
// it, or a mount was replaced since, which the journal that stays tells.
// placed is false when the journal does not say where some node has been, so
// that the purge counts for every view.
func purgeScopes(ctx context.Context, q querier, purged []int64) (scopes []int64, placed bool, err error) {
	const root = 1
	seen := map[int64]bool{}
	next := purged
	placed = true
	for len(next) > 0 {
		var level []int64
		for _, id := range next {
			if !seen[id] {
				seen[id] = true
				level = append(level, id)
			}
		}
		next = nil
		scopes = append(scopes, level...)
		err := chunks(level, func(part []int64) error {
			found, moved := map[int64]bool{}, map[int64]bool{}
			scan := func(query string, each func(a, b, c int64)) error {
				rows, err := q.QueryContext(ctx, query+inList(len(part))+`)`, idArgs(part)...)
				if err != nil {
					return err
				}
				defer func() { _ = rows.Close() }()
				for rows.Next() {
					var a, b, c int64
					if err := rows.Scan(&a, &b, &c); err != nil {
						return err
					}
					each(a, b, c)
				}
				return rows.Err()
			}
			if err := scan(`SELECT id, COALESCE(parent_id, 0), 0 FROM studio_ws_nodes WHERE id IN (`, func(id, parent, _ int64) {
				found[id] = true
				if parent != 0 {
					next = append(next, parent)
				} else if id != root {
					placed = false
				}
			}); err != nil {
				return err
			}
			if err := scan(`SELECT node_id, COALESCE(old_parent, 0), COALESCE(new_parent, 0) FROM studio_ws_journal WHERE node_id IN (`, func(id, old, new int64) {
				moved[id] = true
				if old == 0 && new == 0 && id != root {
					placed = false
				}
				for _, p := range []int64{old, new} {
					if p != 0 {
						next = append(next, p)
					}
				}
			}); err != nil {
				return err
			}
			for _, id := range part {
				if found[id] {
					placed = placed && (moved[id] || id == root)
					continue
				}
				// Gone already: the purge that removed it counted the views
				// it was in, and nothing was in it since.
				var n int
				if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM studio_ws_purged WHERE node_id = ?`, id).Scan(&n); err != nil {
					return err
				}
				placed = placed && n > 0
			}
			return nil
		})
		if err != nil {
			return nil, false, err
		}
	}
	return scopes, placed, nil
}

// recordPurge keeps which views the purge at rev touched.
func recordPurge(ctx context.Context, t *tx, rev int64, scopes []int64, placed bool) error {
	const meta = `INSERT INTO studio_ws_meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`
	value := strconv.FormatInt(rev, 10)
	if _, err := t.ExecContext(ctx, meta, "purged_rev", value); err != nil {
		return err
	}
	if !placed {
		if _, err := t.ExecContext(ctx, meta, "purged_all_rev", value); err != nil {
			return err
		}
	}
	for _, id := range scopes {
		if _, err := t.ExecContext(ctx, `INSERT INTO studio_ws_purged (node_id, rev) VALUES (?, ?) ON CONFLICT (node_id) DO UPDATE SET rev = excluded.rev`, id, rev); err != nil {
			return err
		}
	}
	return nil
}

// removeBlobs removes the blobs that nothing refers to any more. On a shared
// filesystem the removal runs in the caller's scope when there is no grace,
// and under the revision lock; see blobsInUseLocked.
func (s *Workspace) removeBlobs(ctx context.Context, shas []string) {
	sw := blob.Sweep{Store: s.blobs, Grace: blob.Grace(s.grace), InUse: s.blobsInUse, Life: s.life}
	if s.sharedFilesystem {
		sw.InUse = s.blobsInUseLocked
	} else {
		ctx = context.Background()
	}
	sw.RemoveLater(ctx, shas)
}

// blobsInUse tells which of shas a node or a journal row refers to.
func (s *Workspace) blobsInUse(ctx context.Context, shas []string) (map[string]bool, func(), error) {
	used, err := blobsInUse(ctx, s.db, shas)
	return used, nil, err
}
func blobsInUse(ctx context.Context, q querier, shas []string) (map[string]bool, error) {
	used := make(map[string]bool, len(shas))
	err := chunks(shas, func(part []string) error {
		list := inList(len(part))
		args := idArgs(part)
		all := append(append(append([]any{}, args...), args...), args...)
		rows, err := q.QueryContext(ctx, `SELECT blob FROM studio_ws_nodes WHERE blob IN (`+list+`)
			UNION SELECT old_blob FROM studio_ws_journal WHERE old_blob IN (`+list+`)
			UNION SELECT new_blob FROM studio_ws_journal WHERE new_blob IN (`+list+`)`, all...)
		if err != nil {
			return err
		}
		return scanStrings(rows, used)
	})
	return used, err
}

func scanStrings(rows *sql.Rows, into map[string]bool) error {
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var sha string
		if err := rows.Scan(&sha); err != nil {
			return err
		}
		into[sha] = true
	}
	return rows.Err()
}

// blobsInUseLocked is blobsInUse under the revision row lock, which stays held
// until release. A writer publishes a blob and the row that refers to it under
// the same lock, so no writer can reference a blob between this check and its
// removal on any PostgreSQL connection. Grace alone cannot do that.
func (s *Workspace) blobsInUseLocked(ctx context.Context, shas []string) (map[string]bool, func(), error) {
	t, err := s.db.BeginTx(ctx)
	if err != nil {
		return nil, nil, err
	}
	// Nothing is written: the transaction only holds the lock, so release
	// rolls it back.
	release := func() { _ = t.Rollback() }
	if _, err := t.ExecContext(ctx, `UPDATE studio_ws_meta SET value = value WHERE key = 'rev'`); err != nil {
		release()
		return nil, nil, err
	}
	used, err := blobsInUse(ctx, t, shas)
	if err != nil {
		release()
		return nil, nil, err
	}
	return used, release, nil
}

// PruneVersions drops the oldest write rows of the file p. See Purger.
func (s *Workspace) PruneVersions(ctx context.Context, a Actor, p string, keep int) (int, error) {
	if keep < 1 {
		return 0, ErrInvalid
	}
	t, err := s.db.BeginTx(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = t.Rollback() }()
	// The revision row lock makes writers and purges wait for each other.
	if _, err := t.ExecContext(ctx, `UPDATE studio_ws_meta SET value = value WHERE key = 'rev'`); err != nil {
		return 0, err
	}
	n, err := lookupPath(ctx, t, p)
	if errors.Is(err, ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if n.kind != KindFile {
		return 0, nil
	}
	if err := s.needWrite(ctx, t, a, n); err != nil {
		return 0, err
	}
	// Newest first. The last column counts the rows of the change set: a
	// write that shares its change set with another node stays, because
	// dropping its row would change what an undo of that change set does to
	// the other node.
	rows, err := t.QueryContext(ctx, `SELECT j.id, j.rev, j.old_blob, j.new_blob,
			(SELECT COUNT(*) FROM studio_ws_journal c WHERE c.rev = j.rev)
		FROM studio_ws_journal j WHERE j.node_id = ? AND j.op = ? ORDER BY j.id DESC`, n.id, string(OpWrite))
	if err != nil {
		return 0, err
	}
	var ids, drop []int64
	freed := map[string]struct{}{}
	seen := 0
	for rows.Next() {
		var id, rev, rowsInSet int64
		var ob, nb string
		if err := rows.Scan(&id, &rev, &ob, &nb, &rowsInSet); err != nil {
			_ = rows.Close()
			return 0, err
		}
		seen++
		if seen <= keep || rowsInSet != 1 {
			continue
		}
		ids = append(ids, id)
		drop = append(drop, rev)
		freed[ob], freed[nb] = struct{}{}, struct{}{}
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	delete(freed, "")
	if err := chunks(ids, func(part []int64) error {
		_, err := t.ExecContext(ctx, `DELETE FROM studio_ws_journal WHERE id IN (`+inList(len(part))+`)`, idArgs(part)...)
		return err
	}); err != nil {
		return 0, err
	}
	if err := chunks(drop, func(part []int64) error {
		_, err := t.ExecContext(ctx, `DELETE FROM studio_ws_changesets WHERE rev IN (`+inList(len(part))+`)
			AND NOT EXISTS (SELECT 1 FROM studio_ws_journal j WHERE j.rev = studio_ws_changesets.rev)`, idArgs(part)...)
		return err
	}); err != nil {
		return 0, err
	}
	if err := t.Commit(); err != nil {
		return 0, err
	}
	shas := make([]string, 0, len(freed))
	for sha := range freed {
		shas = append(shas, sha)
	}
	s.removeBlobs(ctx, shas)
	return len(ids), nil
}
