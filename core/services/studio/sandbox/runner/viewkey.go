package runner

import (
	"context"
	"errors"

	"github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// The tracker passes the view keys of its store on, so that sandboxes made
// through the runner may share trees.
var _ sandbox.ViewKeyer = (*tracker)(nil)

var errNoViewKeys = errors.New("runner: the store does not name the content of views")

// ViewKey asks the store for the key of v.
func (t *tracker) ViewKey(ctx context.Context, v workspace.View) (string, error) {
	k, ok := t.Store.(sandbox.ViewKeyer)
	if !ok {
		return "", errNoViewKeys
	}
	return k.ViewKey(ctx, v)
}

// MaterializeKeyed builds a shared tree. The tree is not the sandbox's own, so
// the revision the sandbox is at does not move: the backend says it with
// Synced once the sandbox has its files.
func (t *tracker) MaterializeKeyed(ctx context.Context, v workspace.View, dir string) (int64, string, error) {
	k, ok := t.Store.(sandbox.ViewKeyer)
	if !ok {
		return 0, "", errNoViewKeys
	}
	return k.MaterializeKeyed(ctx, v, dir)
}
