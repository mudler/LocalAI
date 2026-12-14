package anthropic

import (
	"encoding/json"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("tool parameter property order", func() {
	const authored = `{"type":"object","properties":{"contacts":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"},"jobTitle":{"type":"string"},"email":{"type":"string"},"phone":{"type":"string"}},"required":["name"]}}},"required":["contacts"]}`

	It("reaches the backend from a messages request", func() {
		req := &schema.AnthropicRequest{}
		Expect(json.Unmarshal([]byte(`{"model":"m","tools":[{"name":"save","input_schema":`+authored+`}]}`), req)).To(Succeed())
		funcs, _ := convertAnthropicTools(req, &config.ModelConfig{})
		// The string ComputeChoices hands to the backend.
		got, err := json.Marshal(convertFuncsToOpenAITools(funcs))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(got)).To(ContainSubstring(authored))
	})
})
