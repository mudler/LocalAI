package sandbox

import (
	"context"

	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// ViewKeyer is implemented by a store whose holder can name the content of a
// view (workspace.ViewKey), so that sandboxes of the same content may share
// one materialized tree. A backend that shares trees uses it; with a store
// that is not one, or an error, the sandbox gets a tree of its own.
//
// The key must come from the side that resolves the access of the view. A
// sandbox must not compute it from the view it holds, which names what was
// asked for and not what the access grants.
type ViewKeyer interface {
	// ViewKey names the content of v.
	ViewKey(ctx context.Context, v workspace.View) (string, error)
	// MaterializeKeyed is Materialize that also returns the key of what it
	// built. A tree is filed under a key only when the two keys are equal: the
	// access may have changed in between.
	MaterializeKeyed(ctx context.Context, v workspace.View, dir string) (rev int64, key string, err error)
}
