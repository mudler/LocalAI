package studio

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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
	wfstore "github.com/mudler/LocalAI/core/services/studio/workflows/store"
)

var _ = Describe("workflows API", func() {
	ctx := context.Background()

	type rig struct {
		e   *echo.Echo
		w   *studiosvc.Workflows
		svc *studiosvc.Service
	}
	newRig := func(withWorkflows bool) *rig {
		deps := studiosvc.Deps{Provider: provider.New(), StateDir: GinkgoT().TempDir(), Harness: studiotest.NewGateHarness()}
		st, err := store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		deps.Store = st
		ag, err := agents.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		deps.Agents = ag
		svc, err := studiosvc.New(deps)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = svc.Close(ctx) })
		r := &rig{e: echo.New(), svc: svc}
		if withWorkflows {
			ws, err := wfstore.NewJSON("")
			Expect(err).NotTo(HaveOccurred())
			r.w, err = studiosvc.NewWorkflows(svc, studiosvc.WorkflowOptions{Store: ws, Tick: time.Hour})
			Expect(err).NotTo(HaveOccurred())
			svc.SetWorkflows(r.w)
			DeferCleanup(r.w.Close)
		}
		h := New(svc, nil)
		r.e.GET("/api/chats/workflows", h.ListWorkflows)
		r.e.POST("/api/chats/workflows", h.CreateWorkflow)
		r.e.POST("/api/chats/workflows/check", h.CheckWorkflow)
		r.e.GET("/api/chats/workflows/runs/:rid", h.GetWorkflowRun)
		r.e.POST("/api/chats/workflows/runs/:rid/stop", h.StopWorkflowRun)
		r.e.GET("/api/chats/workflows/:id", h.GetWorkflow)
		r.e.PUT("/api/chats/workflows/:id", h.UpdateWorkflow)
		r.e.DELETE("/api/chats/workflows/:id", h.DeleteWorkflow)
		r.e.POST("/api/chats/workflows/:id/enable", h.EnableWorkflow)
		r.e.POST("/api/chats/workflows/:id/disable", h.DisableWorkflow)
		r.e.POST("/api/chats/workflows/:id/run", h.RunWorkflow)
		r.e.GET("/api/chats/workflows/:id/runs", h.WorkflowRuns)
		r.e.POST("/api/chats/workflows/:id/steps/:step/test", h.TestWorkflowStep)
		r.e.GET("/api/chats/agents/:id/automations", h.AgentAutomations)
		r.e.DELETE("/api/chats/agents/:id", h.DeleteAgent)
		return r
	}
	do := func(r *rig, user, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		c := r.e.NewContext(req, w)
		c.Set("auth_user", &auth.User{ID: user, Role: auth.RoleUser})
		r.e.Router().Find(method, strings.SplitN(path, "?", 2)[0], c)
		Expect(c.Handler()(c)).To(Succeed())
		return w
	}
	const inboxFlow = `{"name":"Tell me","steps":[{"id":"n","kind":"inbox","config_version":1,"config":{"title":"Hello {who}","message":"hi"}}],"links":[]}`

	It("answers 409 workflows_off when the server has no workflows", func() {
		r := newRig(false)
		w := do(r, "alice", http.MethodGet, "/api/chats/workflows", "")
		Expect(w.Code).To(Equal(http.StatusConflict))
		var e schema.ErrorResponse
		Expect(json.Unmarshal(w.Body.Bytes(), &e)).To(Succeed())
		Expect(e.Error.Type).To(Equal("workflows_off"))
	})

	It("creates a workflow that is off, lists it, tests a step and runs it by hand", func() {
		r := newRig(true)
		w := do(r, "alice", http.MethodPost, "/api/chats/workflows", inboxFlow)
		Expect(w.Code).To(Equal(http.StatusCreated), w.Body.String())
		var saved schema.ChatsWorkflowSaved
		Expect(json.Unmarshal(w.Body.Bytes(), &saved)).To(Succeed())
		wf := saved.Workflow
		Expect(wf.ID).NotTo(BeEmpty())
		Expect(wf.Enabled).To(BeFalse())
		Expect(wf.Version).To(Equal(1))
		Expect(wf.KeepDetailsSeconds).To(Equal(int64(86400)))
		Expect(wf.Steps).To(HaveLen(1))

		w = do(r, "alice", http.MethodGet, "/api/chats/workflows", "")
		Expect(w.Code).To(Equal(http.StatusOK))
		var list schema.ChatsWorkflowList
		Expect(json.Unmarshal(w.Body.Bytes(), &list)).To(Succeed())
		Expect(list.Workflows).To(HaveLen(1))

		w = do(r, "alice", http.MethodPost, "/api/chats/workflows/"+wf.ID+"/steps/n/test", `{"inputs":{"who":"Ada"}}`)
		Expect(w.Code).To(Equal(http.StatusOK), w.Body.String())

		w = do(r, "alice", http.MethodPost, "/api/chats/workflows/"+wf.ID+"/run", `{"input":{"x":1}}`)
		Expect(w.Code).To(Equal(http.StatusAccepted), w.Body.String())
		var run schema.ChatsWorkflowRun
		Expect(json.Unmarshal(w.Body.Bytes(), &run)).To(Succeed())
		Expect(run.ByHand).To(BeTrue())
		Expect(run.Status).To(Equal("queued"))

		w = do(r, "alice", http.MethodGet, "/api/chats/workflows/"+wf.ID+"/runs", "")
		Expect(w.Code).To(Equal(http.StatusOK))
		w = do(r, "alice", http.MethodGet, "/api/chats/workflows/runs/"+run.ID, "")
		Expect(w.Code).To(Equal(http.StatusOK), w.Body.String())
		w = do(r, "alice", http.MethodPost, "/api/chats/workflows/runs/"+run.ID+"/stop", "")
		Expect(w.Code).To(Equal(http.StatusNoContent), w.Body.String())

		By("a change to an older version")
		w = do(r, "alice", http.MethodPut, "/api/chats/workflows/"+wf.ID, strings.Replace(inboxFlow, `"name":"Tell me"`, `"name":"Renamed","version":1`, 1))
		Expect(w.Code).To(Equal(http.StatusOK), w.Body.String())
		w = do(r, "alice", http.MethodPut, "/api/chats/workflows/"+wf.ID, strings.Replace(inboxFlow, `"name":"Tell me"`, `"name":"Again","version":1`, 1))
		Expect(w.Code).To(Equal(http.StatusConflict), w.Body.String())

		Expect(do(r, "alice", http.MethodPost, "/api/chats/workflows/"+wf.ID+"/enable", "").Code).To(Equal(http.StatusNoContent))
		Expect(do(r, "alice", http.MethodPost, "/api/chats/workflows/"+wf.ID+"/disable", "").Code).To(Equal(http.StatusNoContent))
		Expect(do(r, "alice", http.MethodDelete, "/api/chats/workflows/"+wf.ID, "").Code).To(Equal(http.StatusNoContent))
		Expect(do(r, "alice", http.MethodGet, "/api/chats/workflows/"+wf.ID, "").Code).To(Equal(http.StatusNotFound))
	})

	It("answers 400 with the problems for a graph it cannot store, and for a workflow that cannot be turned on", func() {
		r := newRig(true)
		w := do(r, "alice", http.MethodPost, "/api/chats/workflows", `{"name":"Loop","steps":[{"id":"n","kind":"inbox","config_version":1,"config":{"title":"x"}}],"links":[{"from":"n","to":"ghost"}]}`)
		Expect(w.Code).To(Equal(http.StatusBadRequest), w.Body.String())
		var ps schema.ChatsWorkflowProblems
		Expect(json.Unmarshal(w.Body.Bytes(), &ps)).To(Succeed())
		Expect(ps.Problems).NotTo(BeEmpty())
		Expect(ps.Problems[0].Fatal).To(BeTrue())

		w = do(r, "alice", http.MethodPost, "/api/chats/workflows", `{"name":"Empty","steps":[{"id":"n","kind":"inbox","config_version":1,"config":{"title":""}}],"links":[]}`)
		Expect(w.Code).To(Equal(http.StatusCreated), w.Body.String())
		var saved schema.ChatsWorkflowSaved
		Expect(json.Unmarshal(w.Body.Bytes(), &saved)).To(Succeed())
		Expect(saved.Workflow.Problems).NotTo(BeEmpty())
		w = do(r, "alice", http.MethodPost, "/api/chats/workflows/"+saved.Workflow.ID+"/enable", "")
		Expect(w.Code).To(Equal(http.StatusBadRequest), w.Body.String())
	})

	It("lists the workflows that use an agent, and deletes the agent only when the person confirms", func() {
		r := newRig(true)
		ag, err := r.svc.SaveAgent(ctx, "alice", agents.Agent{Name: "Writer", Model: "m"})
		Expect(err).NotTo(HaveOccurred())
		body := `{"name":"Report","steps":[{"id":"a","kind":"agent","config_version":1,"config":{"agent":"` + ag.ID + `"}}],"links":[]}`
		w := do(r, "alice", http.MethodPost, "/api/chats/workflows", body)
		Expect(w.Code).To(Equal(http.StatusCreated), w.Body.String())
		w = do(r, "alice", http.MethodGet, "/api/chats/agents/"+ag.ID+"/automations", "")
		Expect(w.Code).To(Equal(http.StatusOK), w.Body.String())
		var used schema.ChatsAgentAutomationList
		Expect(json.Unmarshal(w.Body.Bytes(), &used)).To(Succeed())
		Expect(used.Automations).To(HaveLen(1))
		Expect(used.Automations[0].Kind).To(Equal("workflow"))
		Expect(used.Automations[0].Name).To(Equal("Report"))

		w = do(r, "alice", http.MethodDelete, "/api/chats/agents/"+ag.ID, "")
		Expect(w.Code).To(Equal(http.StatusConflict), w.Body.String())
		Expect(w.Body.String()).To(ContainSubstring("agent_in_use"))
		w = do(r, "alice", http.MethodDelete, "/api/chats/agents/"+ag.ID+"?force=true", "")
		Expect(w.Code).To(Equal(http.StatusNoContent), w.Body.String())
		w = do(r, "alice", http.MethodGet, "/api/chats/agents/"+ag.ID+"/automations", "")
		Expect(w.Code).To(Equal(http.StatusNotFound), w.Body.String())
	})

	It("checks a workflow that is not saved: its problems and which steps ask", func() {
		r := newRig(true)
		ag, err := r.svc.SaveAgent(ctx, "alice", agents.Agent{Name: "Writer", Model: "m", Builtins: []string{"act.files"}})
		Expect(err).NotTo(HaveOccurred())
		body := `{"name":"Report","acts":["act.files"],"steps":[` +
			`{"id":"a","kind":"agent","config_version":1,"config":{"agent":"` + ag.ID + `"}},` +
			`{"id":"n","kind":"inbox","config_version":1,"config":{"title":"Done"}}],"links":[{"from":"a","to":"n"}]}`
		w := do(r, "alice", http.MethodPost, "/api/chats/workflows/check", body)
		Expect(w.Code).To(Equal(http.StatusOK), w.Body.String())
		var got schema.ChatsWorkflow
		Expect(json.Unmarshal(w.Body.Bytes(), &got)).To(Succeed())
		byID := map[string]schema.ChatsWorkflowStep{}
		for _, s := range got.Steps {
			byID[s.ID] = s
		}
		Expect(byID["a"].Approval).To(Equal("none"), "approvals are opt-in")
		Expect(byID["a"].Risky).To(BeTrue(), "an agent that may write files is marked")
		Expect(byID["n"].Approval).To(Equal("none"))
		Expect(byID["n"].Risky).To(BeFalse())
		Expect(got.Problems).To(BeEmpty(), "a step without an approval setting is no problem")

		By("nothing is stored")
		w = do(r, "alice", http.MethodGet, "/api/chats/workflows", "")
		var list schema.ChatsWorkflowList
		Expect(json.Unmarshal(w.Body.Bytes(), &list)).To(Succeed())
		Expect(list.Workflows).To(BeEmpty())

		By("with the approval set, the step asks")
		body = strings.Replace(body, `"config":{"agent":"`+ag.ID+`"}}`, `"config":{"agent":"`+ag.ID+`"},"ask":{"wait_seconds":3600}}`, 1)
		w = do(r, "alice", http.MethodPost, "/api/chats/workflows/check", body)
		Expect(w.Code).To(Equal(http.StatusOK), w.Body.String())
		got = schema.ChatsWorkflow{}
		Expect(json.Unmarshal(w.Body.Bytes(), &got)).To(Succeed())
		Expect(got.Problems).To(BeEmpty())
		Expect(got.Steps[0].Approval).To(Equal("asks"))
		Expect(got.Steps[0].Risky).To(BeTrue())

		By("a graph that cannot be stored is still 200, with fatal problems")
		w = do(r, "alice", http.MethodPost, "/api/chats/workflows/check", `{"name":"Loop","steps":[{"id":"n","kind":"inbox","config_version":1,"config":{"title":"x"}}],"links":[{"from":"n","to":"ghost"}]}`)
		Expect(w.Code).To(Equal(http.StatusOK), w.Body.String())
		got = schema.ChatsWorkflow{}
		Expect(json.Unmarshal(w.Body.Bytes(), &got)).To(Succeed())
		Expect(got.Problems).NotTo(BeEmpty())
		Expect(got.Problems[0].Fatal).To(BeTrue())
	})

	It("shows a workflow and its runs only to its owner", func() {
		r := newRig(true)
		w := do(r, "alice", http.MethodPost, "/api/chats/workflows", inboxFlow)
		var saved schema.ChatsWorkflowSaved
		Expect(json.Unmarshal(w.Body.Bytes(), &saved)).To(Succeed())
		id := saved.Workflow.ID
		w = do(r, "alice", http.MethodPost, "/api/chats/workflows/"+id+"/run", "")
		Expect(w.Code).To(Equal(http.StatusAccepted), w.Body.String())
		var run schema.ChatsWorkflowRun
		Expect(json.Unmarshal(w.Body.Bytes(), &run)).To(Succeed())

		for _, c := range []struct{ method, path string }{
			{http.MethodGet, "/api/chats/workflows/" + id},
			{http.MethodPut, "/api/chats/workflows/" + id},
			{http.MethodDelete, "/api/chats/workflows/" + id},
			{http.MethodPost, "/api/chats/workflows/" + id + "/enable"},
			{http.MethodPost, "/api/chats/workflows/" + id + "/run"},
			{http.MethodGet, "/api/chats/workflows/" + id + "/runs"},
			{http.MethodPost, "/api/chats/workflows/" + id + "/steps/n/test"},
			{http.MethodGet, "/api/chats/workflows/runs/" + run.ID},
			{http.MethodPost, "/api/chats/workflows/runs/" + run.ID + "/stop"},
		} {
			body := ""
			if c.method == http.MethodPut {
				body = strings.Replace(inboxFlow, `"name":"Tell me"`, `"name":"Mine","version":1`, 1)
			}
			Expect(do(r, "bob", c.method, c.path, body).Code).To(Equal(http.StatusNotFound), c.method+" "+c.path)
		}
		w = do(r, "bob", http.MethodGet, "/api/chats/workflows", "")
		var list schema.ChatsWorkflowList
		Expect(json.Unmarshal(w.Body.Bytes(), &list)).To(Succeed())
		Expect(list.Workflows).To(BeEmpty())
	})
})
