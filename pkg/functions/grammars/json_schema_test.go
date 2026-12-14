package grammars_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	. "github.com/mudler/LocalAI/pkg/functions"
	. "github.com/mudler/LocalAI/pkg/functions/grammars"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var testFunctions = []Item{
	{
		Type: "object",
		Properties: createFunction(
			"function",
			"arguments",
			"create_event",
			map[string]any{
				"title": map[string]string{"type": "string"},
				"date":  map[string]string{"type": "string"},
				"time":  map[string]string{"type": "string"},
			},
		),
	},
	{
		Type: "object",
		Properties: createFunction(
			"function",
			"arguments",
			"search",
			map[string]any{
				"query": map[string]string{"type": "string"},
			}),
	},
}

var testFunctionsName = []Item{
	{
		Type: "object",
		Properties: createFunction(
			"name",
			"arguments",
			"create_event",
			map[string]any{
				"title": map[string]string{"type": "string"},
				"date":  map[string]string{"type": "string"},
				"time":  map[string]string{"type": "string"},
			},
		),
	},
	{
		Type: "object",
		Properties: createFunction(
			"name",
			"arguments",
			"search",
			map[string]any{
				"query": map[string]string{"type": "string"},
			}),
	},
}

func rootResult(s string) string {
	return `root-0-name ::= "\"create_event\""
freestring ::= (
		[^\x00] |
		"\\" (["\\/bfnrt] | "u" [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F])
  )* space
root-0 ::= "{" space "\"arguments\"" space ":" space root-0-arguments "," space "\"name\"" space ":" space root-0-name "}" space
root-1-arguments ::= "{" space "\"query\"" space ":" space string "}" space
realvalue ::= root-0 | root-1
root ::= ` + s + `
space ::= " "?
root-0-arguments ::= "{" space "\"date\"" space ":" space string "," space "\"time\"" space ":" space string "," space "\"title\"" space ":" space string "}" space
root-1 ::= "{" space "\"arguments\"" space ":" space root-1-arguments "," space "\"name\"" space ":" space root-1-name "}" space
string ::= "\"" (
[^"\\\x7F\x00-\x1F] |
"\\" (["\\/bfnrt] | "u" [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F])
)* "\"" space
arr  ::=
"[\n"  (
	realvalue
(",\n"  realvalue)*
)? "]"
root-1-name ::= "\"search\""`
}

const (
	testInput1 = `
	{
		"oneOf": [
			{
				"type": "object",
				"properties": {
					"function": {"const": "create_event"},
					"arguments": {
						"type": "object",
						"properties": {
							"title": {"type": "string"},
							"date": {"type": "string"},
							"time": {"type": "string"}
						}
					}
				}
			},
			{
				"type": "object",
				"properties": {
					"function": {"const": "search"},
					"arguments": {
						"type": "object",
						"properties": {
							"query": {"type": "string"}
						}
					}
				}
			}
		]
	}`

	inputResult1 = `root-0-function ::= "\"create_event\""
freestring ::= (
		[^\x00] |
		"\\" (["\\/bfnrt] | "u" [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F])
  )* space
root-0 ::= "{" space "\"arguments\"" space ":" space root-0-arguments "," space "\"function\"" space ":" space root-0-function "}" space
root-1-arguments ::= "{" space "\"query\"" space ":" space string "}" space
root ::= root-0 | root-1
space ::= " "?
root-0-arguments ::= "{" space "\"date\"" space ":" space string "," space "\"time\"" space ":" space string "," space "\"title\"" space ":" space string "}" space
root-1 ::= "{" space "\"arguments\"" space ":" space root-1-arguments "," space "\"function\"" space ":" space root-1-function "}" space
string ::= "\"" (
	[^"\\\x7F\x00-\x1F] |
	"\\" (["\\/bfnrt] | "u" [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F])
)* "\"" space
root-1-function ::= "\"search\""`

	inputResult2 = `root-0-function ::= "\"create_event\""
freestring ::= (
		[^\x00] |
		"\\" (["\\/bfnrt] | "u" [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F])
  )* space
root-0 ::= "{" space "\"arguments\"" space ":" space root-0-arguments "," space "\"function\"" space ":" space root-0-function "}" space
root-1-arguments ::= "{" space "\"query\"" space ":" space string "}" space
realvalue ::= root-0 | root-1
root ::= arr | realvalue
space ::= " "?
root-0-arguments ::= "{" space "\"date\"" space ":" space string "," space "\"time\"" space ":" space string "," space "\"title\"" space ":" space string "}" space
root-1 ::= "{" space "\"arguments\"" space ":" space root-1-arguments "," space "\"function\"" space ":" space root-1-function "}" space
string ::= "\"" (
	[^"\\\x7F\x00-\x1F] |
	"\\" (["\\/bfnrt] | "u" [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F])
)* "\"" space
arr  ::=
  "[\n"  (
		realvalue
    (",\n"  realvalue)*
  )? "]"
root-1-function ::= "\"search\""`

	testInput2 = `
{
	"oneOf": [
		{
			"type": "object",
			"properties": {
				"name": {"const": "create_event"},
				"arguments": {
					"type": "object",
					"properties": {
						"title": {"type": "string"},
						"date": {"type": "string"},
						"time": {"type": "string"}
					}
				}
			}
		},
		{
			"type": "object",
			"properties": {
				"name": {"const": "search"},
				"arguments": {
					"type": "object",
					"properties": {
						"query": {"type": "string"}
					}
				}
			}
		}
	]
}`

	inputResult3 = `root-0-name ::= "\"create_event\""
freestring ::= (
		[^\x00] |
		"\\" (["\\/bfnrt] | "u" [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F])
  )* space
root-0 ::= "{" space "\"arguments\"" space ":" space root-0-arguments "," space "\"name\"" space ":" space root-0-name "}" space
root-1-arguments ::= "{" space "\"query\"" space ":" space string "}" space
root ::= root-0 | root-1
space ::= " "?
root-0-arguments ::= "{" space "\"date\"" space ":" space string "," space "\"time\"" space ":" space string "," space "\"title\"" space ":" space string "}" space
root-1 ::= "{" space "\"arguments\"" space ":" space root-1-arguments "," space "\"name\"" space ":" space root-1-name "}" space
string ::= "\"" (
[^"\\\x7F\x00-\x1F] |
"\\" (["\\/bfnrt] | "u" [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F])
)* "\"" space
root-1-name ::= "\"search\""`

	inputResult4 = `root-0-name ::= "\"create_event\""
freestring ::= (
		[^\x00] |
		"\\" (["\\/bfnrt] | "u" [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F])
  )* space
root-0 ::= "{" space "\"arguments\"" space ":" space root-0-arguments "," space "\"name\"" space ":" space root-0-name "}" space
root-1-arguments ::= "{" space "\"query\"" space ":" space string "}" space
realvalue ::= root-0 | root-1
root ::= arr | realvalue
space ::= " "?
root-0-arguments ::= "{" space "\"date\"" space ":" space string "," space "\"time\"" space ":" space string "," space "\"title\"" space ":" space string "}" space
root-1 ::= "{" space "\"arguments\"" space ":" space root-1-arguments "," space "\"name\"" space ":" space root-1-name "}" space
string ::= "\"" (
[^"\\\x7F\x00-\x1F] |
"\\" (["\\/bfnrt] | "u" [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F])
)* "\"" space
arr  ::=
"[\n"  (
	realvalue
(",\n"  realvalue)*
)? "]"
root-1-name ::= "\"search\""`
)

