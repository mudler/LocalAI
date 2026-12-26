package p2psharing

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/mudler/LocalAI/core/services/p2pshare"
)

// FolderKind shares a folder of the data path, read-only, through a
// p2pshare.Manager. The manager checks the folder (inside the data path, no
// secrets, no symlink out) and serves the tree; the Center decides who may
// open it. Ref is the folder as the manager keeps it.
type FolderKind struct {
	Mgr *p2pshare.Manager
}

// Kind implements ShareKind.
func (FolderKind) Kind() Kind { return KindFolder }

// Validate implements ShareKind. On a new share Ref is the folder path; the
// manager keeps its own record, and Ref becomes that record's ID.
func (k FolderKind) Validate(_ context.Context, s *Share) error {
	if s.Access == "" {
		s.Access = AccessRead
	}
	if s.Access != AccessRead {
		return invalid("a folder is shared read-only")
	}
	if _, ok := k.Mgr.Get(s.Ref); ok {
		return nil // an existing share that is being changed
	}
	name := s.Name
	if name == "" {
		name = path.Base(strings.TrimRight(strings.ReplaceAll(s.Ref, "\\", "/"), "/"))
	}
	req := p2pshare.CreateRequest{Name: name, Path: s.Ref, Access: p2pshare.AccessRead}
	ms, err := k.Mgr.Create(req, s.Owner)
	if errors.Is(err, p2pshare.ErrConflict) {
		// The center keeps the names of its own shares unique; the manager
		// also holds the names of an older version.
		req.Name = name + " (" + s.ID[:8] + ")"
		ms, err = k.Mgr.Create(req, s.Owner)
	}
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	s.Ref = ms.ID
	if s.Name == "" {
		s.Name = name
	}
	return nil
}

// Visible implements ShareKind.
func (k FolderKind) Visible(_ context.Context, s Share) bool {
	_, ok := k.Mgr.Get(s.Ref)
	return ok
}

// Describe implements ShareKind.
func (k FolderKind) Describe(_ context.Context, s Share) Description {
	return Description{
		Title:   s.Name,
		Summary: "Read-only folder",
		Ops:     []OpSpec{{Name: "read", Access: AccessRead}},
	}
}

// Serve implements ShareKind: one request of the p2pshare protocol on the
// call's stream (list, stat or read).
func (k FolderKind) Serve(_ context.Context, c *Call) error {
	tree, err := k.Mgr.Tree(c.Share.Ref)
	if err != nil {
		return err
	}
	p2pshare.ServeTree(c.Conn, tree)
	return nil
}

// Revoke implements ShareKind.
func (k FolderKind) Revoke(_ context.Context, s Share) { _ = k.Mgr.Delete(s.Ref) }
