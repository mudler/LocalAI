package studio_test

import (
	"context"
	"encoding/json"
	"time"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The automations that use an agent", func() {
	ctx := context.Background()

	It("are listed, and the agent is not deleted while they use it unless the person confirms", func() {
		r := newTrigRig(saySummary)
		st, err := wfstore.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		w, err := studio.NewWorkflows(r.svc, studio.WorkflowOptions{Store: st, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		r.svc.SetWorkflows(w)
		DeferCleanup(w.Close)

		used, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Reviewer", Model: "m"})
		Expect(err).NotTo(HaveOccurred())
		free, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Free", Model: "m"})
		Expect(err).NotTo(HaveOccurred())
		one := r.schedule(studio.TriggerInput{Name: "Morning review", AgentID: used.ID})
		cfg, _ := json.Marshal(map[string]any{"agent": used.ID})
		wf, _, err := w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "Digest", KeepDetails: 24 * time.Hour,
			Steps: []workflows.Step{{ID: "a", Kind: "agent", ConfigVersion: 1, Config: cfg}}}, 0)
		Expect(err).NotTo(HaveOccurred())

		got, err := r.svc.AgentAutomations(ctx, alice, used.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal([]studio.AgentAutomation{
			{Kind: "workflow", ID: wf.ID, Name: "Digest"},
			{Kind: "trigger", ID: one.ID, Name: "Morning review", TriggerID: one.ID},
		}))
		Expect(r.svc.AgentAutomations(ctx, alice, free.ID)).To(BeEmpty())

		_, err = r.svc.DeleteAgentInUse(ctx, alice, used.ID, "", false)
		Expect(err).To(MatchError(studio.ErrAgentInUse))
		Expect(r.svc.Agent(ctx, alice, used.ID)).Error().NotTo(HaveOccurred(), "still there")
		_, err = r.svc.DeleteAgentInUse(ctx, alice, free.ID, "", false)
		Expect(err).NotTo(HaveOccurred(), "an agent nothing uses is deleted as before")
		_, err = r.svc.DeleteAgentInUse(ctx, alice, used.ID, "", true)
		Expect(err).NotTo(HaveOccurred(), "confirmed")
	})
})
