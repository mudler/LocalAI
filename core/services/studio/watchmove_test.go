package studio_test

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
)

var _ = Describe("a workflow on a watch, when only the time of an item moves", func() {
	ctx := context.Background()

	// setUp makes a watch with a reminder for one item, then puts a workflow
	// on the watch whose start takes moves when moved is true.
	setUp := func(moved bool) (*flowRig, *studio.Workflows, time.Time) {
		r := newFlowRig(&flowScript{}, triggers.WatchRule{Offset: -15 * time.Minute})
		due := r.sh.clock.Now().Add(26 * time.Hour)
		r.emit("created", "1", due, "", "")
		Expect(r.modelRun().Status).To(Equal(triggers.StatusDone))
		_, err := r.reminder("1")
		Expect(err).NotTo(HaveOccurred())

		st, err := wfstore.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		w, err := studio.NewWorkflows(r.svc, studio.WorkflowOptions{Store: st, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		r.svc.SetWorkflows(w)
		DeferCleanup(w.Close)
		startCfg, _ := json.Marshal(map[string]any{"moved": moved})
		wf, _, err := w.SaveWorkflow(ctx, alice, workflows.Workflow{Name: "On my notes", KeepDetails: 24 * time.Hour,
			Start: workflows.Start{TriggerID: r.watch.ID},
			Steps: []workflows.Step{{ID: "start", Kind: "start", ConfigVersion: 1, Config: startCfg},
				{ID: "n", Kind: "inbox", ConfigVersion: 1, Config: json.RawMessage(`{"title":"A note changed"}`)}},
			Links: []workflows.Link{{From: "start", To: "n"}},
		}, 0)
		Expect(err).NotTo(HaveOccurred())
		Expect(w.EnableWorkflow(ctx, alice, wf.ID, true)).To(Succeed())
		return r, w, due
	}
	workflowRuns := func(r *flowRig) int {
		n := 0
		runs, err := r.sh.trg.ListRuns(ctx, r.watch.ID, 50)
		Expect(err).NotTo(HaveOccurred())
		for _, x := range runs {
			if strings.HasPrefix(x.ChatID, studio.WorkflowRunPrefix) || strings.HasSuffix(x.DueKey, studio.MovedKeySuffix) {
				n++
			}
		}
		return n
	}

	It("moves the reminder and starts nothing, unless the start takes moves", func() {
		r, _, due := setUp(false)
		r.emit("updated", "1", due.Add(time.Hour), "", "")
		Eventually(r.bodies, 5*time.Second, 10*time.Millisecond).Should(ContainElement("My notes | Moved the reminder for \"Pay the rent\" to Wed 09:45."))
		r.pass()
		Consistently(func() int { r.pass(); return workflowRuns(r) }, 300*time.Millisecond, 20*time.Millisecond).Should(BeZero())
	})

	It("moves the reminder and starts the workflow once when the start takes moves", func() {
		r, w, due := setUp(true)
		r.emit("updated", "1", due.Add(time.Hour), "", "")
		Eventually(r.bodies, 5*time.Second, 10*time.Millisecond).Should(ContainElement("My notes | Moved the reminder for \"Pay the rent\" to Wed 09:45."))
		until("the workflow to start", func() bool {
			r.pass()
			Expect(w.Engine().Pass(ctx)).To(Succeed())
			w.Engine().Drain()
			return workflowRuns(r) == 1
		})
		rem, err := r.reminder("1")
		Expect(err).NotTo(HaveOccurred())
		Expect(rem.Reminder.Anchor).To(Equal(due.Add(time.Hour)), "the reminder still moves with its item")
		r.emit("updated", "1", due.Add(time.Hour), "", "")
		Consistently(func() int { r.pass(); return workflowRuns(r) }, 300*time.Millisecond, 20*time.Millisecond).Should(Equal(1), "the same event again starts nothing")
	})
})
