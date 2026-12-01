package studio

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

func TestEncodeFitPreservesTerminalCallIdentity(t *testing.T) {
	// '<' takes six bytes after JSON escaping: even the first 1500-byte
	// truncation cannot fit. A big file card forces the final fallback too.
	for _, withCard := range []bool{false, true} {
		tool := &session.ToolEvent{Name: "bash", Seq: 17, OK: true, Output: strings.Repeat("<", 2048)}
		if withCard {
			tool.Card = &session.ToolCard{Files: []session.ToolFile{{Path: strings.Repeat("x", maxEventBytes)}}}
		}
		ev := session.Event{Kind: session.KindToolEnd, Turn: 2, ID: "run.19", IDs: []string{"call-a"}, Tool: tool}
		raw, err := encodeFit(ev)
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) > maxEventBytes {
			t.Fatalf("encoded %d bytes", len(raw))
		}
		var got session.Event
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got.Kind != ev.Kind || got.ID != ev.ID || got.Turn != ev.Turn || len(got.IDs) != 1 || got.IDs[0] != "call-a" || got.Tool == nil || got.Tool.Name != "bash" || got.Tool.Seq != 17 || !got.Tool.OK {
			t.Fatalf("lost terminal identity: %+v", got)
		}
		if len(ev.Tool.Output) != 2048 || (withCard && ev.Tool.Card == nil) {
			t.Fatal("modified the original event")
		}
	}
}

func TestOversizedCallIDMatchesAcrossLiveAndReplay(t *testing.T) {
	local := NewLocalBus()
	ch, cancel := local.Subscribe("chat")
	defer cancel()
	ring := newEventRing("run", 128, ringMaxBytes)
	ring.Add(session.Event{Kind: session.KindTurnStart})
	prefix := strings.Repeat("q", (8<<10)-1)
	keys := map[string]string{}
	var expected []string
	roundTrip := func(id string, kind session.EventKind) string {
		t.Helper()
		ev := session.Event{Kind: kind, IDs: []string{id}, Tool: &session.ToolEvent{Name: "bash"}}
		if kind == session.KindToolProgress {
			ev = session.NewToolProgress(id, &session.ToolProgress{Message: "Indexing documents"})
		}
		if kind == session.KindToolEnd {
			ev.Tool.Output = strings.Repeat("<", 2048)
			ev.Tool.OK = true
			ev.Tool.Seq = 17
		}
		ev = ring.Add(ev)
		local.Publish("chat", ev)
		got := <-ch
		raw, err := encodeFit(ev)
		if err != nil || len(raw) > maxEventBytes {
			t.Fatalf("%s: %d bytes, err %v", kind, len(raw), err)
		}
		var remote session.Event
		if err = json.Unmarshal(raw, &remote); err != nil {
			t.Fatal(err)
		}
		if len(got.IDs) != 1 || len(remote.IDs) != 1 || got.IDs[0] != remote.IDs[0] || len(got.IDs[0]) > 256 || got.IDs[0] == "" {
			t.Fatalf("%s: missing, inconsistent, or oversized key", kind)
		}
		if kind == session.KindToolEnd && (remote.Kind != kind || !remote.Tool.OK || remote.Tool.Seq != 17) {
			t.Fatal("lost terminal state")
		}
		key := got.IDs[0]
		expected = append(expected, key)
		return key
	}
	ids := []string{prefix + "a", prefix + "b", "call_ordinary"}
	for i := 0; i < len(ids); i++ {
		id := ids[i]
		key := roundTrip(id, session.KindToolStart)
		if _, ok := keys[key]; ok {
			t.Fatal("distinct calls shared a key")
		}
		keys[key] = id
		if i == 0 {
			ids = append(ids, key)
		} // literal input spelling another call's digest
		if i == 2 && key != id {
			t.Fatal("changed an ordinary ID")
		}
	}
	for i := len(ids) - 1; i >= 0; i-- {
		id := ids[i]
		for _, k := range []session.EventKind{session.KindToolProgress, session.KindToolEnd} {
			if key := roundTrip(id, k); keys[key] != id {
				t.Fatalf("%s matched the wrong start", k)
			}
		}
	}
	replay, ok := ring.After("run.1")
	if !ok || len(replay) != len(expected) {
		t.Fatal("missing replay events")
	}
	for i, e := range replay {
		if len(e.IDs) != 1 || e.IDs[0] != expected[i] {
			t.Fatalf("different replay key at %d", i)
		}
	}
}
