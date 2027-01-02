package schema_test

import (
	"encoding/json"

	. "github.com/mudler/LocalAI/core/schema"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("AnthropicRequest.PassthroughJSON", func() {
	const body = `{
		"model": "m", "max_tokens": 10, "stream": true,
		"system": [{"type": "text", "text": "be brief", "cache_control": {"type": "ephemeral"}}],
		"messages": [{"role": "user", "content": [{"type": "text", "text": "my secret", "cache_control": {"type": "ephemeral"}}]}],
		"tools": [{"type": "web_search_20250305", "name": "web_search", "max_uses": 3},
			{"name": "t", "input_schema": {"type": "object"}, "cache_control": {"type": "ephemeral"}}],
		"tool_choice": {"type": "auto"},
		"thinking": {"type": "adaptive", "display": "summarized"},
		"output_config": {"effort": "low"},
		"context_management": {"edits": []}
	}`
	decode := func(s string) *AnthropicRequest {
		req := &AnthropicRequest{}
		ExpectWithOffset(1, json.Unmarshal([]byte(s), req)).To(Succeed())
		return req
	}
	fields := func(req *AnthropicRequest) map[string]any {
		out, err := req.PassthroughJSON()
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		var m map[string]any
		ExpectWithOffset(1, json.Unmarshal(out, &m)).To(Succeed())
		return m
	}

	It("returns an unchanged request as it came", func() {
		out, err := decode(body).PassthroughJSON()
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(MatchJSON(body))
	})

	It("takes changed fields from the struct and keeps the rest", func() {
		req := decode(body)
		req.Model, req.Tools, req.ToolChoice = "other", nil, nil
		m := fields(req)
		Expect(m).To(HaveKeyWithValue("model", "other"))
		Expect(m).NotTo(HaveKey("tools"))
		Expect(m).NotTo(HaveKey("tool_choice"))
		Expect(m).To(HaveKey("output_config"))
	})

	It("returns only known fields once the messages were redacted", func() {
		req := decode(`{"model":"m","max_tokens":1,"messages":[{"role":"user","content":"my secret"}],"safeguards":["my secret"]}`)
		req.Messages[0].Content = "[REDACTED]"
		out, err := req.PassthroughJSON()
		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(MatchJSON(`{"model":"m","max_tokens":1,"messages":[{"role":"user","content":"[REDACTED]"}]}`))
	})

	It("adds no field the client did not send", func() {
		req := decode(`{"model":"m","messages":[{"role":"user","content":"my secret"}]}`)
		Expect(fields(req)).NotTo(HaveKey("max_tokens"))
		req.Messages[0].Content = "[REDACTED]"
		Expect(fields(req)).NotTo(HaveKey("max_tokens"))
	})

	It("does not let a second spelling of a field past the struct", func() {
		m := fields(decode(`{"model":"m","max_tokens":1,"messages":[{"role":"user","content":"unseen"}],"Messages":[{"role":"user","content":"seen"}],"Tools":[{"name":"t","input_schema":{}}]}`))
		Expect(m).NotTo(HaveKey("Messages"))
		Expect(m).NotTo(HaveKey("Tools"))
		Expect(m).To(HaveKey("tools"))
		Expect(m["messages"]).To(Equal([]any{map[string]any{"role": "user", "content": "seen"}}))
	})

	It("does not forward a second spelling of a message field, which was not scanned", func() {
		req := decode(`{"model":"m","max_tokens":1,"messages":[{"role":"user","content":"unscanned","Content":"scanned"}]}`)
		Expect(req.Messages[0].Content).To(Equal("scanned"))
		Expect(fields(req)["messages"]).To(Equal([]any{map[string]any{"role": "user", "content": "scanned"}}))
	})

	It("marshals a request that was built in code", func() {
		Expect(fields(&AnthropicRequest{Model: "m", MaxTokens: 1})).To(HaveKeyWithValue("model", "m"))
	})
})