var _ = Describe("JSON schema grammar tests", func() {
	Context("JSON", func() {
		It("generates a valid grammar from JSON schema", func() {
			grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(testInput1))
			Expect(err).To(BeNil())
			results := strings.Split(inputResult1, "\n")
			for _, r := range results {
				if r != "" {
					Expect(grammar).To(ContainSubstring(r))
				}
			}
			Expect(len(results)).To(Equal(len(strings.Split(grammar, "\n"))))
		})
		It("generates a valid grammar from JSON schema", func() {
			grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(testInput2))
			Expect(err).To(BeNil())
			results := strings.Split(inputResult3, "\n")
			for _, r := range results {
				if r != "" {
					Expect(grammar).To(ContainSubstring(r))
				}
			}
			Expect(len(results)).To(Equal(len(strings.Split(grammar, "\n"))))
		})
		It("generates a valid grammar from JSON Objects", func() {

			structuredGrammar := JSONFunctionStructure{
				OneOf: testFunctions}

			grammar, err := structuredGrammar.Grammar()
			Expect(err).To(BeNil())
			results := strings.Split(inputResult1, "\n")
			for _, r := range results {
				if r != "" {
					Expect(grammar).To(ContainSubstring(r))
				}
			}
			Expect(len(results)).To(Equal(len(strings.Split(grammar, "\n"))))
		})

		It("generates a valid grammar from JSON Objects for multiple function return", func() {
			structuredGrammar := JSONFunctionStructure{
				OneOf: testFunctions}

			grammar, err := structuredGrammar.Grammar(EnableMaybeArray)
			Expect(err).To(BeNil())
			results := strings.Split(
				strings.Join([]string{
					inputResult2,
					"mixedstring ::= freestring | freestring arr | freestring realvalue"}, "\n"),
				"\n")
			for _, r := range results {
				if r != "" {
					Expect(grammar).To(ContainSubstring(r))
				}
			}
			Expect(len(results)).To(Equal(len(strings.Split(grammar, "\n"))), grammar)
		})

		It("generates a valid grammar from JSON Objects for multiple function return", func() {
			structuredGrammar := JSONFunctionStructure{
				OneOf: testFunctionsName}

			grammar, err := structuredGrammar.Grammar(EnableMaybeArray)
			Expect(err).To(BeNil())
			results := strings.Split(
				strings.Join([]string{
					inputResult4,
					"mixedstring ::= freestring | freestring arr | freestring realvalue"}, "\n"),
				"\n")
			for _, r := range results {
				if r != "" {
					Expect(grammar).To(ContainSubstring(r))
				}
			}
			Expect(len(results)).To(Equal(len(strings.Split(grammar, "\n"))), grammar)
		})

		It("generates a valid grammar from JSON Objects for multiple function return with a suffix and array", func() {
			structuredGrammar := JSONFunctionStructure{
				OneOf: testFunctionsName}

			grammar, err := structuredGrammar.Grammar(
				SetPrefix("suffix"),
				EnableMaybeArray,
			)
			Expect(err).To(BeNil())
			results := strings.Split(
				strings.Join([]string{
					rootResult(`"suffix" arr | realvalue`),
					"mixedstring ::= freestring | freestring arr | freestring realvalue"}, "\n"),
				"\n")
			for _, r := range results {
				if r != "" {
					Expect(grammar).To(ContainSubstring(r))
				}
			}
			Expect(len(results)).To(Equal(len(strings.Split(grammar, "\n"))), grammar)
		})
		It("generates a valid grammar from JSON Objects with a suffix", func() {
			structuredGrammar := JSONFunctionStructure{
				OneOf: testFunctionsName}

			grammar, err := structuredGrammar.Grammar(SetPrefix("suffix"))
			Expect(err).To(BeNil())
			results := strings.Split(
				strings.Join([]string{
					rootResult(`"suffix" realvalue`),
					"mixedstring ::= freestring | freestring realvalue"}, "\n"),
				"\n")
			for _, r := range results {
				if r != "" {
					Expect(grammar).To(ContainSubstring(r))
				}
			}
			Expect(len(results)).To(Equal(len(strings.Split(grammar, "\n"))), grammar)
		})
		It("generates a valid grammar from JSON Objects with a suffix and could return string", func() {
			structuredGrammar := JSONFunctionStructure{
				OneOf: testFunctionsName}

			grammar, err := structuredGrammar.Grammar(SetPrefix("suffix"), EnableMaybeString)
			Expect(err).To(BeNil())
			results := strings.Split(
				strings.Join([]string{
					rootResult(`( "suffix" realvalue | mixedstring )`),
					"mixedstring ::= freestring | freestring realvalue"}, "\n"),
				"\n")
			for _, r := range results {
				if r != "" {
					Expect(grammar).To(ContainSubstring(r))
				}
			}
			Expect(len(results)).To(Equal(len(strings.Split(grammar, "\n"))), grammar)
		})
		It("generates a valid grammar from JSON Objects with a suffix that could return text or an array of tools", func() {
			structuredGrammar := JSONFunctionStructure{
				OneOf: testFunctionsName}

			grammar, err := structuredGrammar.Grammar(SetPrefix("suffix"), EnableMaybeString, EnableMaybeArray)
			Expect(err).To(BeNil())
			results := strings.Split(
				strings.Join([]string{
					rootResult(`( "suffix" (arr | realvalue) | mixedstring )`),
					"mixedstring ::= freestring | freestring arr | freestring realvalue"}, "\n"),
				"\n")

			for _, r := range results {
				if r != "" {
					Expect(grammar).To(ContainSubstring(r))
				}
			}
			Expect(len(results)).To(Equal(len(strings.Split(grammar, "\n"))), grammar)
		})

		It("generates a valid grammar from JSON Objects without a suffix that could return text or an array of tools or just string", func() {
			structuredGrammar := JSONFunctionStructure{
				OneOf: testFunctionsName}

			grammar, err := structuredGrammar.Grammar(EnableMaybeString, EnableMaybeArray)
			Expect(err).To(BeNil())
			results := strings.Split(
				strings.Join([]string{
					rootResult(`mixedstring | arr | realvalue`),
					"mixedstring ::= freestring | freestring arr | freestring realvalue"}, "\n"),
				"\n")
			for _, r := range results {
				if r != "" {
					Expect(grammar).To(ContainSubstring(r))
				}
			}
			Expect(len(results)).To(Equal(len(strings.Split(grammar, "\n"))), grammar)
		})

		It("generates a valid grammar from JSON Objects without a suffix that could return text or an array of tools or just string. Disables mixedstring", func() {
			structuredGrammar := JSONFunctionStructure{
				OneOf: testFunctionsName}

			grammar, err := structuredGrammar.Grammar(EnableMaybeString, EnableMaybeArray, NoMixedFreeString)
			Expect(err).To(BeNil())
			results := strings.Split(
				strings.Join([]string{
					rootResult(`freestring | arr | realvalue`),
					"mixedstring ::= freestring | freestring arr | freestring realvalue"}, "\n"),
				"\n")
			for _, r := range results {
				if r != "" {
					Expect(grammar).To(ContainSubstring(r))
				}
			}
			Expect(len(results)).To(Equal(len(strings.Split(grammar, "\n"))), grammar)
		})

		It("generates parallel tools without newlines in JSON", func() {
			structuredGrammar := JSONFunctionStructure{
				OneOf: testFunctionsName}
			content := `arr  ::=
"["  (
realvalue
(","  realvalue)*
)? "]"`
			grammar, err := structuredGrammar.Grammar(EnableMaybeString, EnableMaybeArray, DisableParallelNewLines)
			Expect(err).To(BeNil())
			results := strings.Split(content, "\n")
			for _, r := range results {
				if r != "" {
					Expect(grammar).To(ContainSubstring(r))
				}
			}
		})

		It("handles empty object schema without properties", func() {
			// Test case for the bug fix: schema with empty properties map
			emptyObjectSchema := `{
				"type": "object",
				"properties": {}
			}`

			grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(emptyObjectSchema))
			Expect(err).To(BeNil())
			Expect(grammar).To(ContainSubstring(`root ::= "{" space "}" space`))
		})

		It("handles object schema without properties field", func() {
			// Test case for object schema without properties field at all
			objectWithoutProperties := `{
				"type": "object"
			}`

			grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(objectWithoutProperties))
			Expect(err).To(BeNil())
			Expect(grammar).To(ContainSubstring(`root ::= "{" space "}" space`))
		})

		It("handles schema with properties but no type field", func() {
			// Test case for the exact scenario causing the panic: schema with properties but no type
			schemaWithPropertiesNoType := `{
				"properties": {}
			}`

			grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schemaWithPropertiesNoType))
			Expect(err).To(BeNil())
			Expect(grammar).To(ContainSubstring(`root ::= "{" space "}" space`))
		})

		It("builds a nested object whose schema has properties but no type", func() {
			schema := `{
				"type": "object",
				"properties": {
					"location": {
						"properties": {
							"city": {"type": "string"}
						}
					}
				}
			}`

			grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
			Expect(err).To(BeNil())
			Expect(grammar).To(ContainSubstring(`root-location ::= "{" space "\"city\"" space ":" space string "}" space`))
		})

		It("builds an array, not an empty object, for a schema with items but no type", func() {
			schema := `{
				"type": "object",
				"properties": {
					"tags": {
						"items": {"type": "string"}
					}
				}
			}`

			grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
			Expect(err).To(BeNil())
			Expect(grammar).To(ContainSubstring(`root-tags ::= "[" space (string ("," space string)*)? "]" space`))
		})

		It("builds an array of any JSON value for an array schema without items", func() {
			schema := `{
				"type": "object",
				"properties": {
					"values": {"type": "array"},
					"pair": {"type": "array", "minItems": 2, "maxItems": 2},
					"maybe": {"type": ["array", "null"]}
				}
			}`

			grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
			Expect(err).To(BeNil())
			Expect(grammar).To(ContainSubstring(`root-values ::= "[" space (any-value ("," space any-value)*)? "]" space`))
			Expect(grammar).To(ContainSubstring(`root-pair ::= "[" space any-value ("," space any-value){1,1} "]" space`))
			Expect(grammar).To(ContainSubstring(`root-maybe ::= (root-maybe-array | "null" space)`))
			Expect(grammar).To(ContainSubstring(`any-value ::= any-object | any-array | string | number | boolean | null`))
			Expect(grammar).To(ContainSubstring(`any-object ::= "{" space (string ":" space any-value ("," space string ":" space any-value)*)? "}" space`))
			Expect(grammar).To(ContainSubstring(`any-array ::= "[" space (any-value ("," space any-value)*)? "]" space`))
		})

		It("handles multi-type array definitions like [string, null]", func() {
			// Type defined as an array should not panic
			multiTypeSchema := `{
				"type": "object",
				"properties": {
					"street": {
						"description": "The given street name where the company resides.",
						"type": ["string", "null"]
					},
					"city": {
						"description": "The given city where the company resides.",
						"type": ["string", "null"]
					}
				}
			}`

			grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(multiTypeSchema))
			Expect(err).To(BeNil())
			// The grammar should contain rules for both string and null types
			Expect(grammar).To(ContainSubstring("string"))
			Expect(grammar).To(ContainSubstring("null"))
			// Should not panic and should generate valid grammar
			Expect(grammar).ToNot(BeEmpty())
		})

		It("handles complex nested schema with multi-type arrays (issue #5572)", func() {
			complexSchema := `{
				"type": "object",
				"properties": {
					"companylist": {
						"type": "array",
						"items": {
							"type": "object",
							"properties": {
								"companyname": {
									"description": "The given name of the company.",
									"type": "string"
								},
								"street": {
									"description": "The given street name where the company resides.",
									"type": ["string", "null"]
								},
								"city": {
									"description": "The given city where the company resides.",
									"type": ["string", "null"]
								}
							},
							"additionalProperties": false,
							"required": ["companyname", "street", "city"]
						}
					},
					"filter": {
						"description": "The type we should filter the list of companies by.",
						"type": "string"
					}
				},
				"required": ["companylist", "filter"],
				"additionalProperties": false
			}`

			grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(complexSchema))
			Expect(err).To(BeNil())
			// The grammar should be generated without panic
			Expect(grammar).ToNot(BeEmpty())
			// Should contain object and array structures
			Expect(grammar).To(ContainSubstring("{"))
			Expect(grammar).To(ContainSubstring("["))
		})
	})
})

