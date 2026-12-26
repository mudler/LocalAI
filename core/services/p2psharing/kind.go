package p2psharing

import (
	"context"
	"encoding/json"
	"net"
	"sync"
)

// Call is one opened operation: the share, the peer, and the connection that
// carries the kind's own protocol after the header.
type Call struct {
	ID    string
	Share Share
	Peer  string
	// Op is the operation of the kind ("list", "chat").
	Op     string
	Params json.RawMessage
	Conn   net.Conn
}

// ShareKind is one kind of shared resource. The Center asks a kind to check a
// share, to say whether it can still be offered, to describe it, to serve one
// call and to clean up when the share ends. It never asks a kind who may open
// a share: that is Authorize, in one place.
type ShareKind interface {
	// Kind is the kind this implementation serves.
	Kind() Kind
	// Validate checks and normalises a share that is being made or changed:
	// the resource must exist and be offerable, the access allowed, the
	// params well formed. It may rewrite Ref, Name, Access and Params.
	Validate(ctx context.Context, s *Share) error
	// Visible says whether the share can be offered now: the folder, the
	// agent or the collection may have gone since the share was made.
	Visible(ctx context.Context, s Share) bool
	// Describe says what a peer sees of the share, and which operations it
	// may open.
	Describe(ctx context.Context, s Share) Description
	// Serve answers one call. The Center has authorized the peer and closes
	// Conn when Serve returns. A cancelled ctx means the share, the peer or
	// the audience lost its right: stop at once.
	Serve(ctx context.Context, c *Call) error
	// Revoke is told that the share ended (deleted, or revoked). The kind
	// frees what it holds for it: a lent worker deregisters and drains.
	Revoke(ctx context.Context, s Share)
}

// Registry holds the kinds.
type Registry struct {
	mu    sync.RWMutex
	kinds map[Kind]ShareKind
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{kinds: map[Kind]ShareKind{}} }

// Register adds a kind; a second registration of the same kind replaces it.
func (r *Registry) Register(k ShareKind) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.kinds[k.Kind()] = k
}

// Get returns the kind, if registered.
func (r *Registry) Get(k Kind) (ShareKind, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.kinds[k]
	return v, ok
}

// Kinds lists the registered kinds.
func (r *Registry) Kinds() []Kind {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Kind, 0, len(r.kinds))
	for k := range r.kinds {
		out = append(out, k)
	}
	return out
}
