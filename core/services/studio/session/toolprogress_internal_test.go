package session

import (
	"testing"
	"time"
)

func TestToolProgressIsEphemeralAndSnapshotsTheMessage(t *testing.T) {
	c := Chat{turn: 3, bus: newEventBus()}
	defer c.bus.close()
	pct := 0
	e := NewToolProgress("id", &ToolProgress{Message: "Indexing documents", Percent: &pct})
	pct = 50
	c.onHarnessEvent(NewToolProgress("", nil)) // must not enter the stream
	c.onHarnessEvent(e)
	c.onHarnessEvent(NewToolProgress("id", nil))
	for _, waiting := range []bool{true, false} {
		select {
		case got := <-c.bus.ch:
			if got.Kind != KindToolProgress || got.Turn != 3 || len(got.IDs) != 1 || got.IDs[0] != "id" {
				t.Fatalf("unexpected event: %+v", got)
			}
			w := got.Tool.Progress
			if (w != nil) != waiting || (waiting && (w.Message != "Indexing documents" || w.Percent == nil || *w.Percent != 0)) {
				t.Fatalf("unexpected progress: %+v", w)
			}
		case <-time.After(time.Second):
			t.Fatal("missing tool progress")
		}
	}
}
