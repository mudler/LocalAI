package session_test

import (
	"encoding/json"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/sashabaranov/go-openai"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

var _ = Describe("TurnTrace.Add", func() {
	const limit = 4 << 20
	msg := func(role, content string) openai.ChatCompletionMessage {
		return openai.ChatCompletionMessage{Role: role, Content: content}
	}
	sys, user := msg("system", "be brief"), msg("user", "hi")
	call := openai.ToolCall{ID: "call-1", Type: openai.ToolTypeFunction, Function: openai.FunctionCall{Name: "read", Arguments: `{"path":"a"}`}}
	reply1 := openai.ChatCompletionMessage{Role: "assistant", ToolCalls: []openai.ToolCall{call}}
	tool := openai.ChatCompletionMessage{Role: "tool", ToolCallID: "call-1", Content: "file text"}
	reply2 := msg("assistant", "done")
	step := func(ms ...openai.ChatCompletionMessage) session.TraceStep {
		return session.TraceStep{Messages: ms}
	}

	It("replaces the last segment when the request extends it", func() {
		t := session.TurnTrace{Turn: 1}
		t.Add(step(sys, user, reply1), limit)
		// Fields other than role, content and the call ids do not count.
		replayed := reply1
		replayed.ReasoningContent = "thought"
		t.Add(step(sys, user, replayed, tool, reply2), limit)
		Expect(t.Segments).To(HaveLen(1))
		Expect(t.Segments[0].Messages).To(HaveLen(5))
		Expect(t.Truncated).To(BeFalse())
	})

	DescribeTable("starts a segment when the history was rewritten",
		func(second ...openai.ChatCompletionMessage) {
			t := session.TurnTrace{Turn: 1}
			t.Add(step(sys, user, reply1), limit)
			t.Add(step(second...), limit)
			Expect(t.Segments).To(HaveLen(2))
			Expect(t.Segments[0].Messages).To(HaveLen(3))
		},
		Entry("summarised", sys, msg("system", "summary"), reply2),
		Entry("shorter", sys, user),
		Entry("another tool call id", sys, user, openai.ChatCompletionMessage{Role: "assistant", ToolCalls: []openai.ToolCall{{ID: "call-2"}}}, tool),
		Entry("another role", sys, msg("assistant", "hi"), reply1, tool),
	)

	It("takes a reply whose calls had no id yet", func() {
		t := session.TurnTrace{Turn: 1}
		unnamed := reply1
		unnamed.ToolCalls = []openai.ToolCall{{Type: openai.ToolTypeFunction, Function: call.Function}}
		t.Add(step(sys, user, unnamed), limit)
		t.Add(step(sys, user, reply1, tool, reply2), limit)
		Expect(t.Segments).To(HaveLen(1))
		Expect(t.Segments[0].Messages[2].ToolCalls[0].ID).To(Equal("call-1"))
	})

	It("does not take a call that lost its id", func() {
		t := session.TurnTrace{Turn: 1}
		t.Add(step(sys, user, reply1), limit)
		t.Add(step(sys, user, openai.ChatCompletionMessage{Role: "assistant", ToolCalls: []openai.ToolCall{{}}}, tool), limit)
		Expect(t.Segments).To(HaveLen(2))
	})

	incomplete := func(ms ...openai.ChatCompletionMessage) session.TraceStep {
		return session.TraceStep{Messages: ms, Incomplete: true}
	}

	DescribeTable("replaces a failed reply when the request is made again",
		func(retry ...openai.ChatCompletionMessage) {
			t := session.TurnTrace{Turn: 1}
			t.Add(incomplete(sys, user, msg("assistant", "par")), limit)
			t.Add(step(retry...), limit)
			Expect(t.Segments).To(Equal([]session.TraceStep{step(retry...)}))
		},
		Entry("and fails with no reply", sys, user),
		Entry("and is answered", sys, user, reply2),
		Entry("with more after it", sys, user, msg("user", "go on"), reply2),
	)

	It("starts a segment when the history was rewritten after a failed reply", func() {
		t := session.TurnTrace{Turn: 1}
		t.Add(incomplete(sys, user, msg("assistant", "par")), limit)
		t.Add(step(sys, msg("system", "summary"), reply2), limit)
		Expect(t.Segments).To(HaveLen(2))
		Expect(t.Segments[0].Incomplete).To(BeTrue())
	})

	It("stops at the limit", func() {
		t := session.TurnTrace{Turn: 1}
		t.Add(step(msg("user", strings.Repeat("x", 300))), 200)
		Expect(t.Truncated).To(BeTrue())
		Expect(t.Segments).To(BeEmpty())
		// A later step that would fit is not added: the record has a hole.
		t.Add(step(user), 200)
		Expect(t.Segments).To(BeEmpty())
	})

	It("applies the limit to the whole trace", func() {
		t := session.TurnTrace{Turn: 1}
		big := msg("user", strings.Repeat("x", 300))
		t.Add(step(big), 600)
		t.Add(step(msg("user", strings.Repeat("y", 300))), 600)
		Expect(t.Truncated).To(BeTrue())
		Expect(t.Segments).To(HaveLen(1))
		raw, err := json.Marshal(t)
		Expect(err).NotTo(HaveOccurred())
		Expect(len(raw)).To(BeNumerically("<=", 600))
	})

	It("omits data URLs", func() {
		const url = "data:image/png;base64,AAAA"
		parts := []openai.ChatMessagePart{
			{Type: openai.ChatMessagePartTypeText, Text: "look at " + url},
			{Type: openai.ChatMessagePartTypeImageURL, ImageURL: &openai.ChatMessageImageURL{URL: url}},
		}
		calls := []openai.ToolCall{{ID: "c", Type: openai.ToolTypeFunction, Function: openai.FunctionCall{Name: "see", Arguments: `{"image":"` + url + `"}`}}}
		ms := []openai.ChatCompletionMessage{
			{Role: "user", MultiContent: parts},
			{Role: "assistant", ToolCalls: calls},
			{Role: "tool", ToolCallID: "c", Content: "made " + url + " for you"},
		}
		t := session.TurnTrace{Turn: 1}
		t.Add(session.TraceStep{Messages: ms}, limit)
		got := t.Segments[0].Messages
		Expect(got[0].MultiContent[1].ImageURL.URL).To(Equal("data:omitted"))
		Expect(got[0].MultiContent[0].Text).To(Equal("look at data:omitted"))
		Expect(got[1].ToolCalls[0].Function.Arguments).To(Equal(`{"image":"data:omitted"}`))
		Expect(got[2].Content).To(Equal("made data:omitted for you"))

		Expect(parts[0].Text).To(Equal("look at " + url))
		Expect(parts[1].ImageURL.URL).To(Equal(url))
		Expect(calls[0].Function.Arguments).To(ContainSubstring(url))
		Expect(ms[2].Content).To(ContainSubstring(url))
	})

	fn := func(name, description string) openai.Tool {
		return openai.Tool{Type: openai.ToolTypeFunction, Function: &openai.FunctionDefinition{Name: name, Description: description}}
	}

	It("keeps the schemas of the tools that a later request no longer has", func() {
		t := session.TurnTrace{Turn: 1}
		t.Add(session.TraceStep{Tools: []openai.Tool{fn("read", "old"), fn("search", "find")}, Messages: []openai.ChatCompletionMessage{user}}, limit)
		t.Add(session.TraceStep{Tools: []openai.Tool{fn("read", "new")}, Messages: []openai.ChatCompletionMessage{user, reply2}}, limit)
		Expect(t.Segments).To(HaveLen(1))
		Expect(t.Segments[0].Tools).To(Equal([]openai.Tool{fn("read", "new"), fn("search", "find")}))
		Expect(t.Segments[0].Messages).To(HaveLen(2))
	})

	It("counts the kept schemas against the limit", func() {
		t := session.TurnTrace{Turn: 1}
		t.Add(session.TraceStep{Tools: []openai.Tool{fn("search", strings.Repeat("x", 300))}, Messages: []openai.ChatCompletionMessage{user}}, 600)
		Expect(t.Truncated).To(BeFalse())
		// Alone the next step fits; with the schema it replaces it does not.
		t.Add(session.TraceStep{Messages: []openai.ChatCompletionMessage{user, msg("assistant", strings.Repeat("y", 200))}}, 600)
		Expect(t.Truncated).To(BeTrue())
		Expect(t.Segments[0].Messages).To(HaveLen(1))
	})

	It("omits data URLs in a refusal and in escaped JSON", func() {
		const escaped = `{"image":"data:image\/png;base64,AA\/BB+C=="}`
		calls := []openai.ToolCall{{ID: "c", Type: openai.ToolTypeFunction, Function: openai.FunctionCall{Name: "see", Arguments: escaped}}}
		t := session.TurnTrace{Turn: 1}
		t.Add(step(openai.ChatCompletionMessage{Role: "assistant", Refusal: "not data:image/png;base64,AAAA", ToolCalls: calls}), limit)
		got := t.Segments[0].Messages[0]
		Expect(got.Refusal).To(Equal("not data:omitted"))
		Expect(got.ToolCalls[0].Function.Arguments).To(Equal(`{"image":"data:omitted"}`))
	})

	It("does not take a call of another tool for one that had no id yet", func() {
		call := func(id, name string) openai.ChatCompletionMessage {
			return openai.ChatCompletionMessage{Role: "assistant", ToolCalls: []openai.ToolCall{{ID: id, Function: openai.FunctionCall{Name: name}}}}
		}
		t := session.TurnTrace{Turn: 1}
		t.Add(session.TraceStep{Messages: []openai.ChatCompletionMessage{user, call("", "read")}}, limit)
		t.Add(session.TraceStep{Messages: []openai.ChatCompletionMessage{user, call("c1", "write")}}, limit)
		Expect(t.Segments).To(HaveLen(2))
		t = session.TurnTrace{Turn: 1}
		t.Add(session.TraceStep{Messages: []openai.ChatCompletionMessage{user, call("", "read")}}, limit)
		t.Add(session.TraceStep{Messages: []openai.ChatCompletionMessage{user, call("c1", "read")}}, limit)
		Expect(t.Segments).To(HaveLen(1))
	})

	It("keeps its own copy of the tools", func() {
		tools := []openai.Tool{{Type: openai.ToolTypeFunction, Function: &openai.FunctionDefinition{Name: "read"}}}
		t := session.TurnTrace{Turn: 1}
		t.Add(session.TraceStep{Tools: tools, Messages: []openai.ChatCompletionMessage{user}}, limit)
		tools[0] = openai.Tool{}
		Expect(t.Segments[0].Tools[0].Function.Name).To(Equal("read"))
	})
})
