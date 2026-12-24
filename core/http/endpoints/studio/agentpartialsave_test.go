package studio

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/schema"
	studiosvc "github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/provider"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/studiotest"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("a replace of a saved agent that leaves fields out", func() {
	var (
		do func(method, path, body string) schema.ChatsAgent
		id string
	)

	BeforeEach(func() {
		ctx := context.Background()
		st, err := store.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		ag, err := agents.NewJSON("")
		Expect(err).NotTo(HaveOccurred())
		svc, err := studiosvc.New(studiosvc.Deps{Store: st, Provider: provider.New(), StateDir: GinkgoT().TempDir(),
			Harness: studiotest.NewGateHarness(), Agents: ag})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = svc.Close(ctx) })
		h := New(svc, nil)
		e := echo.New()
		e.POST("/api/chats/agents", h.CreateAgent)
		e.PUT("/api/chats/agents/:id", h.UpdateAgent)
		do = func(method, path, body string) schema.ChatsAgent {
			req := httptest.NewRequest(method, path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			Expect(rec.Code).To(BeNumerically("<", http.StatusMultipleChoices), rec.Body.String())
			var out schema.ChatsAgent
			Expect(json.Unmarshal(rec.Body.Bytes(), &out)).To(Succeed())
			return out
		}
		id = do(http.MethodPost, "/api/chats/agents", `{"name":"Ops","plugins":["in-1"],"network":"registries","sandbox_profile":"media"}`).ID
	})

	It("keeps the plugins, the network and the sandbox profile", func() {
		out := do(http.MethodPut, "/api/chats/agents/"+id, `{"name":"Ops","skills":["a"]}`)
		Expect(out.Skills).To(Equal([]string{"a"}))
		Expect(out.Plugins).To(Equal([]string{"in-1"}))
		Expect(out.Network).To(Equal("registries"))
		Expect(out.SandboxProfile).To(Equal("media"))
	})

	It("clears them when the body names them as empty", func() {
		out := do(http.MethodPut, "/api/chats/agents/"+id, `{"name":"Ops","plugins":[],"network":"","sandbox_profile":""}`)
		Expect(out.Plugins).To(BeEmpty())
		Expect(out.Network).To(Equal("off"))
		Expect(out.SandboxProfile).To(BeEmpty())
	})
})
