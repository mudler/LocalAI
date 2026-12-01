package nibharness

import (
	"testing"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/nib/chat"
)

func TestToolCallbacksCarryCallID(t *testing.T) {
	var events []session.Event
	h := hsession{emit: func(e session.Event) { events = append(events, e) }}
	cb := h.baseCallbacks()
	cb.OnToolStart(chat.ToolStart{Name: "bash", ID: "a"})
	cb.OnToolStart(chat.ToolStart{Name: "bash", ID: "b"})
	cb.OnToolResult(chat.ToolResult{Name: "bash", ID: "a"})
	cb.OnToolResult(chat.ToolResult{Name: "bash", ID: "b"})
	for i, id := range []string{"a", "b", "a", "b"} {
		if ids := events[i].IDs; len(ids) != 1 || ids[0] != id {
			t.Fatalf("event %d IDs = %v, want [%s]", i, ids, id)
		}
	}
}
