package studio

import (
	"context"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/mcpconns"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store/storetest"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// SaveToolFilesForTest is saveToolFiles, for a spec of a request level that no
// turn with connector tools can have.
func (s *Service) SaveToolFilesForTest(ctx context.Context, a workspace.Actor, files []mcpconns.File) string {
	return s.saveToolFiles(ctx, a, files)
}

// RetryTellEveryForTest sets the wait between two tries of the notice of a
// lost turn, and returns what puts it back.
func RetryTellEveryForTest(d time.Duration) (restore func()) {
	old := retryTellEvery.get()
	retryTellEvery.set(d)
	return func() { retryTellEvery.set(old) }
}

// PendingHoldForTest sets how long a hold on a waiting message lasts, and
// returns what puts it back.
func PendingHoldForTest(d time.Duration) (restore func()) {
	old := pendingHoldFor.get()
	pendingHoldFor.set(d)
	return func() { pendingHoldFor.set(old) }
}

// SetMCPBuildBudget sets how long a build waits for the MCP servers.
func SetMCPBuildBudget(d time.Duration) { mcpBuildBudget = d }

// CheckChangedActsForTest is checkChangedActs, for a trigger of a messaging
// app whose change a spec cannot easily drive through a chat.
func (h *Triggers) CheckChangedActsForTest(ctx context.Context, t triggers.Trigger, names []string) ([]string, error) {
	return h.checkChangedActs(ctx, t, names)
}

// TracesForTest returns the kept traces of a chat.
func (s *Service) TracesForTest(ctx context.Context, user, conv string) ([]session.TurnTrace, error) {
	return storetest.Traces(ctx, s.d.Store, principal(user), conv)
}

// HasTraceStateForTest says whether the recorder holds state for a chat.
func (s *Service) HasTraceStateForTest(conv string) bool {
	_, ok := s.traces.Load(conv)
	return ok
}