var _ = Describe("JSON schema property ordering (issue #10052)", func() {
	// A function-call shaped schema. The grammar must honor the configured
	// properties_order. Before the fix, the sort guard `aOrder != 0 && bOrder != 0`
	// treated the first listed key (index 0) as "unset" and fell back to
	// alphabetical order, so "arguments" was emitted before "name" even when
	// properties_order put name first.
	const schema = `{
		"type": "object",
		"properties": {
			"name": {"type": "string"},
			"arguments": {"type": "object", "properties": {"cmd": {"type": "string"}}}
		}
	}`

	// keyIndex finds the position of an object-key literal (escaped as \"key\"
	// in GBNF), which only appears where the key is emitted in the rule — not
	// in derived rule names like root-name.
	keyIndex := func(grammar, key string) int {
		return strings.Index(grammar, `\"`+key+`\"`)
	}

	It("honors properties_order with name listed first (index 0)", func() {
		grammar, err := NewJSONSchemaConverter("name,arguments").GrammarFromBytes([]byte(schema))
		Expect(err).To(BeNil())
		ni := keyIndex(grammar, "name")
		ai := keyIndex(grammar, "arguments")
		Expect(ni).To(BeNumerically(">=", 0))
		Expect(ai).To(BeNumerically(">=", 0))
		Expect(ni).To(BeNumerically("<", ai),
			"properties_order lists name first, so the grammar must emit \"name\" before \"arguments\"")
	})

	It("keeps alphabetical order when properties_order is empty", func() {
		grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
		Expect(err).To(BeNil())
		// No explicit order: keys fall back to alphabetical, so "arguments"
		// precedes "name". This is the documented default and must not change.
		Expect(keyIndex(grammar, "arguments")).To(BeNumerically("<", keyIndex(grammar, "name")))
	})

	It("sorts keys present in properties_order ahead of unlisted keys", func() {
		const schemaWithExtra = `{
			"type": "object",
			"properties": {
				"name": {"type": "string"},
				"arguments": {"type": "object", "properties": {"cmd": {"type": "string"}}},
				"aaa_unlisted": {"type": "string"}
			}
		}`
		// "aaa_unlisted" is alphabetically first but not in the order list, so
		// it must still come after the listed name/arguments keys.
		grammar, err := NewJSONSchemaConverter("name,arguments").GrammarFromBytes([]byte(schemaWithExtra))
		Expect(err).To(BeNil())
		Expect(keyIndex(grammar, "name")).To(BeNumerically("<", keyIndex(grammar, "arguments")))
		Expect(keyIndex(grammar, "arguments")).To(BeNumerically("<", keyIndex(grammar, "aaa_unlisted")))
	})
})

