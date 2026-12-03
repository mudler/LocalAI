package studio

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The tool schema a step takes", func() {
	read := func(raw string) string {
		in, required := schemaInputs(json.RawMessage(raw))
		out, err := json.Marshal(map[string]any{"inputs": in, "required": required})
		Expect(err).NotTo(HaveOccurred())
		return string(out)
	}

	It("keeps the order, the types and the nesting", func() {
		Expect(read(`{"type":"object","required":["who","gone"],"properties":{"z":{"type":"integer"},"who":{"type":["null","string"],"description":"Who"},"when":{"type":"string","format":"date-time"},"yes":{"type":"boolean"},"tags":{"type":"array"},"nums":{"type":"array","items":{"type":"number"}},"grid":{"type":"array","items":{"type":"array"}},"rows":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}},"meta":{"type":"object","properties":{"b":{},"a":{"type":"number"}}},"empty":{"type":"object"}," ":{"type":"string"}}}`)).To(Equal(`{"inputs":[{"path":"z","type":"number"},{"path":"who","type":"text","description":{"en":"Who"}},{"path":"when","type":"time"},{"path":"yes","type":"yesno"},{"path":"tags","type":"list"},{"path":"nums","type":"list","items":"number"},{"path":"grid","type":"list"},{"path":"rows","type":"list","items":"record"},{"path":"meta","type":"record"},{"path":"empty","type":"record"},{"path":" ","type":"text"}],"required":["who","gone"]}`))
	})

	It("reads a property that is no object as this caller always did", func() {
		Expect(read(`{"properties":{"a":true,"b":{"type":"number"}}}`)).To(Equal(`{"inputs":null,"required":null}`))
	})

	It("gives nothing for a schema without properties", func() {
		Expect(read(`{"type":"object"}`)).To(Equal(`{"inputs":null,"required":null}`))
	})
})
