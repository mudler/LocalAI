// SPDX-License-Identifier: MIT
//go:build auth

package routes_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/schema"
)

var _ = Describe("the automations of a user", func() {
	var s *studioServer
	BeforeEach(func() { s = newStudioServer() })

	const secret = "pasted-secret-0123456789"
	create := func(body map[string]any) (*httptest.ResponseRecorder, schema.ChatsTriggerCreated) {
		base := map[string]any{"name": "Bookings", "prompt": "Reply.", "kind": "event", "source": "webhook", "model": "test-model", "enabled": true}
		for k, v := range body {
			base[k] = v
		}
		rec := s.do("alice", http.MethodPost, "/api/chats/triggers", base)
		var out schema.ChatsTriggerCreated
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec, out
	}
	call := func(id, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/chats/triggers/"+id+"/hook", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+secret)
		rec := httptest.NewRecorder()
		s.e.ServeHTTP(rec, req)
		return rec
	}

	It("keeps a pasted secret, conditions and fields, and lists the automation", func() {
		rec, made := create(map[string]any{"secret": secret,
			"conditions": []map[string]any{{"path": "kind", "op": "is", "value": "room"}},
			"fields":     []map[string]any{{"path": "kind", "type": "text", "required": true}}})
		Expect(rec.Code).To(Equal(http.StatusCreated), rec.Body.String())
		Expect(made.Secret).To(Equal(secret))
		Expect(made.Conditions).To(HaveLen(1))
		Expect(made.Fields).To(HaveLen(1))
		Expect(call(made.ID, `{"kind":"desk"}`).Body.String()).To(ContainSubstring(`{"run":""}`))
		Expect(call(made.ID, `{"kind":"room"}`).Body.String()).NotTo(ContainSubstring(`{"run":""}`))

		var list schema.ChatsAutomationList
		got := s.do("alice", http.MethodGet, "/api/chats/automations", nil)
		Expect(got.Code).To(Equal(http.StatusOK))
		Expect(got.Body.String()).NotTo(ContainSubstring(secret))
		Expect(json.Unmarshal(got.Body.Bytes(), &list)).To(Succeed())
		Expect(list.Automations).To(HaveLen(1))
		Expect(list.Automations[0].Start).To(Equal("webhook"))
		Expect(list.Automations[0].Does).To(Equal("ask"))

		// An update that leaves them out keeps them; an empty list clears.
		body := map[string]any{"name": "Bookings", "prompt": "Reply.", "kind": "event", "source": "webhook", "model": "test-model", "enabled": true}
		up := s.do("alice", http.MethodPut, "/api/chats/triggers/"+made.ID, body)
		Expect(up.Body.String()).To(ContainSubstring(`"conditions"`))
		body["conditions"] = []any{}
		up = s.do("alice", http.MethodPut, "/api/chats/triggers/"+made.ID, body)
		Expect(up.Body.String()).NotTo(ContainSubstring(`"conditions"`))
	})

	It("refuses a short secret and a bad pattern", func() {
		rec, _ := create(map[string]any{"secret": "short"})
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
		rec, _ = create(map[string]any{"conditions": []map[string]any{{"path": "a", "op": "matches", "value": "("}}})
		Expect(rec.Code).To(Equal(http.StatusBadRequest))
		_, made := create(nil)
		Expect(made.Secret).NotTo(BeEmpty())
		bad := s.do("alice", http.MethodPost, "/api/chats/triggers/"+made.ID+"/secret", map[string]any{"secret": "short"})
		Expect(bad.Code).To(Equal(http.StatusBadRequest))
		ok := s.do("alice", http.MethodPost, "/api/chats/triggers/"+made.ID+"/secret", map[string]any{"secret": secret})
		Expect(ok.Body.String()).To(ContainSubstring(secret))
	})

	It("keeps a test request instead of running it, for its owner only", func() {
		_, made := create(map[string]any{"secret": secret})
		path := "/api/chats/triggers/" + made.ID + "/sample"
		Expect(s.do("bob", http.MethodPost, path, nil).Code).NotTo(Equal(http.StatusOK))
		Expect(s.do("alice", http.MethodPost, path, nil).Body.String()).To(ContainSubstring(`"waiting"`))
		Expect(call(made.ID, `{"name":"Noor"}`).Body.String()).To(ContainSubstring(`{"run":""}`))
		got := s.do("alice", http.MethodGet, path, nil).Body.String()
		Expect(got).To(ContainSubstring(`"received"`))
		Expect(got).To(ContainSubstring("Noor"))
		Expect(s.do("alice", http.MethodDelete, path, nil).Code).To(Equal(http.StatusNoContent))
		Expect(call(made.ID, `{"name":"Lea"}`).Body.String()).NotTo(ContainSubstring(`{"run":""}`))
	})

	It("needs a signed-in user", func() {
		Expect(s.do("", http.MethodGet, "/api/chats/automations", nil).Code).To(Equal(http.StatusUnauthorized))
	})
})
