// SPDX-License-Identifier: MIT
package tools

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

type imageWaitBackend struct {
	requests chan contract.Request
}

func (b imageWaitBackend) Dispatch(_ context.Context, _ contract.Actor, r contract.Request) (contract.Result, error) {
	b.requests <- r
	return contract.Result{Payload: json.RawMessage(`{"wait":{"profile":"media","percent":40}}`)}, nil
}

func TestImageWaitPollUsesTheCommandOperationAndStopsBeforeReturn(t *testing.T) {
	b := imageWaitBackend{requests: make(chan contract.Request, 8)}
	newID := func() (string, error) { return "readkey", nil }
	events := make(chan *contract.ImageWait, 8)
	ctx := WithImageWait(t.Context(), func(w *contract.ImageWait) { events <- w })
	cmd := contract.Request{AddonID: "provider", Generation: 2, ResourceID: "chat", OperationID: "command"}
	stop := watchImageWait(ctx, b.Dispatch, newID, contract.Actor{UserID: "alice"}, cmd, &contract.ExecutionDescriptor{Profiles: []contract.ExecutionProfile{{ID: "media", Title: "Media"}}}, []contract.ToolDefinition{{Name: contract.ImageWaitTool, UIOnly: true, Kind: "read", InputSchema: json.RawMessage(`{"type":"object"}`)}})
	select {
	case w := <-events:
		if w == nil || w.Title != "Media" || w.Percent == nil || *w.Percent != 40 {
			t.Errorf("unexpected reading: %+v", w)
		}
	case <-time.After(5 * time.Second):
		stop()
		t.Fatal("no observation")
	}
	stop()
	r := <-b.requests
	var args map[string]string
	if json.Unmarshal(r.Arguments, &args) != nil || r.OperationID == cmd.OperationID || args["waitKey"] != cmd.OperationID || args["conversation"] != cmd.ResourceID || r.Generation != cmd.Generation || r.AddonID != cmd.AddonID {
		t.Fatal(r)
	}
	select {
	case w := <-events:
		if w != nil {
			t.Fatal("missing clear")
		}
	default:
		t.Fatal("returned without clearing")
	}
}
