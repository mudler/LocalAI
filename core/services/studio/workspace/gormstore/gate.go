package gormstore

import (
	. "github.com/mudler/LocalAI/core/services/studio/workspace"

	"context"
	"errors"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/mudler/xlog"
)

// The gate (Options.Gate) hides children of one folder per principal. Access
// below the folder is monotone everywhere else in the store: what reads a
// folder reads all of it. So every place that walks down from a folder that
// may hold the gated folder asks here too: access (one node), List (the
// children), View (the Shown mark) and MaterializeRoot (the tree).
//
// The gate may read another database, or the same one: in-memory SQLite has a
// pool of one connection. It is never asked while a transaction of this store
// is open. A check inside a transaction takes the answers the caller read
// before it began (withGateAnswers), and without them hides every child.

// gateAnswers are the gate's answers for one principal, read before a
// transaction.
type gateAnswers struct {
	principal string
	shown     map[string]bool
}

type gateAnswersKey struct{}

// withGateAnswers gives the checks of a transaction the gate's answers.
func withGateAnswers(ctx context.Context, principal string, shown map[string]bool) context.Context {
	return context.WithValue(ctx, gateAnswersKey{}, gateAnswers{principal: principal, shown: shown})
}

// gated reports whether the gate applies to the actor at all.
func (s *Workspace) gated(a Actor) bool {
	return s.gate != nil && (s.admin == "" || a.Principal != s.admin)
}

// allowed asks the gate about one child. A gate that cannot answer hides it.
// Never call it while a transaction holds a connection (see allowedIn).
func (s *Workspace) allowed(ctx context.Context, a Actor, child string) bool {
	if !s.gated(a) {
		return true
	}
	ok, err := s.gate.Allow(ctx, a.Principal, child)
	if err != nil {
		xlog.Warn("workspace: the gate of a folder cannot answer; its children are hidden", "folder", s.gate.Folder, "error", err)
		return false
	}
	return ok
}

// allowedIn is allowed for a check that runs on q: inside a transaction it
// uses the answers in ctx and hides the child without them.
func (s *Workspace) allowedIn(ctx context.Context, q querier, a Actor, child string) bool {
	if _, inTx := q.(*tx); !inTx {
		return s.allowed(ctx, a, child)
	}
	if !s.gated(a) {
		return true
	}
	got, ok := ctx.Value(gateAnswersKey{}).(gateAnswers)
	return ok && got.principal == a.Principal && got.shown[child]
}

// isGateFolder reports whether the path segments segs name the gated folder.
func (s *Workspace) isGateFolder(segs []string) bool {
	if len(segs) != len(s.gateSegs) {
		return false
	}
	for i := range segs {
		if foldName(segs[i]) != foldName(s.gateSegs[i]) {
			return false
		}
	}
	return true
}

// mayBeGateFolder is a cheap test, before any query, of whether the folder
// named name could be the gated folder.
func (s *Workspace) mayBeGateFolder(name string) bool {
	return s.gate != nil && foldName(name) == foldName(s.gateSegs[len(s.gateSegs)-1])
}

