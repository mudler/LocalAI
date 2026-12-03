package studio_test

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("an agent step that may write files", func() {
	ctx := context.Background()
	const args = `{"path":"/report.txt","content":"x"}`

	script := func(_ workspace.Actor, text string) []studiotest.ToolStep {
		if strings.Contains(text, "approved your call") {
			return []studiotest.ToolStep{{Tool: "write_file", Args: args}, {Say: "Written."}}
		}
		return []studiotest.ToolStep{{Tool: "write_file", Args: args}, {Say: "I asked to write the report."}}
	}

	It("holds the file write until a person approves it, and the step asks", func() {
		r := newTrigRig(script)
		st, err := wfstore.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		w, err := studio.NewWorkflows(r.svc, studio.WorkflowOptions{Store: st, Tick: time.Hour, Clock: r.sh.clock})
		Expect(err).NotTo(HaveOccurred())
		r.svc.SetWorkflows(w)
		DeferCleanup(func() { w.Close() })
		pass := func() {
			Expect(w.Engine().Pass(ctx)).To(Succeed())
			w.Engine().Drain()
		}
		ag, err := r.svc.SaveAgent(ctx, alice, agents.Agent{Name: "Writer", Model: "m", Builtins: []string{"act.files"}})
		Expect(err).NotTo(HaveOccurred())
		cfg, _ := json.Marshal(map[string]any{"agent": ag.ID})
		wf, ps, err := w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "Report", KeepDetails: 24 * time.Hour,
			Acts:  []string{"act.files"},
			Steps: []workflows.Step{{ID: "a", Kind: "agent", ConfigVersion: 1, Config: cfg, Ask: &workflows.Ask{}}},
		}, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(ps).To(BeEmpty())
		Expect(w.StepApprovals(ctx, wf)["a"].State).To(Equal("asks"), "a step that may write files asks")

		run, err := w.RunWorkflow(ctx, alice, wf.ID, nil)
		Expect(err).NotTo(HaveOccurred())
		var list []studio.ApprovalView
		until("the write to wait", func() bool {
			pass()
			list, err = w.PendingApprovals(ctx, alice)
			Expect(err).NotTo(HaveOccurred())
			return len(list) == 1
		})
		Expect(list[0].Tool).To(Equal("write_file"))
		for _, res := range r.h.ResultsFor("write_file") {
			Expect(res.Out).To(HavePrefix("Not done"), "the write waits")
		}

		_, err = w.AnswerApproval(ctx, alice, list[0].ID, true, nil)
		Expect(err).NotTo(HaveOccurred())
		until("the run to end", func() bool {
			pass()
			got, _, err := w.WorkflowRun(ctx, alice, run.ID)
			Expect(err).NotTo(HaveOccurred())
			return got.Status.Finished()
		})
		got, _, _ := w.WorkflowRun(ctx, alice, run.ID)
		Expect(got.Status).To(Equal(workflows.StatusDone))
		wrote := 0
		for _, res := range r.h.ResultsFor("write_file") {
			if !strings.HasPrefix(res.Out, "Not done") {
				wrote++
			}
		}
		Expect(wrote).To(Equal(1), "the approved write ran once")
	})
})