var _ = Describe("JSON schema collection and string bounds", func() {
	It("enforces bounded strings and enum arrays", func() {
		schema := `{
			"type": "object",
			"properties": {
				"arrival_cues": {
					"type": "array",
					"minItems": 1,
					"maxItems": 4,
					"items": {"type": "string", "enum": ["animal", "carried_items"]}
				},
				"spoken_line": {"type": "string", "minLength": 2, "maxLength": 120}
			}
		}`

		grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
		Expect(err).ToNot(HaveOccurred())
		Expect(grammar).To(ContainSubstring(`root-arrival-cues ::= "[" space root-arrival-cues-item ("," space root-arrival-cues-item){0,3} "]" space`))
		Expect(grammar).To(ContainSubstring(`root-spoken-line ::= "\"" char{2,120} "\"" space`))
	})

	It("supports empty bounded arrays", func() {
		schema := `{"type":"array","maxItems":0,"items":{"type":"string"}}`
		grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
		Expect(err).ToNot(HaveOccurred())
		Expect(grammar).To(ContainSubstring(`root ::= "[" space "]" space`))
	})

	It("retains unbounded array behavior when no bounds are supplied", func() {
		schema := `{"type":"array","items":{"type":"string"}}`
		grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
		Expect(err).ToNot(HaveOccurred())
		Expect(grammar).To(ContainSubstring(`root ::= "[" space (string ("," space string)*)? "]" space`))
	})

	It("drops a bound above the repetition cap instead of failing the grammar", func() {
		grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(`{"type":"string","maxLength":5000}`))
		Expect(err).ToNot(HaveOccurred())
		Expect(grammar).ToNot(ContainSubstring("char{"))
		Expect(grammar).To(ContainSubstring(`)* "\"" space`))

		grammar, err = NewJSONSchemaConverter("").GrammarFromBytes([]byte(`{"type":"array","minItems":2,"maxItems":1e9,"items":{"type":"string"}}`))
		Expect(err).ToNot(HaveOccurred())
		Expect(grammar).To(ContainSubstring(`root ::= "[" space string ("," space string)+ "]" space`))

		grammar, err = NewJSONSchemaConverter("").GrammarFromBytes([]byte(`{"type":"string","minLength":3000,"maxLength":4000}`))
		Expect(err).ToNot(HaveOccurred())
		Expect(grammar).ToNot(ContainSubstring("char{"))
	})

	DescribeTable("rejects invalid schema bounds",
		func(schema, message string) {
			_, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
			Expect(err).To(MatchError(ContainSubstring(message)))
		},
		Entry("negative", `{"type":"array","minItems":-1,"items":{"type":"string"}}`, "minItems must be a non-negative integer"),
		Entry("fractional", `{"type":"string","maxLength":1.5}`, "maxLength must be a non-negative integer"),
		Entry("inverted", `{"type":"array","minItems":5,"maxItems":4,"items":{"type":"string"}}`, "minItems cannot exceed maxItems"),
	)
})

