// SPDX-License-Identifier: MIT
package cloudproxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/cloudproxy/modelauth"
	"github.com/mudler/LocalAI/pkg/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ChatGPT Responses adapter", func() {
	It("reports a missing connection before sending any request upstream", func() {
		svc, err := modelauth.New(nil, GinkgoT().TempDir(), func(context.Context) ([]byte, error) { return make([]byte, 32), nil })
		Expect(err).NotTo(HaveOccurred())
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), rec)
		var cfg config.ModelConfig
		cfg.Name, cfg.Backend = "my-model", model.CloudProxyBackend
		cfg.Proxy.OAuth, cfg.Proxy.UpstreamModel = "openai", "example"
		handler := WithAuthorization(svc)(func(c echo.Context) error { return AuthorizedChat(c, &cfg, &schema.OpenAIRequest{}) })
		Expect(handler(c)).To(Succeed())
		Expect(rec.Code).To(Equal(http.StatusPreconditionRequired))
		Expect(rec.Header().Get(model.CloudAuthorizationHeader)).To(Equal(cfg.Name))
		Expect(rec.Body.String()).To(ContainSubstring("cloud_authorization"))
	})
	It("sends only stateless streaming input including prior calls and results", func() {
		var req schema.OpenAIRequest
		Expect(json.Unmarshal([]byte(`{"model":"alias","store":true,"max_tokens":10,"messages":[{"role":"system","content":"rules"},{"role":"user","content":"hello"},{"role":"assistant","tool_calls":[{"id":"a","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"a","content":"data"}],"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}]}`), &req)).To(Succeed())
		body, err := responsesBody(&req, "real")
		Expect(err).NotTo(HaveOccurred())
		Expect(body).To(MatchJSON(`{"model":"real","store":false,"stream":true,"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"function","name":"lookup","parameters":{"type":"object"},"strict":false,"description":""}]},{"role":"developer","content":"rules"},{"role":"user","content":"hello"},{"type":"function_call","name":"lookup","call_id":"a","arguments":"{}"},{"type":"function_call_output","call_id":"a","output":"data"}]}`))
	})
	const events = "data: " + `{"type":"response.created"}` + "\n\ndata: " + `{"type":"response.output_text.delta","delta":"hello"}` + "\n\ndata: " + `{"type":"response.output_item.done","item":{"type":"function_call","name":"lookup","arguments":"{}","call_id":"a"}}` + "\n\n"
	const done = "data: " + `{"type":"response.completed","response":{"usage":{"input_tokens":3,"output_tokens":5,"total_tokens":8}}}` + "\n\n"
	run := func(stream bool, s string) (string, error) {
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/", nil), rec)
		err := writeChatResponse(c, &schema.OpenAIRequest{Stream: stream, StreamOptions: &schema.StreamOptions{IncludeUsage: true}}, &http.Response{Body: io.NopCloser(strings.NewReader(s))})
		return rec.Body.String(), err
	}
	It("returns text and whole tool calls in both chat formats", func() {
		for _, stream := range []bool{false, true} {
			body, err := run(stream, events+done)
			Expect(err).NotTo(HaveOccurred())
			Expect(body).To(ContainSubstring(`"content":"hello"`))
			Expect(body).To(ContainSubstring(`"name":"lookup"`))
			Expect(body).To(ContainSubstring(`"finish_reason":"tool_calls"`))
			Expect(body).To(ContainSubstring(`"total_tokens":8`))
			Expect(strings.Contains(body, "[DONE]")).To(Equal(stream))
		}
	})
	It("does not report success when upstream disappears", func() {
		body, err := run(true, events)
		Expect(err).To(HaveOccurred())
		Expect(body).NotTo(ContainSubstring("[DONE]"))
	})
})
