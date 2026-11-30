// SPDX-License-Identifier: MIT
package profiles

import (
	"context"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

type waitObserverKey struct{}

// WithImageWait observes only the Resolve using ctx. A nil reading ends the
// wait, even if another caller still waits on the same digest.
func WithImageWait(ctx context.Context, observe func(*contract.ToolProgress)) context.Context {
	return context.WithValue(ctx, waitObserverKey{}, observe)
}
