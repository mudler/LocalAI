// SPDX-License-Identifier: MIT
package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/progress"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type progressCreateRuntime struct {
	*createRuntime
	store progress.Store
	next  chan struct{}
}

func (r *progressCreateRuntime) report(ctx context.Context, e contract.Envelope) {
	report, finish := r.store.Begin(e)
	defer finish()
	report(&contract.ToolProgress{Message: e.Authority.Scope})
	select {
	case <-r.next:
	case <-ctx.Done():
	}
}
func (r *progressCreateRuntime) Preview(ctx context.Context, e contract.Envelope) (contract.Preview, error) {
	r.report(ctx, e)
	return r.createRuntime.Preview(ctx, e)
}
func (r *progressCreateRuntime) Apply(ctx context.Context, e contract.Envelope, v contract.Revision) (contract.Receipt, error) {
	r.report(ctx, e)
	return r.createRuntime.Apply(ctx, e, v)
}
func (r *progressCreateRuntime) Read(_ context.Context, e contract.Envelope) (contract.Result, error) {
	return r.store.Read(e)
}

type progressCreateOwner struct {
	*gateway.Gateway
	app apps.App
}

func (o progressCreateOwner) Apps(context.Context, contract.Actor) (apps.List, error) {
	return apps.List{Apps: []apps.App{o.app}}, nil
}

var _ = Describe("Create tool progress", func() {
	It("reads the operation the provider actually received during preview and apply", func() {
		c := newCreateRig(0)
		rt := &progressCreateRuntime{createRuntime: c.rt, next: make(chan struct{}, 2)}
		c.instances.rt = rt
		def := contract.ToolDefinition{Name: "databases-create", Description: "Create a database.", Kind: "create", InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"],"additionalProperties":false}`)}
		caps := contract.Capabilities{Tools: []string{def.Name, contract.ToolProgressTool}, ToolDefinitions: []contract.ToolDefinition{def, contract.ProgressDefinition()}}
		owner := progressCreateOwner{Gateway: &gateway.Gateway{Runtime: c.instances, Tools: manifestTools{caps: caps}, Proposals: c.broker.Gateway(), Revalidate: c.accounts.check, Resolver: c.policy.Gateway(), Admission: c.policy.Gateway()}, app: apps.App{ID: "fixture", Generation: 1, Enabled: true, State: "running", Tools: caps.Tools, ToolDefinitions: caps.ToolDefinitions}}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		events := make(chan string, 8)
		ctx = tools.WithToolProgress(ctx, func(p *contract.ToolProgress) {
			if p != nil {
				events <- p.Message
			}
		})
		done := make(chan error, 1)
		go func() {
			_, err := tools.NewChatToolAdapter(owner).ExecuteChat(ctx, session("owner"), tools.NewChatCall("owner", "chat"), tools.ToolName("fixture", def.Name), json.RawMessage(`{"name":"Sales"}`))
			done <- err
		}()
		for _, phase := range []string{"preview", "apply"} {
			select {
			case p := <-events:
				Expect(p).To(Equal(phase))
				rt.next <- struct{}{}
			case err := <-done:
				Fail("call ended before progress: " + fmt.Sprint(err))
			case <-ctx.Done():
				Fail("no progress during " + phase)
			}
		}
		Expect(<-done).To(Succeed())
	})
})
