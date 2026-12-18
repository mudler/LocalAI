package gormstore

import (
	. "github.com/mudler/LocalAI/core/services/studio/workspace"

	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
)

// precheckPut refuses a Put before any bytes are stored, when the actor has
// no write access where the file would go. q is the database, or the open
// transaction when the caller holds one.
func (s *Workspace) precheckPut(ctx context.Context, q querier, a Actor, segs []string) error {
	dir, name := segs[:len(segs)-1], segs[len(segs)-1]
	anc, covered, blocked, err := deepestDir(ctx, q, dir)
	if err != nil {
		return err
	}
	target := anc
	if !blocked && covered == len(dir) {
		if ex, ok, err := childByName(ctx, q, anc.id, name); err != nil {
			return err
		} else if ok {
			target = ex
		}
	}
	return s.needChange(ctx, q, a, target)
}

func (s *Workspace) Put(ctx context.Context, a Actor, p string, r io.Reader, o PutOptions) (Node, error) {
	segs, err := splitPath(p)
	if err != nil {
		return Node{}, err
	}
	if len(segs) == 0 {
		return Node{}, ErrInvalid
	}
	if err := s.precheckPut(ctx, s.db, a, segs); err != nil {
		return Node{}, err
	}
	title := "Upload " + segs[len(segs)-1]
	if o.Title != "" {
		title = o.Title
	}
	// The upload is read before the revision lock is taken, so a slow client
	// cannot hold the lock that every writer and purge shares. The blob only
	// becomes visible inside the lock, where a purge cannot race it.
	st := blob.NewStaging(s.blobs)
	defer st.Close()
	sum, size, err := st.Put(ctx, r, s.limit(o.MaxSize))
	if err != nil {
		return Node{}, err
	}
	if err := st.Flush(); err != nil {
		return Node{}, err
	}
	w, err := s.beginWrite(ctx, a, title, ChangeUpload)
	if err != nil {
		return Node{}, err
	}
	defer w.rollback()
	if err := st.Publish(ctx); err != nil {
		return Node{}, err
	}
	n, asked, err := w.put(segs, sum, size, o)
	if err != nil {
		return Node{}, err
	}
	node, err := s.toNode(ctx, w.tx, n)
	if err != nil {
		return Node{}, err
	}
	if _, err := w.commit(); err != nil {
		if errors.Is(err, ErrCommitted) {
			return node, err // the write is durable
		}
		return Node{}, err
	}
	node.ConflictOf = asked
	return node, nil
}

func (s *Workspace) Mkdir(ctx context.Context, a Actor, p string) (Node, error) {
	segs, err := splitPath(p)
	if err != nil {
		return Node{}, err
	}
	title := "Create folder /"
	if len(segs) > 0 {
		title = "Create folder " + segs[len(segs)-1]
	}
	w, err := s.beginWrite(ctx, a, title, s.kindFor(a))
	if err != nil {
		return Node{}, err
	}
	defer w.rollback()
	n, err := w.mkdir(segs)
	if err != nil {
		return Node{}, err
	}
	node, err := s.toNode(ctx, w.tx, n)
	if err != nil {
		return Node{}, err
	}
	if _, err := w.commit(); err != nil {
		if errors.Is(err, ErrCommitted) {
			return node, err // the write is durable
		}
		return Node{}, err
	}
	return node, nil
}

func (s *Workspace) Open(ctx context.Context, a Actor, p string) (io.ReadSeekCloser, Node, error) {
	n, err := s.find(ctx, s.db, a, p, ModeRead)
	if err != nil {
		return nil, Node{}, err
	}
	if n.kind != KindFile {
		return nil, Node{}, ErrInvalid
	}
	node, err := s.toNode(ctx, s.db, n)
	if err != nil {
		return nil, Node{}, err
	}
	f, err := s.blobs.Open(ctx, n.blob)
	if err != nil {
		return nil, Node{}, err
	}
	return f, node, nil
}

func (s *Workspace) Stat(ctx context.Context, a Actor, p string) (Node, error) {
	n, err := s.find(ctx, s.db, a, p, ModeRead)
	if err != nil {
		return Node{}, err
	}
	return s.toNode(ctx, s.db, n)
}

func (s *Workspace) NodeByID(ctx context.Context, a Actor, id int64) (Node, error) {
	if err := CheckFence(a); err != nil {
		return Node{}, err
	}
	if id <= 0 {
		return Node{}, ErrNotFound
	}
	ancs, live, err := liveAncestors(ctx, s.db, id)
	if err != nil {
		return Node{}, err
	}
	if len(ancs) == 0 {
		return Node{}, ErrNotFound
	}
	for _, anc := range ancs {
		if !live[anc] {
			return Node{}, ErrNotFound
		}
	}
	m, err := s.access(ctx, s.db, a, id)
	if err != nil {
		return Node{}, err
	}
	if m < ModeRead {
		return Node{}, ErrNotFound
	}
	n, err := getNode(ctx, s.db, id)
	if err != nil {
		return Node{}, err
	}
	return s.toNode(ctx, s.db, n)
}

func (s *Workspace) List(ctx context.Context, a Actor, p string) ([]Node, error) {
	n, err := s.find(ctx, s.db, a, p, ModeRead)
	if err != nil {
		return nil, err
	}
	if n.kind != KindDir {
		return nil, ErrInvalid
	}
	kids, err := children(ctx, s.db, n.id)
	if err != nil {
		return nil, err
	}
	if !s.gated(a) || !s.mayBeGateFolder(n.name) {
		// Not the gated folder: no query.
	} else if gid, err := s.gateID(ctx, s.db); err != nil {
		return nil, err
	} else if gid == n.id {
		kids = slices.DeleteFunc(kids, func(k nodeRow) bool { return !s.allowed(ctx, a, k.name) })
	}
	// One path query for the folder, not one for each entry.
	dir, err := pathOf(ctx, s.db, n.id)
	if err != nil {
		return nil, err
	}
	out := make([]Node, 0, len(kids))
	for _, k := range kids {
		out = append(out, k.node(JoinChild(dir, k.name)))
	}
	if err := fillModified(ctx, s.db, out); err != nil {
		return nil, err
	}
	return out, nil
}

// fillModified sets Modified on each node from the change set of its Rev, in
// one query per batch of revisions instead of one per node.
func fillModified(ctx context.Context, q querier, nodes []Node) error {
	idx := map[int64][]int{}
	revs := make([]any, 0, len(nodes))
	for i, n := range nodes {
		if _, seen := idx[n.Rev]; !seen {
			revs = append(revs, n.Rev)
		}
		idx[n.Rev] = append(idx[n.Rev], i)
	}
	const batch = 500
	for start := 0; start < len(revs); start += batch {
		part := revs[start:min(start+batch, len(revs))]
		rows, err := q.QueryContext(ctx, `SELECT rev, created_at FROM studio_ws_changesets WHERE rev IN (?`+strings.Repeat(", ?", len(part)-1)+`)`, part...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var rev, ms int64
			if err := rows.Scan(&rev, &ms); err != nil {
				_ = rows.Close()
				return err
			}
			for _, i := range idx[rev] {
				nodes[i].Modified = time.UnixMilli(ms).UTC()
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}
