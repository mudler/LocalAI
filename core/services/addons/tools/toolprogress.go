// SPDX-License-Identifier: MIT
package tools

import (
	"context"
	"encoding/json"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

type toolProgressKey struct{}

// WithToolProgress attaches a display callback to the context of one chat tool
// invocation. The callback owns its row identity; never infer it from a tool
// name or a profile. No callback outlives the invocation.
func WithToolProgress(ctx context.Context, cb func(*contract.ToolProgress)) context.Context {
	return context.WithValue(ctx, toolProgressKey{}, cb)
}

// watchToolProgress polls the owner through the normal actor-bound read path.
// A short invocation never pays for a read. Stop joins the reader so a slow
// answer cannot publish after tool_end.
func watchToolProgress(ctx context.Context, dispatch func(context.Context, contract.Actor, contract.Request) (contract.Result, error), newID func() (string, error), actor contract.Actor, cmd contract.Request, kind string, defs []contract.ToolDefinition) func() {
	cb, _ := ctx.Value(toolProgressKey{}).(func(*contract.ToolProgress))
	if cb == nil {
		return func() {}
	}
	for _, d := range defs {
		if !contract.IsProgressDefinition(d) {
			continue
		}
		read := contract.Request{Action: gateway.ActionToolProgress, AddonID: cmd.AddonID, Generation: cmd.Generation}
		if kind == contract.ToolKindCreate {
			read.Action = gateway.ActionCreateProgress
		}
		read.Arguments, _ = json.Marshal(map[string]string{"tool": d.Name, "invocation": cmd.OperationID})
		ctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			var last *contract.ToolProgress
			defer func() {
				if last != nil {
					cb(nil)
				}
			}()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
				var err error
				read.OperationID, err = newID()
				if err != nil {
					return
				}
				poll, stop := context.WithTimeout(ctx, 2*time.Second)
				res, err := dispatch(poll, actor, read)
				stop()
				if ctx.Err() != nil {
					return
				}
				var snap struct {
					Progress *contract.ToolProgress `json:"progress"`
				}
				if err != nil || len(res.Payload) > 2048 || json.Unmarshal(res.Payload, &snap) != nil {
					snap.Progress = nil
				}
				w := snap.Progress
				if w != nil && !w.Valid() {
					w = nil
				}
				if w == nil && last == nil || w != nil && last != nil && w.Message == last.Message && equalPercent(w.Percent, last.Percent) {
					continue
				}
				last = w
				cb(w)
			}
		}()
		return func() { cancel(); <-done }
	}
	return func() {}
}
func equalPercent(a, b *int) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
