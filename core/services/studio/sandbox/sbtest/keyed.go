package sbtest

import (
	"context"

	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// KeyedStore is a store that can name the content of its views
// (sandbox.ViewKeyer), as the host of an add-on does, so a backend can be run
// with shared trees.
type KeyedStore struct {
	workspace.DeltaStore
}

var _ sandbox.ViewKeyer = KeyedStore{}

// Keyed returns st, which must list changes by path, with view keys.
func Keyed(st workspace.Store) KeyedStore { return KeyedStore{st.(workspace.DeltaStore)} }

// ViewKey implements sandbox.ViewKeyer.
func (KeyedStore) ViewKey(_ context.Context, v workspace.View) (string, error) {
	return workspace.ViewKey(v), nil
}

// MaterializeKeyed implements sandbox.ViewKeyer.
func (s KeyedStore) MaterializeKeyed(ctx context.Context, v workspace.View, dir string) (int64, string, error) {
	rev, err := s.Materialize(ctx, v, dir)
	return rev, workspace.ViewKey(v), err
}

// Synced implements sandbox.Syncer for a store that tracks it.
func (s KeyedStore) Synced(rev int64) {
	if sy, ok := s.DeltaStore.(sandbox.Syncer); ok {
		sy.Synced(rev)
	}
}

// Sharing returns b with every store wrapped in Keyed, so that RunBackendSuite
// runs the backend with shared trees. The backend must have sharing turned on.
func Sharing(b sandbox.Backend) sandbox.Backend { return sharing{b} }

type sharing struct{ sandbox.Backend }

func (s sharing) Create(ctx context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	spec.Store = Keyed(spec.Store)
	return s.Backend.Create(ctx, spec)
}

func (s sharing) Resume(ctx context.Context, ref sandbox.SnapshotRef, env sandbox.Env) (sandbox.Sandbox, error) {
	env.Store = Keyed(env.Store)
	return s.Backend.Resume(ctx, ref, env)
}

// Skips implements Skipper for a backend that does.
func (s sharing) Skips(feature string) bool {
	sk, ok := s.Backend.(Skipper)
	return ok && sk.Skips(feature)
}

// Close closes a backend that can be closed.
func (s sharing) Close() error {
	if c, ok := s.Backend.(interface{ Close() error }); ok {
		return c.Close()
	}
	return nil
}
