package nodes

import (
	"context"
	"time"

	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

// Telemetry returns the in-memory telemetry of the nodes of this frontend.
//
// This is per-instance state on purpose: a heartbeat reaches one frontend, and
// a request is measured by the frontend that serves it, so each frontend shows
// what it saw itself. Nothing is written to the database. After a restart the
// readings start empty.
func (r *NodeRegistry) Telemetry() *hosttelemetry.Hub {
	r.telemetryOnce.Do(func() {
		if r.telemetryHub == nil {
			r.telemetryHub = hosttelemetry.New()
		}
	})
	return r.telemetryHub
}

// recordTelemetry keeps the GPU reading of a heartbeat and adds a history
// point when one is due. A beat without telemetry changes no reading.
func (r *NodeRegistry) recordTelemetry(nodeID string, update *HeartbeatUpdate, vramUsedPercent *float64) {
	hub := r.Telemetry()
	if update != nil && update.HasGPUTelemetry() {
		hub.SetGPU(nodeID, hosttelemetry.GPU{
			UtilizationPercent: update.GPUUtilizationPercent,
			PowerWatts:         update.PowerWatts,
			TemperatureC:       update.GPUTemperatureC,
		})
	}
	hub.Tick(nodeID, vramUsedPercent)
}

// RecordInference adds one finished request to the telemetry of a node. The
// request tracker calls it with the measurement of the replies of the backend.
func (r *NodeRegistry) RecordInference(nodeID, modelName string, s hosttelemetry.Sample) {
	r.Telemetry().Record(nodeID, modelName, s)
}

// InferenceRecorder is the optional part of an InFlightTracker that receives
// the measurement of each finished request.
type InferenceRecorder interface {
	RecordInference(nodeID, modelName string, s hosttelemetry.Sample)
}

// fillModelRates sets the generation rate of each model row from the reading
// of its node.
func (r *NodeRegistry) fillModelRates(models []NodeModel) {
	hub := r.Telemetry()
	for i := range models {
		models[i].TokensPerSecond = hub.ModelTokensPerSecond(models[i].NodeID, models[i].ModelName)
	}
}

// TelemetrySummary adds up the telemetry of the healthy nodes.
func (r *NodeRegistry) TelemetrySummary(ctx context.Context) (hosttelemetry.Summary, error) {
	list, err := r.List(ctx)
	if err != nil {
		return hosttelemetry.Summary{}, err
	}
	ids := make([]string, 0, len(list))
	for _, n := range list {
		if n.Status == StatusHealthy {
			ids = append(ids, n.ID)
		}
	}
	return r.Telemetry().Summarize(ids), nil
}

// measure observes one inference request of a tracked client. It does nothing
// when the tracker cannot record, so a test double that only counts is
// unaffected.
type measure struct {
	rec       InferenceRecorder
	nodeID    string
	modelName string
	obs       *hosttelemetry.Observer
}

func (m *measure) reply(r *pb.Reply, streamed bool) {
	if m.obs != nil {
		m.obs.Reply(r, streamed, time.Now())
	}
}

// done records the request. Call it only for a request that succeeded.
func (m *measure) done() {
	if m.obs == nil {
		return
	}
	if s, ok := m.obs.Finish(time.Now()); ok {
		m.rec.RecordInference(m.nodeID, m.modelName, s)
	}
}
