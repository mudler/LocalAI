package openresponses

import (
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/routing/piiadapter"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The output of a function_call_output is a string or a list of content
// parts. A list of text parts is the tool's text, not its JSON encoding.
var _ = Describe("function_call_output with content parts", func() {
	cfg := &config.ModelConfig{}

	It("passes the text of an input item's parts to the model", func() {
		msgs, err := convertORInputToMessages([]any{
			map[string]any{"type": "function_call", "call_id": "call_1", "name": "get_weather", "arguments": `{"city":"Paris"}`},
			map[string]any{"type": "function_call_output", "call_id": "call_1", "output": []any{
				map[string]any{"type": "input_text", "text": "21C, "},
				map[string]any{"type": "input_text", "text": "sunny"},
			}},
		}, cfg, "")
		Expect(err).NotTo(HaveOccurred())
		tool := msgs[len(msgs)-1]
		Expect(tool.Role).To(Equal("tool"))
		Expect(tool.StringContent).To(Equal("21C, sunny"))
		Expect(tool.Content).To(Equal("21C, sunny"))
	})

	It("does the same for stored and referenced items", func() {
		parts := []schema.ORContentPart{{Type: "input_text", Text: "found"}}
		msgs, err := convertOROutputItemsToMessages([]schema.ORItemField{
			{Type: "function_call", CallID: "call_2", Name: "lookup", Arguments: `{}`},
			{Type: "function_call_output", CallID: "call_2", Output: parts},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(msgs[len(msgs)-1].StringContent).To(Equal("found"))

		msg, err := convertORItemToMessage(&schema.ORItemField{Type: "function_call_output", CallID: "call_3", Output: parts}, "resp_1")
		Expect(err).NotTo(HaveOccurred())
		Expect(msg.StringContent).To(Equal("found"))
	})

	It("keeps a string output and JSON-encodes other values as before", func() {
		msgs, err := convertORInputToMessages([]any{
			map[string]any{"type": "function_call_output", "call_id": "call_4", "output": `{"temp":21}`},
			map[string]any{"type": "function_call_output", "call_id": "call_5", "output": map[string]any{"temp": 21}},
		}, cfg, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(msgs[0].StringContent).To(Equal(`{"temp":21}`))
		Expect(msgs[1].StringContent).To(Equal(`{"temp":21}`))
	})

	DescribeTable("gives the model the same text that the PII filter scans", func(output any) {
		input := []any{map[string]any{"type": "function_call_output", "call_id": "call_6", "output": output}}
		msgs, err := convertORInputToMessages(input, cfg, "")
		Expect(err).NotTo(HaveOccurred())
		scanned := piiadapter.OpenResponses().Scan(&schema.OpenResponsesRequest{Input: input})
		Expect(scanned).To(HaveLen(1))
		Expect(scanned[0].Text).To(Equal(msgs[0].StringContent))
	},
		Entry("a string", "john.doe@example.com"),
		Entry("text parts that split a value", []any{
			map[string]any{"type": "input_text", "text": "john.doe@"},
			map[string]any{"type": "input_text", "text": "example.com a&b"},
		}),
		Entry("text and media parts", []any{
			map[string]any{"type": "input_text", "text": "john.doe@example.com"},
			map[string]any{"type": "input_image", "image_url": "https://example.com/a.png"},
		}),
		Entry("an object", map[string]any{"mail": "john.doe@example.com"}),
	)
})
