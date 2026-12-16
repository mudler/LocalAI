package backend

import (
	"time"

	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	"github.com/mudler/LocalAI/pkg/grpc"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
)

// localMeasure measures one inference request of a model that runs on this
// machine, for the telemetry of the machine. A request that goes to a worker
// node is measured per node by the node registry, so it is skipped here and
// counted once. A nil localMeasure does nothing.
type localMeasure struct {
	model string
	obs   *hosttelemetry.Observer
}

func startLocalMeasure(b grpc.Backend, modelID string, streamed bool) *localMeasure {
	if grpc.IsRemoteNode(b) {
		return nil
	}
	obs := hosttelemetry.Local().ObserveRequest(hosttelemetry.LocalID, modelID, time.Now(), streamed)
	return &localMeasure{model: modelID, obs: obs}
}

// reply returns false for progress-only frames. Even an empty callback can
// change client usage or flush a parser that is still buffering text.
func (m *localMeasure) reply(r *proto.Reply, streamed bool) bool {
	if m != nil && m.obs != nil {
		m.obs.Reply(r, streamed, time.Now())
	}
	return !r.GetProgressOnly()
}

// abandon records that a request that failed had produced output.
func (m *localMeasure) abandon() {
	if m == nil || m.obs == nil {
		return
	}
	if s, ok := m.obs.Abandon(time.Now()); ok {
		hosttelemetry.Local().Record(hosttelemetry.LocalID, m.model, s)
	}
	m.obs = nil
}

// done records the request. Call it only for a request that succeeded.
func (m *localMeasure) done() {
	if m == nil || m.obs == nil {
		return
	}
	if s, ok := m.obs.Finish(time.Now()); ok {
		hosttelemetry.Local().Record(hosttelemetry.LocalID, m.model, s)
	}
	m.obs = nil
}
