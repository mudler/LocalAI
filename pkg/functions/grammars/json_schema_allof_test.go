package grammars_test

import (
	"strings"

	. "github.com/mudler/LocalAI/pkg/functions/grammars"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("JSON schema allOf", func() {
	grammarRules := func(schema string) []string {
		grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
		Expect(err).ToNot(HaveOccurred())
		// Rule order in the output can differ between runs; compare the rules.
		return strings.Split(grammar, "\n")
	}

	It("follows a $ref wrapped in allOf like the $ref itself", func() {
		// Pydantic v1 (and older v2 releases) wraps a $ref in allOf when the
		// field also has a description or a default.
		wrapped := grammarRules(`{
			"definitions": {
				"Unit": {"type": "string", "enum": ["celsius", "fahrenheit"]},
				"Point": {"type": "object", "properties": {"x": {"type": "integer"}, "y": {"type": "integer"}}}
			},
			"type": "object",
			"properties": {
				"unit": {"allOf": [{"$ref": "#/definitions/Unit"}], "description": "Temperature unit"},
				"at": {"allOf": [{"$ref": "#/definitions/Point"}], "description": "Where"}
			}
		}`)
		direct := grammarRules(`{
			"definitions": {
				"Unit": {"type": "string", "enum": ["celsius", "fahrenheit"]},
				"Point": {"type": "object", "properties": {"x": {"type": "integer"}, "y": {"type": "integer"}}}
			},
			"type": "object",
			"properties": {
				"unit": {"$ref": "#/definitions/Unit"},
				"at": {"$ref": "#/definitions/Point"}
			}
		}`)
		Expect(wrapped).To(ConsistOf(direct))
	})

	It("joins the properties of every allOf part", func() {
		joined := grammarRules(`{
			"$defs": {"Named": {"type": "object", "properties": {"name": {"type": "string"}}}},
			"allOf": [
				{"$ref": "#/$defs/Named"},
				{"type": "object", "properties": {"age": {"type": "integer"}}}
			]
		}`)
		flat := grammarRules(`{
			"$defs": {"Named": {"type": "object", "properties": {"name": {"type": "string"}}}},
			"type": "object",
			"properties": {"name": {"type": "string"}, "age": {"type": "integer"}}
		}`)
		Expect(joined).To(ConsistOf(flat))
	})

	It("returns an error for a cyclic $ref inside allOf", func() {
		_, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(`{
			"$defs": {"A": {"allOf": [{"$ref": "#/$defs/A"}]}},
			"$ref": "#/$defs/A"
		}`))
		Expect(err).To(MatchError(ContainSubstring("cyclic $ref")))
	})
})
