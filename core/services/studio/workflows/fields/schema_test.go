package fields_test

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
)

var _ = Describe("ParseSchema", func() {
	It("reads the properties in order, with what is required", func() {
		props, required, err := fields.ParseSchema(json.RawMessage(`{"required":["b"],"properties":{"b":{"type":"array","items":{"type":"integer"}},"a":{"type":"string","format":"date"}}}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(required).To(Equal([]string{"b"}))
		Expect(props).To(HaveLen(2))
		Expect(props[0].Field).To(Equal(fields.Field{Path: "b", Type: fields.List, Items: fields.Number}))
		Expect(props[1].Field).To(Equal(fields.Field{Path: "a", Type: fields.Time}))
	})

	It("reports a property that is no object and still lists it", func() {
		props, _, err := fields.ParseSchema(json.RawMessage(`{"properties":{"a":true}}`))
		Expect(err).To(HaveOccurred())
		Expect(props).To(HaveLen(1))
	})
})