var _ = Describe("JSON schema $ref resolution", func() {
	It("resolves draft-07 #/definitions references", func() {
		const withDefinitions = `{
			"definitions": {"Point": {"type": "object", "properties": {"x": {"type": "integer"}, "y": {"type": "integer"}}}},
			"type": "object",
			"properties": {"from": {"$ref": "#/definitions/Point"}, "to": {"$ref": "#/definitions/Point"}}
		}`
		const withDefs = `{
			"$defs": {"Point": {"type": "object", "properties": {"x": {"type": "integer"}, "y": {"type": "integer"}}}},
			"type": "object",
			"properties": {"from": {"$ref": "#/$defs/Point"}, "to": {"$ref": "#/$defs/Point"}}
		}`
		got, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(withDefinitions))
		Expect(err).ToNot(HaveOccurred())
		want, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(withDefs))
		Expect(err).ToNot(HaveOccurred())
		// Rule order in the output can differ between runs; compare the rules.
		Expect(strings.Split(got, "\n")).To(ConsistOf(strings.Split(want, "\n")))
	})

	It("decodes JSON Pointer escapes in the reference", func() {
		const schema = `{
			"$defs": {"a/b": {"type": "integer"}, "c~d": {"type": "boolean"}},
			"type": "object",
			"properties": {"n": {"$ref": "#/$defs/a~1b"}, "f": {"$ref": "#/$defs/c~0d"}}
		}`
		grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
		Expect(err).ToNot(HaveOccurred())
		Expect(grammar).To(ContainSubstring(`"\"n\"" space ":" space integer`))
		Expect(grammar).To(ContainSubstring(`"\"f\"" space ":" space boolean`))
	})

	It("reports a missing definition and a non-local reference", func() {
		_, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(`{"definitions": {}, "$ref": "#/definitions/Missing"}`))
		Expect(err).To(MatchError(ContainSubstring("definition not found: #/definitions/Missing")))
		_, err = NewJSONSchemaConverter("").GrammarFromBytes([]byte(`{"$ref": "https://example.com/schema.json"}`))
		Expect(err).To(MatchError(ContainSubstring("invalid reference format")))
	})

	It("resolves #/definitions in the llama 3.1 converter too", func() {
		const schema = `{
			"definitions": {"City": {"type": "string"}},
			"oneOf": [{"type": "object", "properties": {
				"function": {"const": "get_weather"},
				"arguments": {"type": "object", "properties": {"city": {"$ref": "#/definitions/City"}}}
			}}]
		}`
		_, err := NewLLama31SchemaConverter("function").GrammarFromBytes([]byte(schema))
		Expect(err).ToNot(HaveOccurred())
	})
})

