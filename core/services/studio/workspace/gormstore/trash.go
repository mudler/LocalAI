// SPDX-License-Identifier: MIT
package gormstore

import (
	"context"
	"database/sql"
	"time"

	ws "github.com/mudler/LocalAI/core/services/studio/workspace"
)

// Authorize the home and read its index in the same snapshot. Grants and
// fence access are inherited, so readable home implies readable descendants.
// The index includes only roots whose current AND historical parent are in
// scope. Fences additionally require that the parent path has not changed.
func (s *Workspace) trashSnapshot(ctx context.Context, a ws.Actor, home string, read func(*tx, int64) error) error {
	if err := ws.CheckFence(a); err != nil {
		return err
	}
	segs, err := ws.SplitPath(home)
	if err != nil {
		return err
	}
	opts := &sql.TxOptions{ReadOnly: true}
	if s.db.d.name == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	raw, err := s.db.DB.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	t := &tx{Tx: raw, d: s.db.d}
	defer func() { _ = t.Rollback() }()
	ids := []int64{rootID}
	for _, seg := range segs {
		n, ok, err := childByName(ctx, t, ids[len(ids)-1], seg)
		if err != nil {
			return err
		}
		if !ok {
			return ws.ErrNotFound
		}
		ids = append(ids, n.id)
	}
	if !s.isAdmin(a) {
		if a.Principal == "" || ws.FenceMode(a, ids, func(int64) bool { return true }) < ws.ModeRead {
			return ws.ErrNotFound
		}
		ps := a.Principals()
		args := append(idArgs(ids), idArgs(ps)...)
		var allowed bool
		err = t.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM studio_ws_grants WHERE node_id IN (`+inList(len(ids))+`) AND principal IN (`+inList(len(ps))+`) AND mode IN (1,2,-1))`, args...).Scan(&allowed)
		if err != nil {
			return err
		}
		if !allowed {
			return ws.ErrNotFound
		}
	}
	enabled, caughtUp, err := trashState(ctx, t)
	if err != nil {
		return err
	}
	if !caughtUp {
		s.scheduleTrashRepair()
	}
	if !enabled || !caughtUp {
		return ws.ErrTrashIndexNotReady
	}
	return read(t, ids[len(ids)-1])
}
func trashWhere(a ws.Actor) string {
	if ws.HasFence(a) {
		return "scope_id=? AND unmoved=1"
	}
	return "scope_id=?"
}
func (s *Workspace) TrashCount(ctx context.Context, a ws.Actor, home string) (int64, error) {
	var n int64
	err := s.trashSnapshot(ctx, a, home, func(t *tx, scope int64) error {
		return t.QueryRowContext(ctx, `SELECT COUNT(DISTINCT rev) FROM studio_ws_trash WHERE `+trashWhere(a), scope).Scan(&n)
	})
	return n, err
}
func (s *Workspace) TrashEntries(ctx context.Context, a ws.Actor, home string, before int64, limit int) ([]ws.ChangeSet, error) {
	if limit <= 0 {
		limit = 50
	}
	var out []ws.ChangeSet
	err := s.trashSnapshot(ctx, a, home, func(t *tx, scope int64) error {
		where := trashWhere(a)
		args := []any{scope}
		cursor := ""
		if before != 0 {
			cursor = " AND rev<?"
			args = append(args, before)
		}
		args = append(args, limit, scope)
		rows, err := t.QueryContext(ctx, trashPageQuery(where, cursor), args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var cs ws.ChangeSet
			var ms int64
			op := ws.Op{Kind: ws.OpDelete}
			if err := rows.Scan(&cs.Rev, &cs.Actor, &cs.ChatID, &cs.Title, &cs.Kind, &ms, &op.NodeID, &op.OldPath); err != nil {
				return err
			}
			if len(out) == 0 || out[len(out)-1].Rev != cs.Rev {
				cs.CreatedAt = time.UnixMilli(ms).UTC()
				entry := cs
				entry.Title = ws.GenericTitle(cs)
				out = append(out, entry)
			}
			op.NewPath = op.OldPath
			entry := &out[len(out)-1]
			if cs.Title == "Delete "+op.OldPath {
				entry.Title = cs.Title
			}
			entry.Ops = append(entry.Ops, op)
		}
		return rows.Err()
	})
	return out, err
}

func trashPageQuery(where, cursor string) string {
	return `WITH page AS (SELECT DISTINCT rev FROM studio_ws_trash WHERE ` + where + cursor + ` ORDER BY rev DESC LIMIT ?) SELECT s.rev,s.actor,s.chat_id,s.title,s.kind,s.created_at,x.node_id,x.path FROM page JOIN studio_ws_changesets s ON s.rev=page.rev JOIN studio_ws_trash x ON x.rev=page.rev WHERE ` + where + ` ORDER BY s.rev DESC,x.path`
}
