package studio

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The tool schema the catalog lists", func() {
	read := func(raw string) string {
		out, err := json.Marshal(schemaFields(json.RawMessage(raw), 1))
		Expect(err).NotTo(HaveOccurred())
		return string(out)
	}

	It("keeps the order, the types and the nesting", func() {
		Expect(read(`{"type":"object","required":["who","gone"],"properties":{"z":{"type":"integer"},"who":{"type":["null","string"],"description":"Who"},"when":{"type":"string","format":"date-time"},"yes":{"type":"boolean"},"tags":{"type":"array"},"nums":{"type":"array","items":{"type":"number"}},"grid":{"type":"array","items":{"type":"array"}},"rows":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}},"meta":{"type":"object","properties":{"b":{},"a":{"type":"number"}}},"empty":{"type":"object"}," ":{"type":"string"}}}`)).To(Equal(`[{"path":"z","type":"number","label":"z"},{"path":"who","type":"text","label":"who","description":"Who","required":true},{"path":"when","type":"time","label":"when"},{"path":"yes","type":"yesno","label":"yes"},{"path":"tags","type":"list","items":"text","label":"tags"},{"path":"nums","type":"list","items":"number","label":"nums"},{"path":"grid","type":"list","items":"text","label":"grid"},{"path":"rows","type":"list","items":"record","label":"rows","fields":[{"path":"id","type":"text","label":"id","required":true}]},{"path":"meta","type":"record","label":"meta","fields":[{"path":"b","type":"text","label":"b"},{"path":"a","type":"number","label":"a"}]},{"path":"empty","type":"record","label":"empty"}]`))
	})

	It("reads a property that is no object as this caller always did", func() {
		Expect(read(`{"properties":{"a":true,"b":{"type":"number"}}}`)).To(Equal(`[{"path":"a","type":"text","label":"a"},{"path":"b","type":"number","label":"b"}]`))
	})

	It("gives nothing for a schema without properties", func() {
		Expect(read(`{"type":"object"}`)).To(Equal(`[]`))
	})
})
