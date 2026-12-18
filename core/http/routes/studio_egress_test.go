//go:build auth

package routes_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/egress"
	"github.com/mudler/LocalAI/core/services/studio/egress/audit"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Chats Sandbox network routes", func() {
	var (
		s     *studioServer
		chats store.Store
		lines audit.Store
	)
	BeforeEach(func() {
		lines, _ = audit.NewJSON("")
		Expect(lines.Add(context.Background(), audit.Event{User: "alice", Chat: "c1", Host: "evil.example", Port: 443, Kind: "connect", Verdict: "block", Reason: "off", At: time.Now()})).To(Succeed())
		s = newStudioServerWith(newTestFiles(), func(d *studio.Deps) {
			chats = d.Store
			d.IsAdmin = func(_ context.Context, user string) bool { return user == "root" }
			d.AddonTools = networkPolicyAddons{}
			d.EgressAudit = lines
			d.EgressSettings = func(context.Context) (egress.Settings, error) {
				return egress.Settings{Ceiling: egress.PresetRegistries, ExtraRegistries: []string{"mirror.example.org"}, AllowedDestinations: map[string][]egress.AllowedHost{"sandbox": {{Host: "git.example", Port: 22}, {Host: "git.example", Port: 8443}}}}, nil
			}
		})
	})

	DescribeTable("require authentication",
		func(method, path string) {
			Expect(s.do("", method, path, nil).Code).To(Equal(http.StatusUnauthorized))
		},
		Entry("view", http.MethodGet, "/api/chats/c1/egress"),
		Entry("draft view", http.MethodGet, "/api/chats/draft/egress"),
		Entry("preset", http.MethodPut, "/api/chats/c1/egress"),
		Entry("remove destination denial", http.MethodDelete, "/api/chats/c1/egress/destination-denials/git.example/22"),
		Entry("destination denial", http.MethodPut, "/api/chats/c1/egress/destination-denials/git.example/22"),
		Entry("rule", http.MethodDelete, "/api/chats/c1/egress/rules/example.com/443"),
		Entry("consent", http.MethodPost, "/api/chats/c1/egress/consent"),
		Entry("admin view", http.MethodGet, "/api/chats/admin/egress"),
		Entry("audit", http.MethodGet, "/api/chats/admin/egress/events"),
	)

	It("shows the network a new chat would start with, before the chat exists", func() {
		rec := s.do("alice", http.MethodGet, "/api/chats/draft/egress?model=test-model", nil)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		v := decodeJSON(rec)
		Expect(v).To(HaveKeyWithValue("preset", "off"))
		Expect(v).To(HaveKeyWithValue("ceiling", "registries"))
		Expect(v).To(HaveKeyWithValue("effective", "off"))
		Expect(v).To(HaveKeyWithValue("applies", false))
		Expect(v).To(HaveKeyWithValue("addon", "sandbox"))
		Expect(v["registries"]).To(ContainElement(HaveKeyWithValue("id", "extra")))
		Expect(v["rules"]).To(BeEmpty())
		Expect(v["cards"]).To(BeEmpty())
		// It is not a chat: the id "draft" does not shadow the route.
		Expect(s.do("alice", http.MethodGet, "/api/chats/draft/egress?agent_id=nope", nil).Code).To(Equal(http.StatusNotFound))
	})

	It("takes the preset with the request that creates a chat, with the same checks", func() {
		create := func(body map[string]any) *httptest.ResponseRecorder {
			body["model"] = "test-model"
			return s.do("alice", http.MethodPost, "/api/chats", body)
		}
		rec := create(map[string]any{"network": "registries"})
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		id := decodeJSON(rec)["id"].(string)
		Expect(decodeJSON(s.do("alice", http.MethodGet, "/api/chats/"+id+"/egress", nil))).To(HaveKeyWithValue("preset", "registries"))
		for _, preset := range []string{"all", "wide"} {
			Expect(create(map[string]any{"network": preset}).Code).To(Equal(http.StatusBadRequest), preset)
		}
		// This server has no add-on with profiles.
		Expect(create(map[string]any{"sandbox_profile": "media"}).Code).To(Equal(s.do("alice", http.MethodPut, "/api/chats/"+id+"/sandbox-profile", map[string]any{"profile": "media"}).Code))
		Expect(decodeJSON(s.do("alice", http.MethodGet, "/api/chats", nil))["conversations"]).To(HaveLen(1))
	})

	It("shows and sets the preset of a chat up to the ceiling, for its owner only", func() {
		id := s.create("alice")
		rec := s.do("alice", http.MethodGet, "/api/chats/"+id+"/egress", nil)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		v := decodeJSON(rec)
		Expect(v).To(HaveKeyWithValue("preset", "off"))
		Expect(v).To(HaveKeyWithValue("ceiling", "registries"))
		// Declared controls draw the row; neither isolation nor the control proves enforcement.
		Expect(v).To(HaveKeyWithValue("applies", false))
		Expect(v).To(HaveKeyWithValue("addon", "sandbox"))
		Expect(v["registries"]).To(ContainElement(HaveKeyWithValue("id", "extra")))

		rec = s.do("alice", http.MethodPut, "/api/chats/"+id+"/egress", map[string]any{"preset": "all"})
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
		Expect(rec.Body.String()).To(ContainSubstring("egress_above_ceiling"))
		rec = s.do("alice", http.MethodPut, "/api/chats/"+id+"/egress", map[string]any{"preset": "wide"})
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
		rec = s.do("alice", http.MethodPut, "/api/chats/"+id+"/egress", map[string]any{"preset": "registries"})
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(decodeJSON(rec)).To(HaveKeyWithValue("effective", "registries"))

		Expect(s.do("bob", http.MethodGet, "/api/chats/"+id+"/egress", nil).Code).To(Equal(http.StatusNotFound))
		Expect(s.do("bob", http.MethodPut, "/api/chats/"+id+"/egress", map[string]any{"preset": "off"}).Code).To(Equal(http.StatusNotFound))
	})

	It("lets the chat owner block and unblock a configured destination but not grant one", func() {
		id := s.create("alice")
		base := "/api/chats/" + id + "/egress"
		path := base + "/destination-denials/"
		view := func() map[string]any { return decodeJSON(s.do("alice", http.MethodGet, base, nil)) }
		Expect(view()["allowed_destinations"]).To(ConsistOf("git.example:22", "git.example:8443"))
		Expect(s.do("alice", http.MethodPut, path+"git.example/22", nil).Code).To(Equal(http.StatusBadRequest))
		Expect(s.do("alice", http.MethodPut, path+"git.example/22?provider=other", nil).Code).To(Equal(http.StatusBadRequest))
		Expect(s.do("bob", http.MethodPut, path+"git.example/22?provider=sandbox", nil).Code).To(Equal(http.StatusNotFound))
		Expect(s.do("alice", http.MethodPut, path+"other.example/22?provider=sandbox", nil).Code).To(Equal(http.StatusBadRequest))
		Expect(s.do("alice", http.MethodPut, path+"git.example/8443?provider=sandbox", map[string]any{"allow": true}).Code).To(Equal(http.StatusNoContent))
		ordinary := egress.Rule{Host: "git.example", Port: 8443, Card: "ordinary"}
		Expect(chats.UpdateEgress(context.Background(), "alice", id, func(st *egress.ChatState) error { return st.PutRule(ordinary) })).To(Succeed())
		Expect(view()["rules"]).To(ConsistOf(SatisfyAll(HaveKeyWithValue("provider", "sandbox"), HaveKeyWithValue("destination_deny", true)), Not(HaveKey("destination_deny"))))
		Expect(s.do("bob", http.MethodDelete, path+"git.example/8443?provider=sandbox", nil).Code).To(Equal(http.StatusNotFound))
		Expect(s.do("alice", http.MethodDelete, path+"git.example/8443?provider=sandbox", nil).Code).To(Equal(http.StatusNoContent))
		Expect(view()["rules"]).To(ConsistOf(Not(HaveKey("destination_deny"))))
		Expect(s.do("alice", http.MethodPut, path+"git.example/8443?provider=sandbox", nil).Code).To(Equal(http.StatusNoContent))
		Expect(s.do("alice", http.MethodDelete, base+"/rules/git.example/8443", nil).Code).To(Equal(http.StatusNoContent))
		Expect(view()["rules"]).To(ConsistOf(HaveKeyWithValue("destination_deny", true)))
	})
	It("removes a rule, and says when there is none", func() {
		id := s.create("alice")
		Expect(chats.UpdateEgress(context.Background(), "alice", id, func(st *egress.ChatState) error {
			st.PutRule(egress.Rule{Host: "example.com", Port: 443, Allow: true})
			return nil
		})).To(Succeed())
		rec := s.do("alice", http.MethodGet, "/api/chats/"+id+"/egress", nil)
		rules := decodeJSON(rec)["rules"].([]any)
		Expect(rules).To(ConsistOf(SatisfyAll(HaveKeyWithValue("host", "example.com"), HaveKeyWithValue("above_limit", true))))
		Expect(s.do("bob", http.MethodDelete, "/api/chats/"+id+"/egress/rules/example.com/443", nil).Code).To(Equal(http.StatusNotFound))
		Expect(s.do("alice", http.MethodDelete, "/api/chats/"+id+"/egress/rules/example.com/443", nil).Code).To(Equal(http.StatusNoContent))
		Expect(s.do("alice", http.MethodDelete, "/api/chats/"+id+"/egress/rules/example.com/443", nil).Code).To(Equal(http.StatusNotFound))
		Expect(s.do("alice", http.MethodDelete, "/api/chats/"+id+"/egress/rules/example.com/0", nil).Code).To(Equal(http.StatusBadRequest))
	})

	It("keeps the settings view and the audit for administrators", func() {
		for _, p := range []string{"/api/chats/admin/egress", "/api/chats/admin/egress/events"} {
			Expect(s.do("alice", http.MethodGet, p, nil).Code).To(Equal(http.StatusForbidden), p)
		}
		rec := s.do("root", http.MethodGet, "/api/chats/admin/egress", nil)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		v := decodeJSON(rec)
		Expect(v).To(HaveKeyWithValue("ceiling", "registries"))
		Expect(v).To(HaveKeyWithValue("audit_days", BeNumerically("==", 30)))
		Expect(v).To(HaveKeyWithValue("blocked_24h", BeNumerically("==", 1)))
		Expect(v["extra_registries"]).To(Equal([]any{"mirror.example.org"}))

		rec = s.do("root", http.MethodGet, "/api/chats/admin/egress/events?verdict=block&user=alice", nil)
		Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
		Expect(decodeJSON(rec)["events"]).To(ConsistOf(HaveKeyWithValue("host", "evil.example")))
	})

	It("answers a card of the owner's chat, and refuses what it may not", func() {
		id := s.create("alice")
		Expect(chats.UpdateEgress(context.Background(), "alice", id, func(st *egress.ChatState) error {
			st.PutCard(egress.Card{ID: "k1", Host: "pypi.org", Port: 443, Kind: "connect", State: egress.CardPending, AskedAt: time.Now()})
			st.PutCard(egress.Card{ID: "k2", Host: "10.0.0.5", Port: 443, Kind: "connect", State: egress.CardPending, Private: true, AskedAt: time.Now()})
			return nil
		})).To(Succeed())
		path := "/api/chats/" + id + "/egress/consent"
		Expect(s.do("alice", http.MethodPost, path, map[string]any{"id": "k1", "decision": "maybe"}).Code).To(Equal(http.StatusBadRequest))
		Expect(s.do("alice", http.MethodPost, path, map[string]any{"id": "nope", "decision": "once"}).Code).To(Equal(http.StatusNotFound))
		Expect(s.do("bob", http.MethodPost, path, map[string]any{"id": "k1", "decision": "once"}).Code).To(Equal(http.StatusNotFound))
		Expect(s.do("alice", http.MethodPost, path, map[string]any{"id": "k2", "decision": "once"}).Code).To(Equal(http.StatusForbidden), "a private host needs an administrator")
		rec := s.do("alice", http.MethodPost, path, map[string]any{"id": "k1", "decision": "chat"})
		Expect(rec.Code).To(Equal(http.StatusNoContent), rec.Body.String())
		Expect(s.do("alice", http.MethodPost, path, map[string]any{"id": "k1", "decision": "chat"}).Code).To(Equal(http.StatusNoContent), "the same answer twice is one answer")
		rec = s.do("alice", http.MethodPost, path, map[string]any{"id": "k1", "decision": "deny"})
		Expect(rec.Code).To(Equal(http.StatusConflict))
		Expect(decodeJSON(rec)["error"]).To(HaveKeyWithValue("type", "already_answered"))
		rules := decodeJSON(s.do("alice", http.MethodGet, "/api/chats/"+id+"/egress", nil))["rules"].([]any)
		Expect(rules).To(ConsistOf(SatisfyAll(HaveKeyWithValue("host", "pypi.org"), HaveKeyWithValue("allow", true))))
	})

	It("names the limit when a card asks for a host it does not admit, on every answer", func() {
		id := s.create("alice")
		Expect(chats.UpdateEgress(context.Background(), "alice", id, func(st *egress.ChatState) error {
			st.PutCard(egress.Card{ID: "k3", Host: "evil.example", Port: 443, Kind: "connect", State: egress.CardPending, AskedAt: time.Now()})
			return nil
		})).To(Succeed())
		cards := decodeJSON(s.do("alice", http.MethodGet, "/api/chats/"+id+"/egress", nil))["cards"].([]any)
		Expect(cards).To(ConsistOf(HaveKeyWithValue("above_ceiling", true)))
		path := "/api/chats/" + id + "/egress/consent"
		for range 2 {
			rec := s.do("alice", http.MethodPost, path, map[string]any{"id": "k3", "decision": "once"})
			Expect(rec.Code).To(Equal(http.StatusBadRequest), rec.Body.String())
			Expect(decodeJSON(rec)["error"]).To(HaveKeyWithValue("type", "egress_above_ceiling"))
		}
	})
})

// Only this fixture declares enforcement of the host network policy.
type networkPolicyAddons struct{ routeAddons }

func (networkPolicyAddons) Network(_ context.Context, _, id string) (studio.AddonNetwork, bool) {
	return studio.AddonNetwork{ExactDestinations: true}, id == "sandbox"
}

func (networkPolicyAddons) Controls(_ context.Context, _, addon string) []string {
	if addon == "sandbox" {
		return []string{contract.ControlNetworkPolicy}
	}
	return nil
}
