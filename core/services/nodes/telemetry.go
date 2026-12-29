package nodes

import (
	"context"
	"time"

	"github.com/mudler/LocalAI/core/services/hosthistory"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	"github.com/mudler/LocalAI/core/services/messaging"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
)

// Telemetry returns the in-memory telemetry of the nodes.
//
// A heartbeat reaches one frontend, and a request is measured by the frontend
// that serves it, so each frontend broadcasts what it observes and applies what
// the others observed (see StartTelemetrySync). After a restart the readings of
// a frontend start empty. The stored history is written from this Hub, see
// History.
func (r *NodeRegistry) Telemetry() *hosttelemetry.Hub {
	r.telemetryOnce.Do(func() {
		if r.telemetryHub == nil {
			r.telemetryHub = hosttelemetry.New()
		}
	})
	return r.telemetryHub
}

// History reads the history of the nodes: the stored one when SetHistory gave
// it, else the last hour in memory.
func (r *NodeRegistry) History() *hosthistory.Service {
	if s := r.history.Load(); s != nil {
		return s
	}
	return hosthistory.NewService(r.Telemetry(), nil, nil)
}

// SetHistory sets the reader of the stored history.
func (r *NodeRegistry) SetHistory(s *hosthistory.Service) { r.history.Store(s) }

// CountThisMachine adds the machine of this process to the totals of the
// nodes, read from hub under hosttelemetry.LocalID. A worker pool runs models
// here too. A distributed frontend is not a worker and must not call it.
func (r *NodeRegistry) CountThisMachine(hub *hosttelemetry.Hub) { r.thisMachine.Store(hub) }

// HistoryWorkers names the registered nodes for the cluster history. Agent
// nodes serve no models and are left out.
func (r *NodeRegistry) HistoryWorkers(ctx context.Context) ([]hosthistory.Worker, error) {
	list, err := r.List(ctx)
	if err != nil {
		return nil, err
	}
	workers := make([]hosthistory.Worker, 0, len(list))
	for _, n := range list {
		if n.NodeType != NodeTypeAgent {
			workers = append(workers, hosthistory.Worker{ID: n.ID, Name: n.Name})
		}
	}
	return workers, nil
}

// recordTelemetry keeps the GPU reading of a heartbeat and marks the node as
// present in its history. A beat without telemetry changes no reading.
func (r *NodeRegistry) recordTelemetry(nodeID string, update *HeartbeatUpdate, vramUsedPercent, ramUsedPercent, load *float64) {
	beat := &messaging.NodeTelemetryHeartbeat{VRAMUsedPercent: vramUsedPercent, RAMUsedPercent: ramUsedPercent, LoadPercent: load}
	if update != nil && update.HasGPUTelemetry() {
		beat.GPUUtilizationPercent = update.GPUUtilizationPercent
		beat.PowerWatts = update.PowerWatts
		beat.GPUTemperatureC = update.GPUTemperatureC
	}
	now := r.Telemetry().Now()
	r.applyBeat(nodeID, beat, now)
	r.shareTelemetry(messaging.NodeTelemetryItem{NodeID: nodeID, Heartbeat: beat}, now)
}

func (r *NodeRegistry) applyBeat(nodeID string, beat *messaging.NodeTelemetryHeartbeat, at time.Time) {
	hub := r.Telemetry()
	hub.SetGPUAt(nodeID, hosttelemetry.GPU{
		UtilizationPercent: beat.GPUUtilizationPercent,
		PowerWatts:         beat.PowerWatts,
		TemperatureC:       beat.GPUTemperatureC,
	}, at)
	hub.TickAt(nodeID, beat.VRAMUsedPercent, at)
	hub.SetRAMAt(nodeID, beat.RAMUsedPercent, at)
}

// RecordInference adds one finished request to the telemetry of a node. The
// request tracker calls it with the measurement of the replies of the backend.
// It never waits for the other frontends.
func (r *NodeRegistry) RecordInference(nodeID, modelName string, s hosttelemetry.Sample) {
	if s.At.IsZero() {
		s.At = r.Telemetry().Now()
	}
	r.Telemetry().Record(nodeID, modelName, s)
	r.shareTelemetry(messaging.NodeTelemetryItem{NodeID: nodeID, Request: &messaging.NodeTelemetryRequest{
		Model:            modelName,
		CompletionTokens: s.CompletionTokens,
		GenDuration:      s.GenDuration,
		PromptTokens:     s.PromptTokens,
		PromptDuration:   s.PromptDuration,
		TTFT:             s.TTFT,
		Untimed:          s.Untimed,
		Span:             s.Span,
		UntimedTokens:    s.UntimedTokens,
	}}, s.At)
}

// InferenceRecorder is the optional part of an InFlightTracker that receives
// the measurement of each finished request.
type InferenceRecorder interface {
	RecordInference(nodeID, modelName string, s hosttelemetry.Sample)
}

// fillModelRates sets the generation rate and the time to first token of each
// model row from the reading of its node.
func (r *NodeRegistry) fillModelRates(models []NodeModel) {
	hub := r.Telemetry()
	for i := range models {
		models[i].Live = hub.Live(models[i].NodeID, models[i].ModelName)
		models[i].TokensPerSecond = hub.ModelTokensPerSecond(models[i].NodeID, models[i].ModelName)
		models[i].TTFTP50Ms = hub.ModelTTFTP50Ms(models[i].NodeID, models[i].ModelName)
	}
}

// TelemetryBatch is the downsampled history of every registered node in one
// answer, for the graphs of the node list.
func (r *NodeRegistry) TelemetryBatch(ctx context.Context, window, step time.Duration) (hosttelemetry.Batch, error) {
	list, err := r.List(ctx)
	if err != nil {
		return hosttelemetry.Batch{}, err
	}
	ids := make([]string, 0, len(list))
	for _, n := range list {
		ids = append(ids, n.ID)
	}
	if local := r.thisMachine.Load(); local != nil {
		return r.Telemetry().BatchWith(ids, local, hosttelemetry.LocalID, window, step), nil
	}
	return r.Telemetry().Batch(ids, window, step), nil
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
	summary := r.Telemetry().Summarize(ids)
	if local := r.thisMachine.Load(); local != nil {
		summary = summary.Add(local.Summarize([]string{hosttelemetry.LocalID}))
	}
	return summary, nil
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

// abandon records that a request that failed had produced output.
func (m *measure) abandon() {
	if m.obs == nil {
		return
	}
	if s, ok := m.obs.Abandon(time.Now()); ok {
		m.rec.RecordInference(m.nodeID, m.modelName, s)
	}
	m.obs = nil
}

// done records the request. Call it only for a request that succeeded.
func (m *measure) done() {
	if m.obs == nil {
		return
	}
	if s, ok := m.obs.Finish(time.Now()); ok {
		m.rec.RecordInference(m.nodeID, m.modelName, s)
	}
	m.obs = nil
}
