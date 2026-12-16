// SPDX-License-Identifier: MIT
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
	"github.com/mudler/LocalAI/core/services/addons/policy"
	"github.com/mudler/LocalAI/core/services/studio/agents"
)

// callAs is shareAPI.call with a role: "root" is an administrator, every
// other user is a plain user.
func (r *shareAPI) callAs(user, method, path, body string) (int, string) {
	e := echo.New()
	e.Pre(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			role := auth.RoleUser
			if user == "root" {
				role = auth.RoleAdmin
			}
			c.Set("auth_user", &auth.User{ID: user, Role: role})
			c.Set("auth_permissions", &auth.UserPermission{UserID: user, Permissions: auth.PermissionMap{auth.FeatureAgents: true}})
			return next(c)
		}
	})
	e.GET("/api/chats/agents", r.hs.ListAgents)
	e.POST("/api/chats/agents", r.hs.CreateAgent)
	e.GET("/api/chats/agents/:id", r.hs.GetAgent)
	e.PUT("/api/chats/agents/:id", r.hs.UpdateAgent)
	e.DELETE("/api/chats/agents/:id", r.hs.DeleteAgent)
	e.GET("/api/chats/agents/:id/export", r.hs.ExportAgent)
	e.POST("/api/chats/agents/:id/share", r.hs.ShareAgent)
	e.GET("/api/chats/agents/:id/references", r.hs.AgentReferences)
	e.GET("/api/chats/agents/:id/needs", r.hs.AgentNeeds)
	e.GET("/api/chats/agents/:id/runs", r.hs.AgentRuns)
	e.PUT("/api/chats/agents/:id/project", r.hs.MoveAgentProject)
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

var _ = Describe("saved agents on behalf of another user", func() {
	var r *shareAPI
	BeforeEach(func() {
		r = newShareAPI(true)
		r.hs.userExists = func(_ context.Context, id string) (bool, error) {
			return id == "alice" || id == "bob" || id == "carol" || id == "root", nil
		}
		Expect(r.ag.Put(context.Background(), agents.Agent{ID: "ag1", Principal: "alice", Name: "Mailer", Model: "m",
			Instructions: "do things", Created: time.Now()})).To(Succeed())
	})

	It("lets an administrator create, read, list and delete the agents of another user", func() {
		code, body := r.callAs("root", http.MethodPost, "/api/chats/agents?user_id=alice", `{"name":"Writer","model":"m","instructions":"write"}`)
		Expect(code).To(Equal(http.StatusCreated), body)
		var made schema.ChatsAgent
		Expect(json.Unmarshal([]byte(body), &made)).To(Succeed())
		Expect(made.Owner).To(Equal("alice"))

		// The agent belongs to alice, not to the administrator.
		code, body = r.callAs("alice", http.MethodGet, "/api/chats/agents/"+made.ID, "")
		Expect(code).To(Equal(http.StatusOK), body)
		code, _ = r.callAs("root", http.MethodGet, "/api/chats/agents/"+made.ID, "")
		Expect(code).To(Equal(http.StatusNotFound))

		code, body = r.callAs("root", http.MethodGet, "/api/chats/agents?user_id=alice", "")
		Expect(code).To(Equal(http.StatusOK), body)
		var list schema.ChatsAgentList
		Expect(json.Unmarshal([]byte(body), &list)).To(Succeed())
		Expect(list.Agents).To(HaveLen(2))

		code, body = r.callAs("root", http.MethodDelete, "/api/chats/agents/"+made.ID+"?user_id=alice", "")
		Expect(code).To(Equal(http.StatusNoContent), body)
	})

	DescribeTable("the agent routes that take a user_id",
		func(method, path, body string, want int) {
			// A user who is not an administrator is refused before the id is looked at.
			code, out := r.callAs("bob", method, path+"?user_id=alice", body)
			Expect(code).To(Equal(http.StatusForbidden), out)
			code, out = r.callAs("bob", method, path+"?user_id=nobody", body)
			Expect(code).To(Equal(http.StatusForbidden), out)
			// An administrator needs a known user.
			code, out = r.callAs("root", method, path+"?user_id=nobody", body)
			Expect(code).To(Equal(http.StatusNotFound), out)
			code, out = r.callAs("root", method, path+"?user_id=..%2Falice", body)
			Expect(code).To(Equal(http.StatusBadRequest), out)
			// The administrator reaches the agent of alice.
			code, out = r.callAs("root", method, path+"?user_id=alice", body)
			Expect(code).To(Equal(want), out)
		},
		Entry("list", http.MethodGet, "/api/chats/agents", "", http.StatusOK),
		Entry("read", http.MethodGet, "/api/chats/agents/ag1", "", http.StatusOK),
		Entry("update", http.MethodPut, "/api/chats/agents/ag1", `{"name":"Mailer","model":"m","instructions":"changed"}`, http.StatusOK),
		Entry("export", http.MethodGet, "/api/chats/agents/ag1/export", "", http.StatusOK),
		Entry("share", http.MethodPost, "/api/chats/agents/ag1/share", "", http.StatusOK),
		Entry("references", http.MethodGet, "/api/chats/agents/ag1/references", "", http.StatusOK),
		Entry("needs", http.MethodGet, "/api/chats/agents/ag1/needs", "", http.StatusOK),
		Entry("runs", http.MethodGet, "/api/chats/agents/ag1/runs", "", http.StatusOK),
		// The agent of alice is found: it has no project to leave, so the move
		// answers 400. An agent that is not found would answer 404.
		Entry("move", http.MethodPut, "/api/chats/agents/ag1/project", `{"project_id":"","dry_run":true,"whole_home":true}`, http.StatusBadRequest),
	)

	It("keeps the owner's user id out of what a person the agent is shared with sees", func() {
		for _, role := range []policy.Role{policy.RoleUse, policy.RoleViewer} {
			r.shareWith("bob", role)
			for _, path := range []string{"/api/chats/agents", "/api/chats/agents/ag1"} {
				code, body := r.callAs("bob", http.MethodGet, path, "")
				Expect(code).To(Equal(http.StatusOK), body)
				Expect(body).To(ContainSubstring(`"Alice"`), "the display name is shown (%s, %s)", role, path)
				Expect(body).NotTo(ContainSubstring(`"alice"`), "the owner's user id leaks (%s, %s)", role, path)
			}
		}
		// The owner sees the id on their own agent.
		code, body := r.callAs("alice", http.MethodGet, "/api/chats/agents/ag1", "")
		Expect(code).To(Equal(http.StatusOK), body)
		Expect(body).To(ContainSubstring(`"owner":"alice"`))
	})
})