var _ = Describe("JSON schema non-object subschemas", func() {
	// Boolean schemas are valid JSON Schema, and a client can send any JSON
	// value where a subschema belongs. The converters used to panic on the type
	// assertion; they now return an error for the request.
	DescribeTable("returns an error instead of panicking",
		func(schema, message string) {
			var err error
			Expect(func() {
				_, err = NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
			}).ToNot(Panic())
			Expect(err).To(MatchError(ContainSubstring(message)))

			Expect(func() {
				_, err = NewLLama31SchemaConverter("function").GrammarFromBytes([]byte(schema))
			}).ToNot(Panic())
			Expect(err).To(MatchError(ContainSubstring(message)))
		},
		Entry("boolean property schema", `{"type":"object","properties":{"a":true}}`, "unsupported boolean schema at properties.a"),
		Entry("string property schema", `{"type":"object","properties":{"a":"string"}}`, "invalid schema at properties.a: expected an object, got string"),
		Entry("boolean anyOf alternative", `{"anyOf":[{"type":"string"},true]}`, "unsupported boolean schema at anyOf[1]"),
		Entry("null oneOf alternative", `{"oneOf":[null]}`, "invalid schema at oneOf[0]: expected an object, got <nil>"),
	)
})

var _ = Describe("JSON schema grammar cyclic $ref handling", func() {
	// A client-supplied grammar_json_functions schema with a cyclic $ref used to
	// recurse until the goroutine stack overflowed, crashing the whole process
	// instead of failing the single request. The converter must now return an
	// error for such schemas rather than recursing forever.
	It("returns an error for a directly self-referential $ref", func() {
		const schema = `{
			"$defs": {"A": {"$ref": "#/$defs/A"}},
			"oneOf": [{"type": "object", "properties": {"x": {"$ref": "#/$defs/A"}}}]
		}`
		_, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("cyclic $ref"))
	})

	It("returns an error for an indirect $ref cycle (A -> B -> A)", func() {
		const schema = `{
			"$defs": {
				"A": {"type": "object", "properties": {"b": {"$ref": "#/$defs/B"}}},
				"B": {"type": "object", "properties": {"a": {"$ref": "#/$defs/A"}}}
			},
			"$ref": "#/$defs/A"
		}`
		_, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("cyclic $ref"))
	})

	It("still resolves a non-cyclic $ref reused by sibling properties", func() {
		const schema = `{
			"$defs": {"Leaf": {"type": "string"}},
			"type": "object",
			"properties": {
				"x": {"$ref": "#/$defs/Leaf"},
				"y": {"$ref": "#/$defs/Leaf"}
			}
		}`
		grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
		Expect(err).To(BeNil())
		Expect(grammar).ToNot(BeEmpty())
	})

	// A deeply nested but acyclic schema has no $ref cycle to catch, yet it can
	// still recurse deeply enough to exhaust the goroutine stack. The bounded
	// depth counter must reject it with an ordinary error instead of crashing.
	It("returns an error for a schema nested deeper than the depth limit", func() {
		// Wrap a string leaf in enough nested "array"/"items" layers to exceed
		// maxSchemaDepth; each layer is one visit() recursion.
		const layers = 400
		schema := `{"type": "string"}`
		for i := 0; i < layers; i++ {
			schema = `{"type": "array", "items": ` + schema + `}`
		}
		_, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("maximum depth"))
	})

	It("still builds a grammar for a moderately nested acyclic schema", func() {
		const layers = 32
		schema := `{"type": "string"}`
		for i := 0; i < layers; i++ {
			schema = `{"type": "array", "items": ` + schema + `}`
		}
		grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
		Expect(err).To(BeNil())
		Expect(grammar).ToNot(BeEmpty())
	})
})

