package model

import (
	"context"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/pkg/grpc"
)

// HiddenOutputLine is what the server logs, and keeps in the backend logs,
// in place of a line of a backend's output while a request that may not keep
// content runs on it.
const HiddenOutputLine = "[redacted: zero-retention request in progress]"

// hiddenOutputGrace keeps the output hidden for a moment after the request
// ends: the lines it made reach the log a little later.
const hiddenOutputGrace = 2 * time.Second

// hiddenOutput counts, per model, the requests whose backend output must not
// be logged or kept.
type hiddenOutput struct {
	mu    sync.Mutex
	count map[string]int
}

// HideBackendOutput hides the output of the backend of modelID until the
// returned release is called, and for a short grace after it. A backend can
// print what it receives; while a zero-retention request runs, the server
// does not relay those lines to its log or keep them in the backend logs.
// The lines of other requests to the same backend are hidden too: privacy
// wins over the completeness of the logs.
func (ml *ModelLoader) HideBackendOutput(modelID string) (release func()) {
	h := &ml.hiddenOutput
	h.mu.Lock()
	if h.count == nil {
		h.count = map[string]int{}
	}
	h.count[modelID]++
	h.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			time.AfterFunc(hiddenOutputGrace, func() {
				h.mu.Lock()
				defer h.mu.Unlock()
				if h.count[modelID]--; h.count[modelID] <= 0 {
					delete(h.count, modelID)
				}
			})
		})
	}
}

// hideOutputOf is the guard of the calls to the backend of modelID: it hides the
// output while a request that may not leave content runs. It belongs to the
// client and not to the callers, so a new kind of call cannot forget it. The
// context of the call must carry the privacy level of its request.
func (ml *ModelLoader) hideOutputOf(modelID string) grpc.CallGuard {
	return func(ctx context.Context) func() {
		if privacy.Allows(ctx, privacy.StoreContent) {
			return func() {}
		}
		return ml.HideBackendOutput(modelID)
	}
}

// outputLine is the line of a backend's output as the server may log it.
func (ml *ModelLoader) outputLine(modelID, line string) string {
	if ml.outputHidden(modelID) {
		return HiddenOutputLine
	}
	return line
}

// outputHidden reports whether a request hides the output of modelID now.
func (ml *ModelLoader) outputHidden(modelID string) bool {
	h := &ml.hiddenOutput
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.count[modelID] > 0 || ml.backendLogs.OutputHidden(modelID)
}

// maxHideLease bounds a lease, so a server that is gone does not hide the
// output of a worker for long.
const maxHideLease = 5 * time.Minute

// HideOutput hides the output of a process for d, on behalf of holder. A new
// call of the same holder replaces its lease, so a server renews it while a
// request runs, and ends it with a short d.
func (s *BackendLogStore) HideOutput(process, holder string, d time.Duration) {
	s.hiddenMu.Lock()
	defer s.hiddenMu.Unlock()
	if s.hidden == nil {
		s.hidden = map[string]map[string]time.Time{}
	}
	if s.hidden[process] == nil {
		s.hidden[process] = map[string]time.Time{}
	}
	s.hidden[process][holder] = time.Now().Add(min(d, maxHideLease))
}

// OutputHidden reports whether a holder hides the output of the process now.
func (s *BackendLogStore) OutputHidden(process string) bool {
	if s == nil {
		return false
	}
	s.hiddenMu.Lock()
	defer s.hiddenMu.Unlock()
	leases := s.hidden[process]
	now := time.Now()
	for holder, until := range leases {
		if now.After(until) {
			delete(leases, holder)
		}
	}
	if len(leases) == 0 {
		delete(s.hidden, process)
	}
	return len(leases) > 0
}
