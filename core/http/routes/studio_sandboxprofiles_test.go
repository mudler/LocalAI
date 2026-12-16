//go:build auth

package routes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/sandboxpolicy"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// customAddons is a Sandbox that takes custom profiles and records what it was
// asked to prepare.
type customAddons struct {
	routeAddons
	prepared *[]string
	backend  *string
}

func (customAddons) Tools(context.Context, string) ([]studio.AddonTool, error) {
	return []studio.AddonTool{
		{Name: "addon__sandbox__bash", AddonID: "sandbox", Action: true, Shadows: "bash", Execution: &contract.ExecutionDescriptor{
			Class: contract.ExecutionClassCommands, Title: "Sandbox", CustomProfiles: true,
			Profiles: []contract.ExecutionProfile{{ID: "base", Title: "Base", Description: "The usual tools."}}}},
		{Name: "addon__sandbox__status", AddonID: "sandbox"},
	}, nil
}

func (c customAddons) CallProvider(context.Context, string, string, json.RawMessage) (string, error) {
	return `{"setting":"auto","active":"` + *c.backend + `"}`, nil
}

func (c customAddons) PrepareProfile(_ context.Context, _, _, _, profile string) error {
	*c.prepared = append(*c.prepared, profile)
	return nil
}

var _ = Describe("Chats Sandbox profile preparation", func() {
	var (
		s        *studioServer
		prepared []string
		backend  string
	)
	const path = "/api/chats/admin/sandbox-profiles/"
	BeforeEach(func() {
		prepared, backend = nil, "gvisor"
		s = newStudioServerWith(newTestFiles(), func(d *studio.Deps) {
			d.IsAdmin = func(_ context.Context, user string) bool { return user == "root" }
			d.AddonTools = customAddons{prepared: &prepared, backend: &backend}
			d.SandboxCustomProfiles = func(context.Context) ([]sandboxpolicy.CustomProfile, error) {
				return []sandboxpolicy.CustomProfile{{ID: "golang", Title: "Go", Description: "Go.", Tools: []string{"go"},
					Image: "registry.example/go@sha256:" + strings.Repeat("a", 64)}}, nil
			}
		})
	})

	It("is for administrators only", func() {
		Expect(s.do("", http.MethodPost, path+"golang/prepare", nil).Code).To(Equal(http.StatusUnauthorized))
		Expect(s.do("alice", http.MethodPost, path+"golang/prepare", nil).Code).To(Equal(http.StatusForbidden))
		Expect(prepared).To(BeEmpty())
	})

	It("accepts the preparation of a custom profile", func() {
		rec := s.do("root", http.MethodPost, path+"golang/prepare", nil)
		Expect(rec.Code).To(Equal(http.StatusAccepted), rec.Body.String())
		Expect(prepared).To(Equal([]string{"golang"}))
	})

	It("refuses a shipped or unknown profile", func() {
		for _, id := range []string{"base", "nope"} {
			rec := s.do("root", http.MethodPost, path+id+"/prepare", nil)
			Expect(rec.Code).To(Equal(http.StatusBadRequest), rec.Body.String())
			Expect(rec.Body.String()).To(ContainSubstring("sandbox_profile_unknown"))
		}
		Expect(prepared).To(BeEmpty())
	})

	It("explains a refusal without speaking of a chat", func() {
		backend = "host"
		rec := s.do("root", http.MethodPost, path+"golang/prepare", nil)
		Expect(rec.Code).To(Equal(http.StatusConflict), rec.Body.String())
		Expect(rec.Body.String()).To(ContainSubstring("no_sandbox_profiles"))
		Expect(rec.Body.String()).To(ContainSubstring("no sandbox here can prepare custom profiles"))
		Expect(rec.Body.String()).NotTo(ContainSubstring("chat"))
	})

	It("marks the custom profiles in the administrator's view", func() {
		rec := s.do("root", http.MethodGet, "/api/chats/admin/sandbox-profiles", nil)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		v := decodeJSON(rec)
		Expect(v).To(HaveKeyWithValue("custom_supported", true))
		Expect(v["profiles"]).To(HaveExactElements(
			Not(HaveKey("custom")),
			HaveKeyWithValue("custom", true)))
	})
})
