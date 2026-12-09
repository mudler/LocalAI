package openai

import (
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/functions"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("resolveNonStreamToolCalls", func() {
	declared := functions.Functions{{
		Name: "bash",
		Parameters: map[string]any{
			"type":       "object",
			"properties": map[string]any{"script": map[string]any{"type": "string"}},
			"required":   []any{"script"},
		},
	}}
	const badCall = `{"name": "bash", "arguments": {"command": "ls"}}`
	const goodCall = `{"name": "bash", "arguments": {"script": "ls"}}`

	Context("Go-side text parsing (no chat deltas)", func() {
		It("returns a call to a declared tool whose arguments do not fit", func() {
			got := resolveNonStreamToolCalls(nil, badCall, "", &config.ModelConfig{}, declared, "answer", nil, "")
			Expect(got.calls).To(HaveLen(1))
			Expect(got.calls[0].Name).To(Equal("bash"))
			Expect(got.calls[0].Arguments).To(ContainSubstring(`"command"`), "arguments are unchanged")
		})

		It("keeps a call that fits", func() {
			got := resolveNonStreamToolCalls(nil, goodCall, "", &config.ModelConfig{}, declared, "answer", nil, "")
			Expect(got.calls).To(HaveLen(1))
			Expect(got.calls[0].Name).To(Equal("bash"))
		})

		It("drops a call to a tool the request did not declare, leaving the text as the answer", func() {
			got := resolveNonStreamToolCalls(nil, `{"name": "python", "arguments": {"script": "ls"}}`, "", &config.ModelConfig{}, declared, "answer", nil, "")
			Expect(got.calls).To(BeEmpty())
			Expect(got.content).To(BeEmpty(), "empty content makes the handler answer with raw")
			Expect(got.raw).To(ContainSubstring(`"python"`))
		})

		It("returns a call that leaves out a required argument", func() {
			got := resolveNonStreamToolCalls(nil, `{"name": "bash", "arguments": {}}`, "", &config.ModelConfig{}, declared, "answer", nil, "")
			Expect(got.calls).To(HaveLen(1))
		})

		It("keeps the valid call and drops the undeclared one of a pair", func() {
			raw := "[" + goodCall + ", " + `{"name": "python", "arguments": {"script": "ls"}}` + "]"
			got := resolveNonStreamToolCalls(nil, raw, "", &config.ModelConfig{}, declared, "answer", nil, "")
			Expect(got.calls).To(HaveLen(1))
			Expect(got.calls[0].Name).To(Equal("bash"))
		})

		It("leaves a call to a tool LocalAI runs itself to its executor", func() {
			serverSide := func(name string) bool { return name == "bash" }
			Expect(resolveNonStreamToolCalls(nil, badCall, "", &config.ModelConfig{}, declared, "answer", serverSide, "").calls).To(HaveLen(1))
		})

		It("keeps every call with disable_tool_call_validation", func() {
			cfg := &config.ModelConfig{}
			cfg.FunctionsConfig.DisableToolCallValidation = true
			Expect(resolveNonStreamToolCalls(nil, badCall, "", cfg, declared, "answer", nil, "").calls).To(HaveLen(1))
		})

		It("does not check calls produced under LocalAI's grammar", func() {
			cfg := &config.ModelConfig{}
			cfg.Grammar = "root ::= ..."
			Expect(resolveNonStreamToolCalls(nil, badCall, "", cfg, declared, "answer", nil, "").calls).To(HaveLen(1))
		})
	})

	Context("content-based fallback (autoparser returned content, no calls)", func() {
		It("returns a call parsed from the raw text whose arguments do not fit", func() {
			deltas := []*pb.ChatDelta{{Content: "let me run it"}}
			got := resolveNonStreamToolCalls(deltas, badCall, "", &config.ModelConfig{}, declared, "answer", nil, "")
			Expect(got.calls).To(HaveLen(1))
		})

		It("drops a call to an undeclared tool parsed from the raw text", func() {
			deltas := []*pb.ChatDelta{{Content: "let me run it"}}
			got := resolveNonStreamToolCalls(deltas, `{"name": "python", "arguments": {}}`, "", &config.ModelConfig{}, declared, "answer", nil, "")
			Expect(got.calls).To(BeEmpty())
			Expect(got.content).To(BeEmpty())
		})
	})

	Context("C++ autoparser (ChatDeltas)", func() {
		// The autoparser checks the tool name but parses the arguments as any
		// JSON when no grammar was built, so its calls are checked too.
		autoparserCall := func(args string) []*pb.ChatDelta {
			return []*pb.ChatDelta{{ToolCalls: []*pb.ToolCallDelta{{Name: "bash", Arguments: args}}}}
		}

		It("returns a call with an unknown argument, arguments unchanged", func() {
			got := resolveNonStreamToolCalls(autoparserCall(`{"command":"ls"}`), "", "", &config.ModelConfig{}, declared, "answer", nil, "")
			Expect(got.calls).To(HaveLen(1))
			Expect(got.calls[0].Arguments).To(Equal(`{"command":"ls"}`))
			Expect(got.content).To(BeEmpty(), "the call is not rendered as text")
		})

		DescribeTable("returns the raw arguments when they are not a JSON object",
			func(args string) {
				got := resolveNonStreamToolCalls(autoparserCall(args), "", "", &config.ModelConfig{}, declared, "answer", nil, "")
				Expect(got.calls).To(HaveLen(1))
				Expect(got.calls[0].Arguments).To(Equal(args))
			},
			Entry("plain text", "ls -la"),
			Entry("an array", `["ls"]`),
			Entry("truncated JSON", `{"script":"l`),
		)

		It("says the tool is not available for a call to an undeclared tool", func() {
			deltas := []*pb.ChatDelta{{ToolCalls: []*pb.ToolCallDelta{{Name: "python", Arguments: `{"script":"ls"}`}}}}
			got := resolveNonStreamToolCalls(deltas, "", "", &config.ModelConfig{}, declared, "answer", nil, "")
			Expect(got.calls).To(BeEmpty())
			Expect(got.content).To(Equal("I tried to use a tool that is not available (python). Please try again."))
		})

		It("keeps the model's own text instead of the sentence", func() {
			deltas := []*pb.ChatDelta{{Content: "trying", ToolCalls: []*pb.ToolCallDelta{{Name: "python", Arguments: `{}`}}}}
			got := resolveNonStreamToolCalls(deltas, "", "", &config.ModelConfig{}, declared, "answer", nil, "")
			Expect(got.calls).To(BeEmpty())
			Expect(got.content).To(Equal("trying"))
		})

		It("drops only the undeclared call of a mixed set", func() {
			deltas := []*pb.ChatDelta{{ToolCalls: []*pb.ToolCallDelta{
				{Name: "python", Arguments: `{}`},
				{Index: 1, Name: "bash", Arguments: `{"command":"ls"}`},
			}}}
			got := resolveNonStreamToolCalls(deltas, "", "", &config.ModelConfig{}, declared, "answer", nil, "")
			Expect(got.calls).To(HaveLen(1))
			Expect(got.calls[0].Name).To(Equal("bash"))
			Expect(got.content).To(BeEmpty())
		})

		It("keeps a call that fits", func() {
			got := resolveNonStreamToolCalls(autoparserCall(`{"script":"ls"}`), "", "", &config.ModelConfig{}, declared, "answer", nil, "")
			Expect(got.calls).To(HaveLen(1))
		})

		It("returns a call that leaves out a required argument", func() {
			got := resolveNonStreamToolCalls(autoparserCall(`{}`), "", "", &config.ModelConfig{}, declared, "answer", nil, "")
			Expect(got.calls).To(HaveLen(1))
			Expect(got.content).To(BeEmpty())
		})

		It("keeps every call with disable_tool_call_validation", func() {
			cfg := &config.ModelConfig{}
			cfg.FunctionsConfig.DisableToolCallValidation = true
			Expect(resolveNonStreamToolCalls(autoparserCall(`{"command":"ls"}`), "", "", cfg, declared, "answer", nil, "").calls).To(HaveLen(1))
		})
	})
})
