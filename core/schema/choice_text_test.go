package schema_test

import (
	"encoding/json"

	. "github.com/mudler/LocalAI/core/schema"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Choice JSON", func() {
	choiceFields := func(c Choice) map[string]any {
		b, err := json.Marshal(OpenAIResponse{Object: "text_completion", Choices: []Choice{c}})
		Expect(err).ToNot(HaveOccurred())
		var out struct {
			Choices []map[string]any `json:"choices"`
		}
		Expect(json.Unmarshal(b, &out)).To(Succeed())
		Expect(out.Choices).To(HaveLen(1))
		return out.Choices[0]
	}

	It("keeps an empty text on a completion choice", func() {
		// The final chunk of a streamed /v1/completions response only
		// carries finish_reason. OpenAI clients read text as a required
		// string, so it has to be there even when empty.
		stop := "stop"
		fields := choiceFields(Choice{Index: 0, FinishReason: &stop})
		Expect(fields).To(HaveKeyWithValue("text", ""))
		Expect(fields).To(HaveKeyWithValue("finish_reason", "stop"))
	})

	It("keeps the text of a completion choice", func() {
		fields := choiceFields(Choice{Index: 1, Text: "hello"})
		Expect(fields).To(HaveKeyWithValue("text", "hello"))
		Expect(fields).To(HaveKeyWithValue("index", BeNumerically("==", 1)))
	})

	It("does not add text to chat choices", func() {
		content := "hi"
		Expect(choiceFields(Choice{Delta: &Message{Content: &content}})).ToNot(HaveKey("text"))
		Expect(choiceFields(Choice{Message: &Message{Role: "assistant", Content: "hi"}})).ToNot(HaveKey("text"))
		Expect(choiceFields(Choice{Delta: &Message{}})).ToNot(HaveKey("text"))
	})
})
