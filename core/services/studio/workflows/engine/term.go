package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"

	"github.com/mudler/LocalAI/core/services/studio/workflows"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
)

// term is one leadership term of this frontend: the steps it runs, the
// results they gave, and what it read from the store. A new term starts
// empty, so a step that was running in an earlier term counts as
// interrupted.
type term struct {
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu       sync.Mutex // guards inflight and results
	inflight map[attemptKey]context.CancelFunc
	results  []result

	// Used by the pass only (under Engine.mu).
	plans     map[planKey]*plan
	sigAfter  map[string]int64
	signals   map[string][]pendingSignal
	approvals map[string]workflows.Approval // answered ones, which never change
}

type attemptKey struct {
	run, step     string
	item, attempt int
}

type planKey struct {
	id      string
	version int
}

type result struct {
	key attemptKey
	res node.Result
	err error
}

type pendingSignal struct {
	seq  int64
	step string
	item int
	sig  node.Signal
}

// errStopped is the end of a step whose run stopped, or whose term ended.
var errStopped = errors.New("workflows: the step was stopped")

func newTerm() *term {
	ctx, cancel := context.WithCancel(context.Background())
	return &term{ctx: ctx, cancel: cancel, inflight: map[attemptKey]context.CancelFunc{},
		plans: map[planKey]*plan{}, sigAfter: map[string]int64{}, signals: map[string][]pendingSignal{},
		approvals: map[string]workflows.Approval{}}
}

func (t *term) stop() {
	t.mu.Lock()
	for _, c := range t.inflight {
		c()
	}
	t.mu.Unlock()
	t.cancel()
}

func (t *term) push(r result) {
	t.mu.Lock()
	t.results = append(t.results, r)
	t.mu.Unlock()
}

func (t *term) take() []result {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := t.results
	t.results = nil
	return out
}

func (t *term) putBack(rs []result) {
	if len(rs) == 0 {
		return
	}
	t.mu.Lock()
	t.results = append(rs, t.results...)
	t.mu.Unlock()
}

func (t *term) add(k attemptKey, cancel context.CancelFunc) {
	t.mu.Lock()
	t.inflight[k] = cancel
	t.mu.Unlock()
}

func (t *term) done(k attemptKey) {
	t.mu.Lock()
	delete(t.inflight, k)
	t.mu.Unlock()
}

func (t *term) running(k attemptKey) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.inflight[k]
	return ok
}

// count gives the steps that run for a run, and for one step of it.
func (t *term) count(runID, stepID string) (run, step int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k := range t.inflight {
		if k.run == runID {
			run++
			if k.step == stepID {
				step++
			}
		}
	}
	return run, step
}

func (t *term) cancelRun(runID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, c := range t.inflight {
		if k.run == runID {
			c()
		}
	}
}

func (t *term) cancelExcept(active map[string]bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, c := range t.inflight {
		if !active[k.run] {
			c()
		}
	}
}

func (e *Engine) dropTerm() {
	e.mu.Lock()
	t := e.term
	e.term = nil
	e.mu.Unlock()
	if t != nil {
		t.stop()
	}
}

// WaitApproval is the Reason of the Wait of a step that waits for its
// approval.
const WaitApproval = "approval"

type approvalWait struct {
	Approval string `json:"approval"`
}

// approvalID is the id of the approval of a step of a run: the same for
// every try to create it.
func approvalID(runID, stepID string) string {
	sum := sha256.Sum256([]byte(runID + "\x00" + stepID))
	return "apr_" + hex.EncodeToString(sum[:12])
}

// approvalOf gives the approval a step record waits for, or waited for.
func approvalOf(sr workflows.StepRun) string {
	if sr.Item != workflows.StepRecord || len(sr.Wait) == 0 {
		return ""
	}
	var w node.Wait
	if json.Unmarshal(sr.Wait, &w) != nil || w.Reason != WaitApproval {
		return ""
	}
	var d approvalWait
	if json.Unmarshal(w.Data, &d) != nil {
		return ""
	}
	return d.Approval
}
