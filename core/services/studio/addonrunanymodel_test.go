package studio_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// An agent that names no model shows as "Any model" in the editor. A run for
// an add-on takes the first installed chat model for it.
var _ = Describe("an add-on run of an agent that has no model", func() {
	ctx := context.Background()
	const dlg = "dlg_bbbbbbbbbbbbbbbbbbbb"

	rig := func(ct *fakeClientTools) *mcpConnRig {
		return newMCPConnRigWith(func(workspace.Actor, string) []studiotest.ToolStep {
			return []studiotest.ToolStep{{Say: "ok"}}
		}, newFakeMCPConnectors(), func(d *studio.Deps) {
			d.ClientTools = ct
			d.AddonRunPolicy = func(_ context.Context, owner, id, agentID string) (studio.AddonRunPolicy, bool, error) {
				return studio.AddonRunPolicy{AddonID: "notes", AgentID: agentID}, owner == alice && id == dlg, nil
			}
		})
	}

	It("starts the run on the first chat model", func() {
		ct := newFakeClientTools()
		ct.models[config.FLAG_CHAT] = "the-first-chat-model"
		x := rig(ct)
		ag, err := x.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Any"})
		Expect(err).NotTo(HaveOccurred())
		id, err := x.svc.StartAddonRun(ctx, alice, studio.AddonRunInput{Delegation: dlg, AddonID: "notes", AgentID: ag.ID, Input: "go"})
		Expect(err).NotTo(HaveOccurred())
		rec, err := x.svc.Get(ctx, alice, id)
		Expect(err).NotTo(HaveOccurred())
		Expect(rec.Model).To(Equal("the-first-chat-model"))
		Eventually(func() bool {
			st, err := x.svc.AddonRun(ctx, alice, dlg, id)
			return err == nil && !st.Running
		}, 10*time.Second, 20*time.Millisecond).Should(BeTrue())
	})

	It("refuses the run when no chat model is installed", func() {
		ct := newFakeClientTools()
		ct.uninstall(config.FLAG_CHAT)
		x := rig(ct)
		ag, err := x.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Any"})
		Expect(err).NotTo(HaveOccurred())
		_, err = x.svc.StartAddonRun(ctx, alice, studio.AddonRunInput{Delegation: dlg, AddonID: "notes", AgentID: ag.ID, Input: "go"})
		Expect(err).To(MatchError(studio.ErrNoModel))
	})
})
