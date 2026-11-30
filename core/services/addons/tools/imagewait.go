// SPDX-License-Identifier: MIT
package tools

import (
	"context"
	"encoding/json"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

type imageWaitKey struct{}

// WithImageWait attaches a display callback to the context of one chat tool
// invocation. The callback owns its row identity; never infer it from a tool
// name or a profile. No callback outlives the invocation.
func WithImageWait(ctx context.Context, cb func(*contract.ImageWait)) context.Context {
	return context.WithValue(ctx, imageWaitKey{}, cb)
}

// watchImageWait polls the owner through the normal actor-bound read path.
// A short command never pays for a read. Stop joins the reader so a slow
// answer cannot publish after tool_end.
func watchImageWait(ctx context.Context, dispatch func(context.Context, contract.Actor, contract.Request) (contract.Result, error), newID func() (string, error), actor contract.Actor, cmd contract.Request, exec *contract.ExecutionDescriptor, defs []contract.ToolDefinition) func() {
	cb, _ := ctx.Value(imageWaitKey{}).(func(*contract.ImageWait))
	if cb == nil || exec == nil {
		return func() {}
	}
	for _, d := range defs {
		if d.Name != contract.ImageWaitTool || !d.UIOnly || !contract.IsResourceless(d) {
			continue
		}
		read := contract.Request{Action: "read", AddonID: cmd.AddonID, Generation: cmd.Generation}
		read.Arguments, _ = json.Marshal(map[string]string{"tool": d.Name, "waitKey": cmd.OperationID, "conversation": cmd.ResourceID})
		ctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			var last *contract.ImageWait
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
					Wait *contract.ImageWait `json:"wait"`
				}
				if err != nil || len(res.Payload) > 2048 || json.Unmarshal(res.Payload, &snap) != nil {
					snap.Wait = nil
				}
				w := snap.Wait
				if w != nil {
					p, known := exec.ProfileByID(w.Profile)
					if !known || (w.Percent != nil && (*w.Percent < 0 || *w.Percent > 99)) {
						w = nil
					} else {
						w.Title = p.Title
					}
				}
				if w == nil && last == nil || w != nil && last != nil && w.Profile == last.Profile && equalPercent(w.Percent, last.Percent) {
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
