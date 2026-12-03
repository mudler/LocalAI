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

var _ = Describe("approvals API", func() {
	ctx := context.Background()

	type rig struct {
		e   *echo.Echo
		w   *studiosvc.Workflows
		off bool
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
		r := &rig{e: echo.New()}
		if withWorkflows {
			ws, err := wfstore.NewJSON("")
			Expect(err).NotTo(HaveOccurred())
			r.w, err = studiosvc.NewWorkflows(svc, studiosvc.WorkflowOptions{Store: ws, Tick: time.Hour, ApprovalsOff: func() bool { return r.off }})
			Expect(err).NotTo(HaveOccurred())
			svc.SetWorkflows(r.w)
			DeferCleanup(r.w.Close)
		}
		h := New(svc, nil)
		r.e.GET("/api/chats/workflows", h.ListWorkflows)
		r.e.POST("/api/chats/workflows", h.CreateWorkflow)
		r.e.POST("/api/chats/workflows/:id/run", h.RunWorkflow)
		r.e.GET("/api/chats/approvals", h.ListApprovals)
		r.e.POST("/api/chats/approvals/:id/approve", h.ApproveApproval)
		r.e.POST("/api/chats/approvals/:id/reject", h.RejectApproval)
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
	list := func(r *rig, user string) schema.ChatsApprovalList {
		w := do(r, user, http.MethodGet, "/api/chats/approvals", "")
		Expect(w.Code).To(Equal(http.StatusOK), w.Body.String())
		var out schema.ChatsApprovalList
		Expect(json.Unmarshal(w.Body.Bytes(), &out)).To(Succeed())
		return out
	}
	const askingFlow = `{"name":"Ask me","steps":[{"id":"n","kind":"inbox","title":"Tell me","config_version":1,"config":{"title":"Hello","message":"hi"},"ask":{"message":"OK?"}}],"links":[]}`
	// start creates the workflow, runs it and waits for its request.
	start := func(r *rig) schema.ChatsApproval {
		w := do(r, "alice", http.MethodPost, "/api/chats/workflows", askingFlow)
		Expect(w.Code).To(Equal(http.StatusCreated), w.Body.String())
		var saved schema.ChatsWorkflowSaved
		Expect(json.Unmarshal(w.Body.Bytes(), &saved)).To(Succeed())
		Expect(saved.Workflow.Steps[0].Approval).To(Equal("asks"))
		Expect(saved.Workflow.ApprovalsOff).To(BeFalse())
		w = do(r, "alice", http.MethodPost, "/api/chats/workflows/"+saved.Workflow.ID+"/run", "")
		Expect(w.Code).To(Equal(http.StatusAccepted), w.Body.String())
		var got schema.ChatsApprovalList
		Eventually(func() int {
			Expect(r.w.Engine().Pass(ctx)).To(Succeed())
			r.w.Engine().Drain()
			got = list(r, "alice")
			return len(got.Approvals)
		}).WithTimeout(5 * time.Second).Should(Equal(1))
		return got.Approvals[0]
	}

	It("answers 409 workflows_off when the server has no workflows", func() {
		r := newRig(false)
		w := do(r, "alice", http.MethodGet, "/api/chats/approvals", "")
		Expect(w.Code).To(Equal(http.StatusConflict))
	})

	It("lists a request to its owner, answers it once, and hides it from others", func() {
		r := newRig(true)
		a := start(r)
		Expect(a.Kind).To(Equal("step"))
		Expect(a.WorkflowName).To(Equal("Ask me"))
		Expect(a.StepTitle).To(Equal("Tell me"))
		Expect(a.Message).To(Equal("OK?"))
		Expect(a.Who).To(Equal([]string{"owner"}))
		Expect(a.CanAnswer).To(BeTrue())
		Expect(a.CanEdit).To(BeFalse())

		Expect(list(r, "bob").Approvals).To(BeEmpty())
		Expect(do(r, "bob", http.MethodPost, "/api/chats/approvals/"+a.ID+"/approve", "").Code).To(Equal(http.StatusNotFound))
		Expect(do(r, "alice", http.MethodPost, "/api/chats/approvals/nope/approve", "").Code).To(Equal(http.StatusNotFound))

		w := do(r, "alice", http.MethodPost, "/api/chats/approvals/"+a.ID+"/approve", `{"edited":{"x":"y"}}`)
		Expect(w.Code).To(Equal(http.StatusBadRequest), "the step does not let the approver edit: "+w.Body.String())

		w = do(r, "alice", http.MethodPost, "/api/chats/approvals/"+a.ID+"/reject", "")
		Expect(w.Code).To(Equal(http.StatusOK), w.Body.String())
		var answered schema.ChatsApproval
		Expect(json.Unmarshal(w.Body.Bytes(), &answered)).To(Succeed())
		Expect(answered.Answer).To(Equal("rejected"))

		w = do(r, "alice", http.MethodPost, "/api/chats/approvals/"+a.ID+"/approve", "")
		Expect(w.Code).To(Equal(http.StatusConflict), w.Body.String())
		var e schema.ErrorResponse
		Expect(json.Unmarshal(w.Body.Bytes(), &e)).To(Succeed())
		Expect(e.Error.Type).To(Equal("approval_answered"))
		Expect(list(r, "alice").Approvals).To(BeEmpty())
	})

	It("says when an administrator turned the approvals off", func() {
		r := newRig(true)
		r.off = true
		Expect(list(r, "alice").ApprovalsOff).To(BeTrue())
		w := do(r, "alice", http.MethodGet, "/api/chats/workflows", "")
		var wl schema.ChatsWorkflowList
		Expect(json.Unmarshal(w.Body.Bytes(), &wl)).To(Succeed())
		Expect(wl.ApprovalsOff).To(BeTrue())
	})
})
