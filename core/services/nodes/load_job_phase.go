package nodes

import (
	"context"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/workerctl"
)

// loadPhaseReporter carries the current phase of a cold load from the code that
// performs it back to the job runner's heartbeat, without threading a job
// handle through every scheduling function.
//
// It rides on the context the same way the cold-load deadline does (see
// load_deadline.go), so the single-host paths and every test that constructs a
// router directly stay untouched: with no reporter on the context, the report
// calls are no-ops.
type loadPhaseReporter struct {
	mu           sync.Mutex
	state        string
	nodeID       string
	nodeName     string
	replicaIndex int
	// address is the backend's gRPC address, known once the install replied.
	address string
	// legacyWorker is set when the node's worker does not track operations.
	legacyWorker bool
	// phaseStarted and phaseBudget describe the running phase: when its clock
	// started and how long it may go without progress.
	phaseStarted time.Time
	phaseBudget  time.Duration
	// weightsRead is the worker's hint that the backend read its weights
	// (see workerctl.OperationProgress). Informational only.
	weightsRead bool
	// loadProgress is the backend's own load progress (0 to 1) in the loading
	// phase, valid when loadReported.
	loadProgress float64
	loadReported bool
	// deadline is the cold-load hold of this load, so the backend's load
	// progress can extend the loading phase. nil without a hold.
	deadline *loadDeadline
}

type loadPhaseKey struct{}

func newLoadPhaseReporter() *loadPhaseReporter {
	return &loadPhaseReporter{state: LoadJobStatePending}
}

func withLoadPhaseReporter(ctx context.Context, p *loadPhaseReporter) context.Context {
	return context.WithValue(ctx, loadPhaseKey{}, p)
}

// snapshot returns the phase as a job update. Byte counts are filled in by the
// caller from the staging tracker.
func (p *loadPhaseReporter) snapshot() LoadJobUpdate {
	p.mu.Lock()
	defer p.mu.Unlock()
	return LoadJobUpdate{
		State:          p.state,
		NodeID:         p.nodeID,
		NodeName:       p.nodeName,
		ReplicaIndex:   p.replicaIndex,
		LegacyWorker:   p.legacyWorker,
		PhaseStartedAt: p.phaseStarted,
		PhaseBudget:    p.phaseBudget,
		WeightsRead:    p.weightsRead,
		LoadProgress:   p.loadPercent(),
	}
}

func (p *loadPhaseReporter) set(state string, node *BackendNode, replicaIndex int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if state != p.state {
		p.phaseStarted = time.Now()
		p.phaseBudget = 0
		p.weightsRead = false
		p.loadReported, p.loadProgress = false, 0
	}
	p.state = state
	if node != nil {
		p.nodeID, p.nodeName, p.replicaIndex = node.ID, node.Name, replicaIndex
	}
}

// reportLoadPhase records which phase of a cold load is running, so a waiting
// request can be told "staging to nvidia-thor" rather than nothing at all. A
// context without a reporter (non-distributed loads, reconciler scale-ups,
// tests) is a no-op.
func reportLoadPhase(ctx context.Context, state string, node *BackendNode, replicaIndex int) {
	if p, ok := ctx.Value(loadPhaseKey{}).(*loadPhaseReporter); ok {
		p.set(state, node, replicaIndex)
	}
}

// enterLoadPhase starts a phase of a cold load: it records the phase for the
// job row and restarts the cold-load hold with the phase's budget. A
// non-positive budget selects the staging stall window (see
// loadDeadline.EnterPhase). Contexts without a reporter or a hold are no-ops
// for that part.
func enterLoadPhase(ctx context.Context, state string, node *BackendNode, replicaIndex int, budget time.Duration) {
	reportLoadPhase(ctx, state, node, replicaIndex)
	started, effective := time.Now(), budget
	ld := loadDeadlineFrom(ctx)
	if ld != nil {
		ld.EnterPhase(state, budget)
		_, started, effective = ld.Phase()
	}
	if p, ok := ctx.Value(loadPhaseKey{}).(*loadPhaseReporter); ok {
		p.mu.Lock()
		p.phaseStarted, p.phaseBudget = started, effective
		if ld != nil {
			p.deadline = ld
		}
		p.mu.Unlock()
	}
}

// workerProgress records what the worker saw of the load in its renew reply.
// The I/O hint only describes the load; it never moves a deadline.
//
// The backend's load progress is different: it is the backend's own measure
// of its load, so an advance counts as progress of the loading phase and
// pushes its deadline out by the phase budget. A value that does not advance
// moves nothing, so a load stuck at one value still times out. The first value
// is the baseline: it counts as an advance only above 0%, or a backend that
// reports 0% once would extend the phase without doing anything.
func (p *loadPhaseReporter) workerProgress(wp workerctl.OperationProgress) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state != LoadJobStateLoading {
		return
	}
	p.weightsRead = wp.WeightsRead
	if wp.LoadProgress == nil {
		return
	}
	v := min(max(*wp.LoadProgress, 0), 1)
	// loadProgress is 0 before the first report, so the first value is
	// compared with 0.
	if p.loadReported && v <= p.loadProgress {
		return
	}
	advanced := v > p.loadProgress
	p.loadReported, p.loadProgress = true, v
	if advanced && p.deadline != nil {
		p.deadline.Observe()
	}
}

// loadPercent is the backend's load progress in percent, or nil when it
// reports none.
func (p *loadPhaseReporter) loadPercent() *float64 {
	if !p.loadReported {
		return nil
	}
	v := p.loadProgress * 100
	return &v
}

// placement returns where the load runs, once a node was chosen.
func (p *loadPhaseReporter) placement() (nodeID string, replicaIndex int, legacyWorker bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.nodeID, p.replicaIndex, p.legacyWorker
}

func (p *loadPhaseReporter) backendAddress() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.address
}

// reportLoadAddress records the backend address of the load, for a stop of a
// worker that cannot name operations.
func reportLoadAddress(ctx context.Context, addr string) {
	if p, ok := ctx.Value(loadPhaseKey{}).(*loadPhaseReporter); ok {
		p.mu.Lock()
		p.address = addr
		p.mu.Unlock()
	}
}

// markLegacyWorker records that the load's worker cannot confirm a stop.
func markLegacyWorker(ctx context.Context) {
	if p, ok := ctx.Value(loadPhaseKey{}).(*loadPhaseReporter); ok {
		p.mu.Lock()
		p.legacyWorker = true
		p.mu.Unlock()
	}
}
