package nibharness

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// normalizedJSON runs normalizeObjectSchemas on a JSON schema and returns the
// result as JSON, so a spec can compare it with MatchJSON.
func normalizedJSON(in string) string {
	var schema map[string]any
	Expect(json.Unmarshal([]byte(in), &schema)).To(Succeed())
	out, err := json.Marshal(normalizeObjectSchemas(schema))
	Expect(err).NotTo(HaveOccurred())
	return string(out)
}

var _ = Describe("normalizeObjectSchemas", func() {
	DescribeTable("gives every object schema a required array",
		func(in, want string) {
			Expect(normalizedJSON(in)).To(MatchJSON(want))
		},
		Entry("missing required on object with properties gains empty array",
			`{"type":"object","properties":{"id":{"type":"string"}}}`,
			`{"type":"object","properties":{"id":{"type":"string"}},"required":[]}`),
		Entry("bare object gains empty required",
			`{"type":"object","properties":{}}`,
			`{"type":"object","properties":{},"required":[]}`),
		Entry("existing required is kept",
			`{"type":"object","properties":{"a":{"type":"string"}},"required":["a"]}`,
			`{"type":"object","properties":{"a":{"type":"string"}},"required":["a"]}`),
		Entry("null required becomes empty array",
			`{"type":"object","properties":{},"required":null}`,
			`{"type":"object","properties":{},"required":[]}`),
		Entry("nested objects are normalized",
			`{"type":"object","properties":{"cfg":{"type":"object","properties":{"x":{"type":"string"}}}},"required":["cfg"]}`,
			`{"type":"object","properties":{"cfg":{"type":"object","properties":{"x":{"type":"string"}},"required":[]}},"required":["cfg"]}`),
		Entry("non-object schemas are untouched apart from object children",
			`{"type":"array","items":{"type":"object","properties":{"q":{"type":"string"}}}}`,
			`{"type":"array","items":{"type":"object","properties":{"q":{"type":"string"}},"required":[]}}`),
		Entry("schemas under anyOf and $defs are normalized",
			`{"anyOf":[{"type":"object"}],"$defs":{"d":{"type":"object","properties":{}}}}`,
			`{"anyOf":[{"type":"object","required":[]}],"$defs":{"d":{"type":"object","properties":{},"required":[]}}}`),
	)

	// The properties map is property name to schema, not a schema. A property
	// that shares its name with a keyword must keep its own schema.
	DescribeTable("does not mistake property names for schema keywords",
		func(in, want string) {
			Expect(normalizedJSON(in)).To(MatchJSON(want))
		},
		Entry("a property named properties",
			`{"type":"object","properties":{"properties":{"type":"string"}},"required":["properties"]}`,
			`{"type":"object","properties":{"properties":{"type":"string"}},"required":["properties"]}`),
		Entry("a property named required",
			`{"type":"object","properties":{"required":{"type":"boolean"}},"required":[]}`,
			`{"type":"object","properties":{"required":{"type":"boolean"}},"required":[]}`),
		Entry("a property named type",
			`{"type":"object","properties":{"type":{"type":"string","enum":["object"]}},"required":[]}`,
			`{"type":"object","properties":{"type":{"type":"string","enum":["object"]}},"required":[]}`),
	)

	It("leaves data values such as default and enum alone", func() {
		in := `{"type":"object","properties":{"cfg":{"type":"object","properties":{},"required":[],"default":{"properties":{}}}},"required":[]}`
		Expect(normalizedJSON(in)).To(MatchJSON(in))
	})
})
