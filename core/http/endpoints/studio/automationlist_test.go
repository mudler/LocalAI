package studio

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/labstack/echo/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	"github.com/mudler/LocalAI/core/services/studio/triggers"
	"github.com/mudler/LocalAI/core/services/studio/workflows"
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
)

var _ = Describe("the status of an automation with steps", func() {
	It("is on only when its trigger and its workflow are on", func() {
		ctx := context.Background()
		st, err := store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		ag, err := agents.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		svc, err := studiosvc.New(studiosvc.Deps{Provider: provider.New(), StateDir: GinkgoT().TempDir(), Harness: studiotest.NewGateHarness(), Store: st, Agents: ag})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = svc.Close(ctx) })
		ts, err := triggers.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		host, err := studiosvc.NewTriggers(svc, studiosvc.TriggerOptions{Store: ts})
		Expect(err).NotTo(HaveOccurred())
		svc.SetTriggers(host)
		ws, err := wfstore.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		w, err := studiosvc.NewWorkflows(svc, studiosvc.WorkflowOptions{Store: ws, Tick: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		svc.SetWorkflows(w)
		DeferCleanup(w.Close)

		tr, err := host.CreateTrigger(ctx, "alice", studiosvc.TriggerInput{Kind: triggers.KindSchedule, Schedule: "daily 08:00", TZ: "UTC",
			Name: "Daily", Prompt: "p", Model: "m", Enabled: true})
		Expect(err).NotTo(HaveOccurred())
		wf, _, err := w.SaveWorkflow(ctx, "alice", workflows.Workflow{Name: "Daily", Start: workflows.Start{TriggerID: tr.ID},
			Steps: []workflows.Step{{ID: "start", Kind: "start", ConfigVersion: 1, Config: json.RawMessage(`{}`)}}}, 0)
		Expect(err).NotTo(HaveOccurred())

		e := echo.New()
		e.GET("/api/chats/automations", New(svc, nil).ListAutomations)
		list := func() schema.ChatsAutomation {
			rec := httptest.NewRecorder()
			c := e.NewContext(httptest.NewRequest(http.MethodGet, "/api/chats/automations", nil), rec)
			c.Set("auth_user", &auth.User{ID: "alice", Role: auth.RoleUser})
			e.Router().Find(http.MethodGet, "/api/chats/automations", c)
			Expect(c.Handler()(c)).To(Succeed())
			var out schema.ChatsAutomationList
			Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
			Expect(out.Automations).To(HaveLen(1))
			return out.Automations[0]
		}
		Expect(list().Status).To(Equal("on"), "the workflow of a trigger that is on starts on")
		Expect(w.EnableWorkflow(ctx, "alice", wf.ID, false)).To(Succeed())
		Expect(list().Status).To(Equal("paused"), "the workflow is off")
		Expect(list().Enabled).To(BeFalse())
		Expect(w.EnableWorkflow(ctx, "alice", wf.ID, true)).To(Succeed())
		Expect(list().Status).To(Equal("on"))
		Expect(list().Enabled).To(BeTrue())
	})
})
