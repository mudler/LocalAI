package gormstore

import (
	. "github.com/mudler/LocalAI/core/services/studio/workspace"

	"context"
	"errors"
	"slices"
	"sort"
	"strings"
)

// isAdmin reports whether a is the administrator. A fenced actor never is,
// whatever its principal: the fence would mean nothing otherwise.
func (s *Workspace) isAdmin(a Actor) bool {
	return s.admin != "" && a.Principal == s.admin && !HasFence(a)
}

// Grant gives principal mode m (read, data or write) on the folder p and
// everything below it. A grant that carried the page mark loses it.
func (s *Workspace) Grant(ctx context.Context, admin Actor, principal, p string, m Mode) error {
	return s.grant(ctx, admin, principal, p, m, false)
}

// GrantPage is Grant with the page mark: the grant was made through the page
// routes by the person who owns the page.
func (s *Workspace) GrantPage(ctx context.Context, admin Actor, principal, p string, m Mode) error {
	return s.grant(ctx, admin, principal, p, m, true)
}

func (s *Workspace) grant(ctx context.Context, admin Actor, principal, p string, m Mode, page bool) error {
	if !s.isAdmin(admin) {
		return ErrNotAdmin
	}
	if principal == "" || StoredMode(m) == 0 {
		return ErrInvalid
	}
	n, err := lookupPath(ctx, s.db, p)
	if err != nil {
		return err
	}
	if n.kind != KindDir {
		return ErrInvalid
	}
	t, err := s.db.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = t.Rollback() }()
	if _, err := t.ExecContext(ctx, `INSERT INTO studio_ws_grants (principal, node_id, mode) VALUES (?, ?, ?)
		ON CONFLICT (principal, node_id) DO UPDATE SET mode = excluded.mode`, principal, n.id, StoredMode(m)); err != nil {
		return err
	}
	if page {
		_, err = t.ExecContext(ctx, `INSERT INTO studio_ws_page_grants (principal, node_id) VALUES (?, ?)
			ON CONFLICT (principal, node_id) DO NOTHING`, principal, n.id)
	} else {
		_, err = t.ExecContext(ctx, `DELETE FROM studio_ws_page_grants WHERE principal = ? AND node_id = ?`, principal, n.id)
	}
	if err != nil {
		return err
	}
	return t.Commit()
}

// PageShared reports whether the actor, or one of its groups, holds a grant
// with the page mark on the live folder p itself.
func (s *Workspace) PageShared(ctx context.Context, a Actor, p string) (bool, error) {
	n, err := lookupPath(ctx, s.db, p)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	ps := principals(a)
	args := []any{n.id}
	for _, p := range ps {
		args = append(args, p)
	}
	var c int
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM studio_ws_page_grants WHERE node_id = ? AND principal IN (`+strings.Repeat(",?", len(ps))[1:]+`)`, args...).Scan(&c)
	return c > 0, err
}

// Revoke removes the grant of principal on p. A missing grant is not an error.
func (s *Workspace) Revoke(ctx context.Context, admin Actor, principal, p string) error {
	if !s.isAdmin(admin) {
		return ErrNotAdmin
	}
	n, err := lookupPath(ctx, s.db, p)
	if err != nil {
		return err
	}
	t, err := s.db.BeginTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = t.Rollback() }()
	if _, err := t.ExecContext(ctx, `DELETE FROM studio_ws_page_grants WHERE principal = ? AND node_id = ?`, principal, n.id); err != nil {
		return err
	}
	if _, err := t.ExecContext(ctx, `DELETE FROM studio_ws_grants WHERE principal = ? AND node_id = ?`, principal, n.id); err != nil {
		return err
	}
	return t.Commit()
}

// View checks each request against the actor's grants. A mount gets at most
// the mode the actor has.
func (s *Workspace) View(ctx context.Context, a Actor, reqs []MountRequest) (View, error) {
	v := View{Actor: a}
	if err := CheckFence(a); err != nil {
		return View{}, err
	}
	seen := map[string]bool{}
	for _, r := range reqs {
		at, err := cleanName(r.At)
		if err != nil {
			return View{}, err
		}
		if f := foldName(at); seen[f] {
			return View{}, ErrInvalid
		} else {
			seen[f] = true
		}
		if r.Mode != ModeRead && r.Mode != ModeWrite {
			return View{}, ErrInvalid
		}
		n, err := lookupPath(ctx, s.db, r.Path)
		if err != nil {
			return View{}, err
		}
		m, err := s.access(ctx, s.db, a, n.id)
		if err != nil {
			return View{}, err
		}
		if m < ModeRead {
			return View{}, ErrNotFound
		}
		if n.kind != KindDir {
			return View{}, ErrInvalid
		}
		mode := min(m, r.Mode)
		p, err := pathOf(ctx, s.db, n.id)
		if err != nil {
			return View{}, err
		}
		shown, err := s.shownMark(ctx, a, p)
		if err != nil {
			return View{}, err
		}
		v.Mounts = append(v.Mounts, Mount{Path: p, At: at, Mode: mode, NodeID: n.id, Shown: shown})
	}
	// Read after the mounts: a purge meanwhile gives the newer history.
	var err error
	if v.History, err = s.history(ctx, v); err != nil {
		return View{}, err
	}
	return v, nil
}

// ReadablePrefixes returns the folder paths where the actor has read access or
// more, without a path that is under another one in the list, sorted. The
// admin gets ["/"]. An actor with no grant gets an empty list. A fenced actor
// gets only folders that are roots of its fence or inside them.
func (s *Workspace) ReadablePrefixes(ctx context.Context, a Actor) ([]string, error) {
	if s.isAdmin(a) {
		return []string{"/"}, nil
	}
	out := []string{}
	if a.Principal == "" {
		return out, nil
	}
	if err := CheckFence(a); err != nil {
		return nil, err
	}
	ps := principals(a)
	args := []any{}
	for _, p := range ps {
		args = append(args, p)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT g.node_id FROM studio_ws_grants g JOIN studio_ws_nodes n ON n.id = g.node_id
		WHERE g.mode <> 0 AND n.deleted = 0 AND n.kind = 'dir' AND g.principal IN (`+strings.Repeat(",?", len(ps))[1:]+`)`, args...)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	if HasFence(a) {
		if ids, err = s.fencedPrefixNodes(ctx, a, ids); err != nil {
			return nil, err
		}
	}
	var paths []string
	for _, id := range ids {
		p, err := pathOf(ctx, s.db, id)
		if err != nil {
			return nil, err
		}
		paths = append(paths, p)
	}
	sort.Strings(paths)
	// An ancestor is a string prefix of its descendants, so it sorts first and
	// is kept before them. Other names may sort between a folder and its
	// children ("/a-b" sorts between "/a" and "/a/b"), so each path is checked
	// against every kept prefix, not only the last one.
	for _, p := range paths {
		covered := false
		for _, k := range out {
			if Within(p, k) {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, p)
		}
	}
	return out, nil
}

