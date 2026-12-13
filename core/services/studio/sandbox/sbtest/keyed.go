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
