// SPDX-License-Identifier: MIT
package openresponses

import (
	"context"
	"encoding/json"
	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/cloudproxy"
	"github.com/mudler/LocalAI/core/services/cloudproxy/modelauth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"net/http"
	"net/http/httptest"
	"strings"
)

var _ = Describe("Cloud Responses", func() {
	const delta = "data: " + `{"type":"response.output_text.delta","delta":"answer","sequence_number":1}` + "\n\n"
	const completed = "data: " + `{"type":"response.completed","response":{"id":"upstream","model":"remote","status":"completed","output":[{"type":"function_call","name":"lookup","arguments":"{}","call_id":"c"}],"provider_extra":true}}` + "\n\n"
	It("keeps the native result and resolves a stored call only for its owner", func() {
		store := NewResponseStore(0)
		DeferCleanup(store.Close)
		turn := cloudTurn{id: "local", owner: "owner", input: &schema.OpenResponsesRequest{Model: "alias", Input: "question"}, store: store, persist: true}
		var replies []string
		Expect(turn.consume(strings.NewReader(delta+completed), func(_ string, data json.RawMessage, _ bool) error {
			replies = append(replies, string(data))
			return nil
		})).To(Succeed())
		Expect(replies).To(HaveLen(1))
		Expect(replies[0]).To(ContainSubstring(`"provider_extra":true`))
		Expect(replies[0]).To(ContainSubstring(`"model":"alias"`))
		Expect(replies[0]).To(ContainSubstring(`"id":"local"`))
		Expect(replies[0]).NotTo(ContainSubstring("upstream"))
		sources := []previousResponseStoreSource{{store: store}}
		_, _, err := previousChain(sources, "local", "other")
		Expect(err).To(HaveOccurred())
		chain, _, err := previousChain(sources, "local", "owner")
		Expect(err).NotTo(HaveOccurred())
		input := &schema.OpenResponsesRequest{Model: "alias", PreviousResponseID: "local", Input: []any{map[string]any{"type": "function_call_output", "call_id": "c", "output": "ok"}}}
		body, err := cloudBody(input, chain, "owner")
		Expect(err).NotTo(HaveOccurred())
		Expect(string(body)).NotTo(ContainSubstring("previous_response_id"))
		var req schema.OpenResponsesRequest
		Expect(json.Unmarshal(body, &req)).To(Succeed())
		items := req.Input.([]any)
		Expect(items).To(HaveLen(3))
		Expect(items[0]).To(HaveKeyWithValue("content", "question"))
		Expect(items[1]).To(HaveKeyWithValue("type", "function_call"))
		Expect(items[2]).To(HaveKeyWithValue("output", "ok"))
		Expect(input.Input).To(HaveLen(1))
	})
	It("streams native events without storage and detects truncation", func() {
		turn := cloudTurn{id: "local", input: &schema.OpenResponsesRequest{Model: "alias", Stream: true}}
		var kinds []string
		emit := func(kind string, data json.RawMessage, terminal bool) error {
			kinds = append(kinds, kind)
			if terminal {
				Expect(string(data)).To(ContainSubstring(`"store":false`))
			}
			return nil
		}
		Expect(turn.consume(strings.NewReader(delta+completed), emit)).To(Succeed())
		Expect(kinds).To(Equal([]string{"response.output_text.delta", "response.completed"}))
		Expect(turn.consume(strings.NewReader(delta), emit)).To(HaveOccurred())
	})
	It("preserves native text formatting without forwarding local state", func() {
		var input schema.OpenResponsesRequest
		Expect(json.Unmarshal([]byte(`{"model":"alias","input":"hello","text":{"format":{"type":"json_schema","name":"foo"}},"metadata":{"key":"private"},"previous_response_id":"local","background":true}`), &input)).To(Succeed())
		body, err := cloudBody(&input, nil, "owner")
		Expect(err).NotTo(HaveOccurred())
		Expect(body).To(MatchJSON(`{"model":"alias","input":[{"role":"user","content":"hello"}],"text":{"format":{"type":"json_schema","name":"foo"}}}`))
	})
	It("keeps background output in the existing store with its owner", func() {
		store := NewResponseStore(0)
		DeferCleanup(store.Close)
		input := &schema.OpenResponsesRequest{Model: "alias", Input: "hello"}
		turn := cloudTurn{id: "bg", owner: "owner", input: input, store: store, persist: true, background: true}
		store.StoreBackgroundOwned("bg", input, &schema.ORResponseResource{ID: "bg", Status: "in_progress"}, func() {}, false, "owner")
		Expect(turn.consume(strings.NewReader(completed), func(string, json.RawMessage, bool) error { return nil })).To(Succeed())
		result, err := store.Get("bg")
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Owner).To(Equal("owner"))
		Expect(result.Response.Status).To(Equal("completed"))
		Expect(result.Response.Background).To(BeTrue())
		Expect(result.Response.Output).To(HaveLen(1))
	})
	It("reaches the shared login check instead of rejecting the protocol", func() {
		service, err := modelauth.New(nil, GinkgoT().TempDir(), func(context.Context) ([]byte, error) { return make([]byte, 32), nil })
		Expect(err).NotTo(HaveOccurred())
		cfg := &config.ModelConfig{Name: "cloud", Backend: "cloud-proxy", Proxy: config.ProxyConfig{OAuth: "openai"}}
		w := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/v1/responses", nil), w)
		c.Set(middleware.CONTEXT_LOCALS_KEY_MODEL_CONFIG, cfg)
		c.Set(middleware.CONTEXT_LOCALS_KEY_LOCALAI_REQUEST, &schema.OpenResponsesRequest{Model: "cloud", Input: "hello"})
		handler := cloudproxy.WithAuthorization(service)(ResponsesEndpoint(nil, nil, nil, config.NewApplicationConfig(), nil))
		Expect(handler(c)).To(Succeed())
		Expect(w.Code).To(Equal(http.StatusPreconditionRequired))
		Expect(w.Body.String()).To(ContainSubstring("cloud_authorization"))
	})
})
