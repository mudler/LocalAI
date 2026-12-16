package studio

import (
	"context"

	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
)

// PostInboxForTest posts as the Inbox step of a workflow does.
func (w *Workflows) PostInboxForTest(ctx context.Context, n node.Note) error {
	return workflowInbox{w}.Post(ctx, n)
}

// CallHashForTest is the hash that matches a call with its approval.
var CallHashForTest = callHash

// AgentStateForTest looks at the chat of an agent step as the engine does.
func (w *Workflows) AgentStateForTest(ctx context.Context, owner, chatID string) (node.AgentState, error) {
	return workflowAgents{w}.State(ctx, owner, chatID)
}

// HoldRegistrationForTest holds the lock under which a new turn is counted
// before Close may wait for it.
func (w *Workflows) HoldRegistrationForTest() func() {
	w.mu.Lock()
	return w.mu.Unlock
}
