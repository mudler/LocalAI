// SPDX-License-Identifier: MIT
package tools

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/jsonorder"
)

var _ = Describe("tool parameter property order", func() {
	const authored = `{"type":"object","properties":{"contacts":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"},"jobTitle":{"type":"string"},"email":{"type":"string"},"phone":{"type":"string"}},"required":["name"],"additionalProperties":false}}},"required":["contacts"],"additionalProperties":false}`

	It("keeps the order of the manifest in the definition a model gets", func() {
		def, ok := definition(apps.App{ID: "demo", Tools: []string{"list"}},
			contract.ToolDefinition{Name: "list", Kind: contract.ToolKindRead, InputSchema: json.RawMessage(authored)})
		Expect(ok).To(BeTrue())

		// What the Studio chat is given.
		raw, err := jsonorder.Marshal(def.Parameters, def.ParameterOrder)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(raw)).To(Equal(authored))

		// What a chat completion with the add-on tools hands to the backend.
		got, err := json.Marshal(functions.Tools{{Type: "function", Function: functions.Function{Name: def.Name, Parameters: def.Parameters, ParameterOrder: def.ParameterOrder}}})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(got)).To(ContainSubstring(authored))
	})
})
