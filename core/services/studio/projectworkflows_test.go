package studio_test

import (
	"encoding/json"
	"time"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/projects"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the workflows of a project", func() {
	It("lists the workflows that belong to the project, and nothing of another user's", func() {
		r := newProjRig()
		ctx := r.ctx
		acme := r.project("Acme")
		st, err := wfstore.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		w, err := studio.NewWorkflows(r.svc, studio.WorkflowOptions{Store: st, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		r.svc.SetWorkflows(w)
		DeferCleanup(w.Close)
		cfg, _ := json.Marshal(map[string]any{"title": "Hi"})
		steps := []workflows.Step{{ID: "n", Kind: "inbox", ConfigVersion: 1, Config: cfg}}
		in, _, err := w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "Acme digest", ProjectID: acme.ID, KeepDetails: 24 * time.Hour, Steps: steps}, 0)
		Expect(err).NotTo(HaveOccurred())
		_, _, err = w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "Mine", KeepDetails: 24 * time.Hour, Steps: steps}, 0)
		Expect(err).NotTo(HaveOccurred())

		rows, err := r.svc.ProjectWorkflows(ctx, alice, acme.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(rows).To(Equal([]studio.WorkflowBrief{{ID: in.ID, Name: "Acme digest"}}))
		_, err = r.svc.ProjectWorkflows(ctx, "mallory", acme.ID)
		Expect(err).To(MatchError(projects.ErrNotFound))
	})
})
