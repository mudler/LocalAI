package openresponses

import (
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// A function_call_output item answers a function_call through its call_id.
// The tool message it becomes must carry that id as tool_call_id and the
// called function's name as name, as the chat completions path does, since
// the chat template renders both.
var _ = Describe("function_call_output tool messages", func() {
	cfg := &config.ModelConfig{}

	It("links the output to its call by tool_call_id and function name", func() {
		input := []any{
			map[string]any{"type": "message", "role": "user", "content": "weather in Paris?"},
			map[string]any{"type": "function_call", "call_id": "call_abc123", "name": "get_weather", "arguments": `{"city":"Paris"}`},
			map[string]any{"type": "function_call_output", "call_id": "call_abc123", "output": `{"temp":21}`},
		}
		msgs, err := convertORInputToMessages(input, cfg, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(msgs).To(HaveLen(3))

		tool := msgs[2]
		Expect(tool.Role).To(Equal("tool"))
		Expect(tool.ToolCallID).To(Equal("call_abc123"))
		Expect(tool.Name).To(Equal("get_weather"))
		Expect(tool.StringContent).To(Equal(`{"temp":21}`))

		proto := schema.Messages(msgs).ToProto()
		Expect(proto[2].ToolCallId).To(Equal("call_abc123"))
		Expect(proto[2].Name).To(Equal("get_weather"))
	})

	It("names each of several parallel results after its own call", func() {
		input := []any{
			map[string]any{"type": "function_call", "call_id": "call_1", "name": "get_weather", "arguments": `{}`},
			map[string]any{"type": "function_call", "call_id": "call_2", "name": "get_time", "arguments": `{}`},
			map[string]any{"type": "function_call_output", "call_id": "call_2", "output": "12:00"},
			map[string]any{"type": "function_call_output", "call_id": "call_1", "output": "sunny"},
		}
		msgs, err := convertORInputToMessages(input, cfg, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(msgs).To(HaveLen(3))
		Expect(msgs[1].ToolCallID).To(Equal("call_2"))
		Expect(msgs[1].Name).To(Equal("get_time"))
		Expect(msgs[2].ToolCallID).To(Equal("call_1"))
		Expect(msgs[2].Name).To(Equal("get_weather"))
	})

	It("names an output whose call came in the previous response", func() {
		previous, err := convertOROutputItemsToMessages([]schema.ORItemField{
			{Type: "function_call", CallID: "call_prev", Name: "lookup", Arguments: `{"q":"x"}`},
		})
		Expect(err).NotTo(HaveOccurred())

		input := []any{
			map[string]any{"type": "function_call_output", "call_id": "call_prev", "output": "found"},
		}
		current, err := convertORInputToMessages(input, cfg, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(current[0].ToolCallID).To(Equal("call_prev"))

		msgs := nameToolResults(append(previous, current...))
		Expect(msgs[1].Name).To(Equal("lookup"))
		Expect(msgs[1].ToolCallID).To(Equal("call_prev"))
	})

	It("links stored function_call_output items the same way", func() {
		msgs, err := convertOROutputItemsToMessages([]schema.ORItemField{
			{Type: "function_call", CallID: "call_s", Name: "search", Arguments: `{}`},
			{Type: "function_call_output", CallID: "call_s", Output: "ok"},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(msgs).To(HaveLen(2))
		Expect(msgs[1].ToolCallID).To(Equal("call_s"))
		Expect(msgs[1].Name).To(Equal("search"))
	})

	It("links a referenced function_call_output item by tool_call_id", func() {
		msg, err := convertORItemToMessage(&schema.ORItemField{Type: "function_call_output", CallID: "call_r", Output: "ok"}, "resp_1")
		Expect(err).NotTo(HaveOccurred())
		Expect(msg.Role).To(Equal("tool"))
		Expect(msg.ToolCallID).To(Equal("call_r"))
		Expect(msg.Name).To(BeEmpty())
	})
})
