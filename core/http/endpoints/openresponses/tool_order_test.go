package openresponses

import (
	"encoding/json"

	"github.com/mudler/LocalAI/core/schema"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("tool parameter property order", func() {
	const authored = `{"type":"object","properties":{"contacts":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"},"jobTitle":{"type":"string"},"email":{"type":"string"},"phone":{"type":"string"}},"required":["name"]}}},"required":["contacts"]}`

	DescribeTable("reaches the backend from a responses request",
		func(tools string) {
			req := &schema.OpenResponsesRequest{}
			Expect(json.Unmarshal([]byte(`{"model":"m","tools":`+tools+`}`), req)).To(Succeed())
			// The string ComputeChoices hands to the backend.
			got, err := json.Marshal(convertORToolsToOpenAIFormat(req.Tools))
			Expect(err).NotTo(HaveOccurred())
			Expect(string(got)).To(ContainSubstring(authored))
		},
		Entry("for a function tool", `[{"type":"function","name":"save","parameters":`+authored+`}]`),
		Entry("for a namespace member", `[{"type":"namespace","name":"ns","tools":[{"type":"function","name":"save","parameters":`+authored+`}]}]`),
	)
})