// fencedPrefixNodes keeps, of the granted folders and the roots of the
// actor's fence, the live folders the actor can read. A grant may cover more
// than the fence and a root may lie outside every grant, so both must allow
// the folder.
func (s *Workspace) fencedPrefixNodes(ctx context.Context, a Actor, granted []int64) ([]int64, error) {
	var out []int64
	for _, id := range append(granted, FenceNodes(a)...) {
		if slices.Contains(out, id) {
			continue
		}
		n, err := getNode(ctx, s.db, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if n.deleted || n.kind != KindDir {
			continue
		}
		m, err := s.access(ctx, s.db, a, id)
		if err != nil {
			return nil, err
		}
		if m >= ModeRead {
			out = append(out, id)
		}
	}
	return out, nil
}

// Grants returns the grants on the live folder p itself, sorted by principal.
func (s *Workspace) Grants(ctx context.Context, admin Actor, p string) ([]Grant, error) {
	if !s.isAdmin(admin) {
		return nil, ErrNotAdmin
	}
	n, err := lookupPath(ctx, s.db, p)
	if err != nil {
		return nil, err
	}
	if n.kind != KindDir {
		return nil, ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT g.principal, g.mode, pg.principal IS NOT NULL FROM studio_ws_grants g
		LEFT JOIN studio_ws_page_grants pg ON pg.principal = g.principal AND pg.node_id = g.node_id
		WHERE g.node_id = ? ORDER BY g.principal`, n.id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Grant{}
	for rows.Next() {
		var g Grant
		var m int
		if err := rows.Scan(&g.Principal, &m, &g.Page); err != nil {
			return nil, err
		}
		if g.Mode = ModeFromStored(m); g.Mode == ModeNone {
			continue
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// GrantsBelow returns the grants on the live folders strictly below the live
// folder p, sorted by path and principal.
func (s *Workspace) GrantsBelow(ctx context.Context, admin Actor, p string) ([]NodeGrant, error) {
	if !s.isAdmin(admin) {
		return nil, ErrNotAdmin
	}
	top, err := lookupPath(ctx, s.db, p)
	if err != nil {
		return nil, err
	}
	// Start at the folders that hold a grant and walk up to top. The number
	// of grants is small, the folder below top can hold a whole home. A chain
	// that passes a deleted folder is in the Trash and ends there.
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE up(start, id, parent_id) AS (
			SELECT id, id, parent_id FROM studio_ws_nodes
			WHERE kind = 'dir' AND deleted = 0 AND id <> ? AND id IN (SELECT node_id FROM studio_ws_grants)
			UNION ALL
			SELECT up.start, n.id, n.parent_id FROM up JOIN studio_ws_nodes n ON n.id = up.parent_id
			WHERE n.deleted = 0 AND up.id <> ?)
		SELECT g.node_id, g.principal, g.mode, pg.principal IS NOT NULL FROM up
		JOIN studio_ws_grants g ON g.node_id = up.start
		LEFT JOIN studio_ws_page_grants pg ON pg.principal = g.principal AND pg.node_id = g.node_id
		WHERE up.id = ?`, top.id, top.id, top.id)
	if err != nil {
		return nil, err
	}
	var out []NodeGrant
	for rows.Next() {
		var g NodeGrant
		var m int
		if err := rows.Scan(&g.NodeID, &g.Principal, &m, &g.Page); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if g.Mode = ModeFromStored(m); g.Mode == ModeNone {
			continue
		}
		out = append(out, g)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Path, err = pathOf(ctx, s.db, out[i].NodeID); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b NodeGrant) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Principal, b.Principal)
	})
	return out, nil
}
