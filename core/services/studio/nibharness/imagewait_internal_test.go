package nibharness

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/cogito"
)

func TestImageWaitOnMCPInvocation(t *testing.T) {
	type key struct{}
	bind := func(ctx context.Context, cb func(*contract.ImageWait)) context.Context {
		return context.WithValue(ctx, key{}, cb)
	}
	events := make(chan session.Event, 8)
	tool := session.Tool{Name: "bash", Schema: json.RawMessage(`{"type":"object"}`), Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
		if cb, ok := ctx.Value(key{}).(func(*contract.ImageWait)); ok {
			pct := 40
			cb(&contract.ImageWait{Title: "Media", Percent: &pct})
			cb(nil)
		}
		return "ok", nil
	}}
	srv, tr, err := newToolServer([]session.Tool{tool}, bind, func(e session.Event) { events <- e })
	if err != nil {
		t.Fatal(err)
	}
	srv.start(t.Context())
	defer srv.stop()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "nib-test", Version: "v1"}, nil).Connect(t.Context(), tr, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for _, id := range []string{"first", "second", ""} {
		params := &mcp.CallToolParams{Name: "bash", Arguments: map[string]any{"call_id": "spoofed"}}
		if id != "" {
			params.Meta = mcp.Meta{cogito.MCPToolCallIDMetaKey: id}
		}
		result, err := client.CallTool(t.Context(), params)
		if err != nil || result.IsError {
			t.Fatalf("call: %v, %v", result, err)
		}
		if id == "" {
			break
		}
		for _, waiting := range []bool{true, false} {
			select {
			case e := <-events:
				if e.Kind != session.KindToolProgress || len(e.IDs) != 1 || e.IDs[0] != id || e.Tool == nil {
					t.Fatalf("wrong call: %+v", e)
				}
				w := e.Tool.ImageWait
				if (w != nil) != waiting || (waiting && (w.Title != "Media" || w.Percent == nil || *w.Percent != 40)) {
					t.Fatalf("wrong wait: %+v", w)
				}
			default:
				t.Fatal("missing tool progress")
			}
		}
	}
	if len(events) != 0 {
		t.Fatal("progress without upstream call identity")
	}
}
