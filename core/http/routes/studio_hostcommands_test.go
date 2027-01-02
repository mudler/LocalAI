//go:build auth

package routes_test

import (
	"context"
	"net/http"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/hostexec"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Chats host commands routes", func() {
	var s *studioServer
	mode := hostexec.ModeAsk
	BeforeEach(func() {
		mode = hostexec.ModeAsk
		s = newStudioServerWith(newTestFiles(), func(d *studio.Deps) {
			d.HostExec = routeHostExec{}
			d.HostExecMode = func() string { return mode }
			d.IsAdmin = func(_ context.Context, user string) bool { return user == "root" }
			d.AddonTools = routeAddons{}
		})
	})

	DescribeTable("require authentication",
		func(method, path string) {
			Expect(s.do("", method, path, nil).Code).To(Equal(http.StatusUnauthorized))
		},
		Entry("view", http.MethodGet, "/api/chats/c1/host-commands"),
		Entry("draft view", http.MethodGet, "/api/chats/host-commands"),
		Entry("choice", http.MethodPut, "/api/chats/c1/host-commands"),
	)

	It("is off by default and lets an administrator choose for one chat", func() {
		id, other := s.create("root"), s.create("root")
		v := decodeJSON(s.do("root", http.MethodGet, "/api/chats/"+id+"/host-commands", nil))
		Expect(v).To(HaveKeyWithValue("available", true))
		Expect(v).To(HaveKeyWithValue("allowed", true))
		Expect(v).To(HaveKeyWithValue("selected", false))
		Expect(v).To(HaveKeyWithValue("active", false))

		rec := s.do("root", http.MethodPut, "/api/chats/"+id+"/host-commands", map[string]any{"enabled": true})
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		v = decodeJSON(rec)
		Expect(v).To(HaveKeyWithValue("selected", true))
		Expect(v).To(HaveKeyWithValue("active", true))
		Expect(v).To(HaveKeyWithValue("consent", "ask"))

		rows := decodeJSON(s.do("root", http.MethodGet, "/api/chats/"+id+"/addons", nil))
		Expect(rows).To(HaveKeyWithValue("commands_isolation", "host"))
		Expect(rows).To(HaveKeyWithValue("commands_provider", "builtin"))
		Expect(rows).To(HaveKeyWithValue("commands_host_chosen", true))
		Expect(addonRows(rows)).To(HaveKey("sandbox"))

		// Another chat keeps the Sandbox.
		rows = decodeJSON(s.do("root", http.MethodGet, "/api/chats/"+other+"/addons", nil))
		Expect(rows).NotTo(HaveKey("commands_host_chosen"))
		Expect(rows).To(HaveKeyWithValue("commands_provider", "sandbox"))

		rec = s.do("root", http.MethodPut, "/api/chats/"+id+"/host-commands", map[string]any{"enabled": false})
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(decodeJSON(rec)).To(HaveKeyWithValue("selected", false))
	})

	It("refuses a person who is not an administrator", func() {
		id := s.create("alice")
		rec := s.do("alice", http.MethodPut, "/api/chats/"+id+"/host-commands", map[string]any{"enabled": true})
		Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
		v := decodeJSON(s.do("alice", http.MethodGet, "/api/chats/"+id+"/host-commands", nil))
		Expect(v).To(HaveKeyWithValue("allowed", false))
		Expect(v).To(HaveKeyWithValue("selected", false))
		rec = s.do("alice", http.MethodPost, "/api/chats", map[string]any{"model": "test-model", "host_commands": true})
		Expect(rec.Code).To(Equal(http.StatusForbidden), rec.Body.String())
	})

	It("refuses when the server does not run commands on this machine", func() {
		mode = hostexec.ModeOff
		id := s.create("root")
		rec := s.do("root", http.MethodPut, "/api/chats/"+id+"/host-commands", map[string]any{"enabled": true})
		Expect(rec.Code).To(Equal(http.StatusConflict), rec.Body.String())
		Expect(decodeJSON(rec)["error"]).To(HaveKeyWithValue("type", "host_commands_off"))
	})

	It("starts a chat with the choice, and says what a new chat may choose", func() {
		Expect(decodeJSON(s.do("root", http.MethodGet, "/api/chats/host-commands", nil))).To(HaveKeyWithValue("allowed", true))
		Expect(decodeJSON(s.do("alice", http.MethodGet, "/api/chats/host-commands", nil))).To(HaveKeyWithValue("allowed", false))
		rec := s.do("root", http.MethodPost, "/api/chats", map[string]any{"model": "test-model", "host_commands": true})
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		id := decodeJSON(rec)["id"].(string)
		Expect(decodeJSON(s.do("root", http.MethodGet, "/api/chats/"+id+"/host-commands", nil))).To(HaveKeyWithValue("selected", true))
	})

	It("hides another user's chat", func() {
		id := s.create("root")
		Expect(s.do("alice", http.MethodGet, "/api/chats/"+id+"/host-commands", nil).Code).To(Equal(http.StatusNotFound))
		Expect(s.do("alice", http.MethodPut, "/api/chats/"+id+"/host-commands", map[string]any{"enabled": true}).Code).NotTo(Equal(http.StatusOK))
	})
})