var _ = Describe("JSON string grammar control character exclusion (issue #13414)", func() {
	extractRule := func(grammar, ruleName string) string {
		prefix := ruleName + " ::= "
		lines := strings.Split(grammar, "\n")
		start := -1
		for i, line := range lines {
			if strings.HasPrefix(line, prefix) {
				start = i
				break
			}
		}
		Expect(start).To(BeNumerically(">=", 0), "expected rule %q in grammar:\n%s", ruleName, grammar)
		var ruleLines []string
		ruleLines = append(ruleLines, lines[start])
		for _, line := range lines[start+1:] {
			if strings.Contains(line, " ::= ") || strings.Contains(line, "  ::=") {
				break
			}
			ruleLines = append(ruleLines, line)
		}
		return strings.Join(ruleLines, "\n")
	}

	It("excludes unescaped control characters in JSON schema string rules", func() {
		const schema = `{
			"type": "object",
			"properties": {
				"description": {"type": "string"}
			},
			"required": ["description"]
		}`

		grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
		Expect(err).ToNot(HaveOccurred())

		stringRule := extractRule(grammar, "string")
		Expect(stringRule).To(ContainSubstring(`[^"\\\x7F\x00-\x1F]`))
		Expect(stringRule).ToNot(ContainSubstring(`[^"\\]`))
		Expect(stringRule).To(ContainSubstring(`"\\" (["\\/bfnrt] | "u" [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F] [0-9a-fA-F])`))

		// Verify the emitted character class actually rejects every RFC 8259
		// control character (U+0000-U+001F), DEL (U+007F), quote, and backslash,
		// while allowing printable ASCII and Unicode characters.
		charClassMatch := regexp.MustCompile(`\[\^[^\]]+\]`).FindString(stringRule)
		Expect(charClassMatch).ToNot(BeEmpty())
		charClassRE := regexp.MustCompile("^" + charClassMatch + "$")

		for r := rune(0x00); r <= 0x1F; r++ {
			Expect(charClassRE.MatchString(string(r))).To(BeFalse(), "control char U+%04X must be excluded", r)
		}
		Expect(charClassRE.MatchString(string(rune(0x7F)))).To(BeFalse(), "DEL U+007F must be excluded")
		Expect(charClassRE.MatchString(`"`)).To(BeFalse())
		Expect(charClassRE.MatchString(`\`)).To(BeFalse())

		for _, r := range []rune{' ', 'a', 'Z', '0', '~', 'é', '中'} {
			Expect(charClassRE.MatchString(string(r))).To(BeTrue(), "printable char %q must be allowed", r)
		}

		// freestring is used for non-JSON prose outside tool calls and must
		// keep allowing raw newlines and other characters except NUL.
		freeStringRule := extractRule(grammar, "freestring")
		Expect(freeStringRule).To(ContainSubstring(`[^\x00]`))
	})

	It("excludes unescaped control characters for root-level string schemas", func() {
		grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(`{"type": "string"}`))
		Expect(err).ToNot(HaveOccurred())

		rootRule := extractRule(grammar, "root")
		Expect(rootRule).To(ContainSubstring(`[^"\\\x7F\x00-\x1F]`))
		Expect(rootRule).ToNot(ContainSubstring(`[^"\\]`))
	})

	It("excludes unescaped control characters for multi-type string unions", func() {
		const schema = `{
			"type": "object",
			"properties": {
				"description": {"type": ["string", "null"]}
			}
		}`

		grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
		Expect(err).ToNot(HaveOccurred())

		propRule := extractRule(grammar, "root-description")
		Expect(propRule).To(ContainSubstring(`[^"\\\x7F\x00-\x1F]`))
		Expect(propRule).ToNot(ContainSubstring(`[^"\\]`))
	})
})

// A type list such as ["object", "null"] (how OpenAI strict mode writes an
// optional field) must allow every listed type, also when the schema has
// keywords for one of them: properties, items, or a length bound.
var _ = Describe("JSON schema type lists with typed keywords", func() {
	// ruleBody returns the right-hand side of a one-line rule.
	ruleBody := func(grammar, ruleName string) string {
		for _, line := range strings.Split(grammar, "\n") {
			if body, ok := strings.CutPrefix(line, ruleName+" ::= "); ok {
				return body
			}
		}
		Fail("no rule " + ruleName + " in grammar:\n" + grammar)
		return ""
	}

	DescribeTable("allows each listed type",
		func(schema, rootRule string, typeRules map[string]string) {
			grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
			Expect(err).ToNot(HaveOccurred())
			Expect(ruleBody(grammar, "root")).To(Equal(rootRule))
			for name, rule := range typeRules {
				Expect(ruleBody(grammar, name)).To(Equal(rule), name)
			}
		},
		Entry("a nullable object with properties",
			`{"type": ["object", "null"], "properties": {"a": {"type": "string"}}}`,
			`(root-object | null)`,
			map[string]string{
				"root-object": `"{" space "\"a\"" space ":" space string "}" space`,
				"null":        `"null" space`,
			}),
		Entry("null listed first",
			`{"type": ["null", "object"], "properties": {"a": {"type": "string"}}}`,
			`(null | root-object)`,
			map[string]string{"root-object": `"{" space "\"a\"" space ":" space string "}" space`}),
		Entry("a nullable array with items",
			`{"type": ["array", "null"], "items": {"type": "string"}}`,
			`(root-array | null)`,
			map[string]string{"root-array": `"[" space (string ("," space string)*)? "]" space`}),
		Entry("a nullable string with a length bound",
			`{"type": ["string", "null"], "maxLength": 5}`,
			`(root-string | null)`,
			map[string]string{"root-string": `"\"" char{0,5} "\"" space`}),
	)

	It("keeps a nullable nested object optional", func() {
		const schema = `{
			"type": "object",
			"properties": {
				"o": {"type": ["object", "null"], "properties": {"x": {"type": "integer"}}}
			}
		}`
		grammar, err := NewJSONSchemaConverter("").GrammarFromBytes([]byte(schema))
		Expect(err).ToNot(HaveOccurred())
		Expect(ruleBody(grammar, "root-o")).To(Equal(`(root-o-object | null)`))
		Expect(ruleBody(grammar, "root-o-object")).To(Equal(`"{" space "\"x\"" space ":" space integer "}" space`))
	})
})

// gbnfLiterals decodes a rule body made only of quoted literals separated by
// "|", with the escapes llama.cpp's grammar parser accepts inside a literal
// (\\, \", \n, \r, \t, \[, \], \xHH, \uHHHH, \UHHHHHHHH). It fails when a
// literal ends early, so an unescaped quote that cuts a literal short is
// caught as well.
func gbnfLiterals(body string) []string {
	var out []string
	i := 0
	skipSpace := func() {
		for i < len(body) && (body[i] == ' ' || body[i] == '\t' || body[i] == '\n') {
			i++
		}
	}
	for {
		skipSpace()
		Expect(i).To(BeNumerically("<", len(body)), "expected a literal in %q", body)
		Expect(body[i]).To(Equal(byte('"')), "expected a literal at %d in %q", i, body)
		i++
		var lit strings.Builder
		for {
			Expect(i).To(BeNumerically("<", len(body)), "unterminated literal in %q", body)
			c := body[i]
			if c == '"' {
				i++
				break
			}
			if c == '\\' {
				Expect(i+1).To(BeNumerically("<", len(body)), "dangling escape in %q", body)
				switch e := body[i+1]; e {
				case '\\', '"', '[', ']':
					lit.WriteByte(e)
				case 'n':
					lit.WriteByte('\n')
				case 'r':
					lit.WriteByte('\r')
				case 't':
					lit.WriteByte('\t')
				case 'x', 'u', 'U':
					size := map[byte]int{'x': 2, 'u': 4, 'U': 8}[e]
					Expect(i+2+size).To(BeNumerically("<=", len(body)), "short escape in %q", body)
					r, err := strconv.ParseUint(body[i+2:i+2+size], 16, 32)
					Expect(err).ToNot(HaveOccurred(), "bad escape in %q", body)
					lit.WriteRune(rune(r))
					i += size
				default:
					Fail(fmt.Sprintf("unsupported escape \\%c in %q", e, body))
				}
				i += 2
				continue
			}
			lit.WriteByte(c)
			i++
		}
		out = append(out, lit.String())
		skipSpace()
		if i == len(body) {
			return out
		}
		Expect(body[i]).To(Equal(byte('|')), "unexpected text after a literal at %d in %q", i, body)
		i++
	}
}

func grammarRule(grammar, name string) string {
	for _, line := range strings.Split(grammar, "\n") {
		if body, ok := strings.CutPrefix(line, name+" ::= "); ok {
			return body
		}
	}
	Fail(fmt.Sprintf("no rule %q in grammar:\n%s", name, grammar))
	return ""
}

var _ = Describe("JSON schema grammar literal escaping", func() {
	// Values whose JSON encoding contains a backslash: a quote, a backslash,
	// and control characters that JSON writes as \n, \t, \u0001.
	values := []string{`say "hi"`, `C:\tmp\new`, "line1\nline2", "a\tb", "x\x01y"}

	// Each literal must make the model write exactly the JSON encoding of the
	// value, which must decode back to the value.
	expectJSONLiterals := func(body string, want []string) {
		lits := gbnfLiterals(body)
		Expect(lits).To(HaveLen(len(want)))
		for i, lit := range lits {
			var got string
			Expect(json.Unmarshal([]byte(lit), &got)).To(Succeed(), "literal %q is not valid JSON", lit)
			Expect(got).To(Equal(want[i]))
		}
	}

	It("emits enum values that decode back to the same strings", func() {
		enum := make([]any, len(values))
		for i, v := range values {
			enum[i] = v
		}
		grammar, err := NewJSONSchemaConverter("").Grammar(map[string]any{"enum": enum})
		Expect(err).ToNot(HaveOccurred())
		expectJSONLiterals(grammarRule(grammar, "root"), values)
	})

	It("keeps HTML characters as written instead of \\u escapes", func() {
		grammar, err := NewJSONSchemaConverter("").Grammar(map[string]any{"enum": []any{"R&D", "<b>"}})
		Expect(err).ToNot(HaveOccurred())
		Expect(gbnfLiterals(grammarRule(grammar, "root"))).To(Equal([]string{`"R&D"`, `"<b>"`}))
	})

	It("emits const values that decode back to the same string", func() {
		for _, v := range values {
			grammar, err := NewJSONSchemaConverter("").Grammar(map[string]any{"const": v})
			Expect(err).ToNot(HaveOccurred())
			expectJSONLiterals(grammarRule(grammar, "root"), []string{v})
		}
	})

	It("emits property names that decode back to the same key", func() {
		grammar, err := NewJSONSchemaConverter("").Grammar(map[string]any{
			"type":       "object",
			"properties": map[string]any{`a"b\c`: map[string]any{"const": 1}},
		})
		Expect(err).ToNot(HaveOccurred())
		root := grammarRule(grammar, "root")
		key, _, ok := strings.Cut(strings.TrimPrefix(root, `"{" space `), ` space ":"`)
		Expect(ok).To(BeTrue(), root)
		expectJSONLiterals(key, []string{`a"b\c`})
	})

	It("escapes enum values in the llama 3.1 grammar too", func() {
		grammar, err := NewLLama31SchemaConverter("function").Grammar(map[string]any{
			"oneOf": []any{map[string]any{
				"type": "object",
				"properties": map[string]any{
					"function": map[string]any{"const": "lookup"},
					"arguments": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"path": map[string]any{"enum": []any{`C:\tmp`, `say "hi"`}},
						},
					},
				},
			}},
		})
		Expect(err).ToNot(HaveOccurred())
		expectJSONLiterals(grammarRule(grammar, "root-0-arguments-path"), []string{`C:\tmp`, `say "hi"`})
	})
})