// grantAndChild returns the highest grant of the actor on id or a folder
// above it, as grantMode does, and, for a gated actor, the stored name of the
// child of the gated folder that is id or holds it ("" when id is not below
// the gated folder). Both come from one walk up the tree, so a node outside
// the gated folder costs the one query that grantMode costs.
func (s *Workspace) grantAndChild(ctx context.Context, q querier, a Actor, id int64) (Mode, string, error) {
	if !s.gated(a) {
		m, err := s.grantMode(ctx, q, a, id)
		return m, "", err
	}
	ps := principals(a)
	args := []any{id}
	for _, p := range ps {
		args = append(args, p)
	}
	rows, err := q.QueryContext(ctx, `WITH RECURSIVE up(id, parent_id, name, depth) AS (
			SELECT id, parent_id, name, 0 FROM studio_ws_nodes WHERE id = ?
			UNION ALL
			SELECT n.id, n.parent_id, n.name, up.depth + 1 FROM studio_ws_nodes n JOIN up ON n.id = up.parent_id)
		SELECT up.name, COALESCE(up.parent_id, 0), COALESCE(MAX(`+grantModeExpr+`), 0)
		FROM up LEFT JOIN studio_ws_grants g ON g.node_id = up.id AND g.principal IN (`+strings.Repeat(",?", len(ps))[1:]+`)
		GROUP BY up.id, up.depth, up.name, up.parent_id
		ORDER BY up.depth DESC`, args...)
	if err != nil {
		return ModeNone, "", err
	}
	defer func() { _ = rows.Close() }()
	m := ModeNone
	var segs []string // the path of id, from the root down
	for rows.Next() {
		var name string
		var parent, mode int64
		if err := rows.Scan(&name, &parent, &mode); err != nil {
			return ModeNone, "", err
		}
		m = max(m, Mode(mode))
		if parent != 0 {
			segs = append(segs, name)
		}
	}
	if err := rows.Err(); err != nil {
		return ModeNone, "", err
	}
	child := ""
	if n := len(s.gateSegs); len(segs) > n && s.isGateFolder(segs[:n]) {
		child = segs[n]
	}
	return m, child, nil
}

// gateID returns the node of the gated folder, or 0 when there is no gate or
// no such folder yet.
func (s *Workspace) gateID(ctx context.Context, q querier) (int64, error) {
	if s.gate == nil {
		return 0, nil
	}
	n, err := lookupPath(ctx, q, s.gate.Folder)
	if errors.Is(err, ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return n.id, nil
}

// relatesToGate reports whether the folder node id holds the gated folder gid
// or lies inside it, so a tree read from it depends on the gate. It compares
// nodes, not the mount path, so a case variant or a stale path of the mount
// still counts. It runs on s.db, never in a transaction.
func (s *Workspace) relatesToGate(ctx context.Context, gid, id int64) (bool, error) {
	if gid == 0 {
		return false, nil
	}
	up, err := ancestors(ctx, s.db, gid)
	if err != nil {
		return false, err
	}
	if slices.Contains(up, id) {
		return true, nil
	}
	up, err = ancestors(ctx, s.db, id)
	if err != nil {
		return false, err
	}
	return slices.Contains(up, gid), nil
}

// historyHidesChild reports whether the gate hides the child that an
// operation at historical path p names, when its parent is the gated folder
// node. Only the node counts: an operation recorded before the folder was
// renamed has another path but the same parent. It runs on s.db, never in a
// transaction.
func (s *Workspace) historyHidesChild(ctx context.Context, a Actor, parent int64, p string) (bool, error) {
	if !s.gated(a) {
		return false, nil
	}
	gid, err := s.gateID(ctx, s.db)
	if err != nil || gid != parent {
		return false, err
	}
	return !s.allowed(ctx, a, path.Base(p)), nil
}

// shownChildren returns the children of the gated folder that the actor sees,
// read on s.db before any transaction. ok is false when the actor is not
// gated or there is no gated folder.
func (s *Workspace) shownChildren(ctx context.Context, a Actor) (gid int64, shown map[string]bool, ok bool, err error) {
	if !s.gated(a) {
		return 0, nil, false, nil
	}
	gid, err = s.gateID(ctx, s.db)
	if err != nil || gid == 0 {
		return 0, nil, false, err
	}
	kids, err := children(ctx, s.db, gid)
	if err != nil {
		return 0, nil, false, err
	}
	shown = map[string]bool{}
	for _, k := range kids {
		if s.allowed(ctx, a, k.name) {
			shown[k.name] = true
		}
	}
	return gid, shown, true, nil
}

// shownMark is Mount.Shown for a mount at path p.
func (s *Workspace) shownMark(ctx context.Context, a Actor, p string) (string, error) {
	if !s.gated(a) || !Within(s.gate.Folder, p) {
		return "", nil
	}
	_, shown, ok, err := s.shownChildren(ctx, a)
	if err != nil || !ok {
		return "", err
	}
	names := make([]string, 0, len(shown))
	for n := range shown {
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names, "/"), nil
}
