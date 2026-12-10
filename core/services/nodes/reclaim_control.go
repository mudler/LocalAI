// SPDX-License-Identifier: MIT
package nodes

import (
	"context"
	"time"

	"github.com/mudler/LocalAI/core/services/workerctl"
)

// ReclaimControl sends the storage reclaim verbs to one worker. A worker that
// does not serve them reads as ErrNoRoute, like the prompt cache verbs.
type ReclaimControl interface {
	ReclaimStatus(ctx context.Context, nodeID string, req workerctl.ReclaimStatusRequest, timeout time.Duration) (*workerctl.ReclaimStatusReply, error)
	ReclaimRun(ctx context.Context, nodeID string, req workerctl.ReclaimRunRequest, timeout time.Duration) (*workerctl.ReclaimRunReply, error)
}

var _ ReclaimControl = (*nodeControl)(nil)

// ReclaimStatus sends reclaim.status over the link of the carrier.
func (a *nodeControl) ReclaimStatus(ctx context.Context, nodeID string, req workerctl.ReclaimStatusRequest, timeout time.Duration) (*workerctl.ReclaimStatusReply, error) {
	return boundedCall[workerctl.ReclaimStatusRequest, workerctl.ReclaimStatusReply](ctx, a.link, nodeID, workerctl.VerbReclaimStatus, req, timeout)
}

// ReclaimRun sends reclaim.run over the link of the carrier.
func (a *nodeControl) ReclaimRun(ctx context.Context, nodeID string, req workerctl.ReclaimRunRequest, timeout time.Duration) (*workerctl.ReclaimRunReply, error) {
	return boundedCall[workerctl.ReclaimRunRequest, workerctl.ReclaimRunReply](ctx, a.link, nodeID, workerctl.VerbReclaimRun, req, timeout)
}
