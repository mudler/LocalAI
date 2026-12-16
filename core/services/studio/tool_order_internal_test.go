package studio

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

var _ = Describe("tool parameter property order", func() {
	const authored = `{"type":"object","properties":{"name":{"type":"string"},"jobTitle":{"type":"string"},"email":{"type":"string"}},"required":["name"]}`

	It("survives adding the connection argument, which comes last", func() {
		got, ok := withConnectionArgument(json.RawMessage(authored), []Connection{{Handle: "one"}, {Handle: "two"}})
		Expect(ok).To(BeTrue())
		Expect(string(got)).To(HavePrefix(`{"type":"object","properties":{"name":{"type":"string"},"jobTitle":{"type":"string"},"email":{"type":"string"},"` + ConnectionArgument + `":`))
	})

	It("does not change which add-on tool a person chose", func() {
		const sorted = `{"properties":{"email":{"type":"string"},"jobTitle":{"type":"string"},"name":{"type":"string"}},"required":["name"],"type":"object"}`
		for _, tool := range []session.Tool{{Name: "addon__demo__save"}, {Name: "bash", Provider: "demo"}} {
			before, after := tool, tool
			before.Schema, after.Schema = json.RawMessage(sorted), json.RawMessage(authored)
			Expect(addonRunToolOf(after).Hash).To(Equal(addonRunToolOf(before).Hash), tool.Name)
		}
	})
})
