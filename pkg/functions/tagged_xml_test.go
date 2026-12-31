package functions_test

import (
	"encoding/json"
	"strings"

	. "github.com/mudler/LocalAI/pkg/functions"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func callXML(name string, params ...string) string {
	var b strings.Builder
	b.WriteString("<tool_call>\n<function=" + name + ">\n")
	for i := 0; i+1 < len(params); i += 2 {
		b.WriteString("<parameter=" + params[i] + ">\n" + params[i+1] + "\n</parameter>\n")
	}
	b.WriteString("</function>\n</tool_call>")
	return b.String()
}

var weatherTools = Functions{
	{
		Name: "get_weather",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"city":  map[string]any{"type": "string"},
				"days":  map[string]any{"type": "integer"},
				"units": map[string]any{"type": "string"},
				"flag":  map[string]any{"type": "boolean"},
				"opts":  map[string]any{"type": "object"},
				"ids":   map[string]any{"type": "array"},
				"score": map[string]any{"type": "number"},
			},
			"required": []any{"city"},
		},
	},
}

var _ = Describe("tagged-xml tool calls", func() {
	Describe("ParseTaggedXML", func() {
		type row struct {
			name    string
			in      string
			calls   []FuncCallResults
			content string
			pending bool
		}
		rows := []row{
			{
				name:  "single call",
				in:    callXML("get_weather", "city", "Rome", "days", "3"),
				calls: []FuncCallResults{{Name: "get_weather", Arguments: `{"city":"Rome","days":3}`}},
			},
			{
				name: "parallel calls with text before",
				in: "I will check both.\n\n" + callXML("get_weather", "city", "Rome") + "\n" +
					callXML("get_weather", "city", "Paris"),
				calls: []FuncCallResults{
					{Name: "get_weather", Arguments: `{"city":"Rome"}`},
					{Name: "get_weather", Arguments: `{"city":"Paris"}`},
				},
				content: "I will check both.",
			},
			{
				name:    "text after the calls is kept",
				in:      callXML("a", "x", "1") + "\nDone.",
				calls:   []FuncCallResults{{Name: "a", Arguments: `{"x":1}`}},
				content: "Done.",
			},
			{
				name:  "multi-line value keeps inner newlines",
				in:    callXML("write", "text", "line1\nline2\n\nline4"),
				calls: []FuncCallResults{{Name: "write", Arguments: `{"text":"line1\nline2\n\nline4"}`}},
			},
			{
				name:  "nested JSON value is compacted and typed",
				in:    callXML("f", "opts", "{\"a\": [1, 2], \"b\": {\"c\": \"x\"}}", "ids", "[1, 2, 3]"),
				calls: []FuncCallResults{{Name: "f", Arguments: `{"opts":{"a":[1,2],"b":{"c":"x"}},"ids":[1,2,3]}`}},
			},
			{
				name:  "python spellings and literals",
				in:    callXML("f", "a", "True", "b", "False", "c", "None", "d", "1.50", "e", "007"),
				calls: []FuncCallResults{{Name: "f", Arguments: `{"a":true,"b":false,"c":null,"d":1.50,"e":"007"}`}},
			},
			{
				name:  "value without newlines around it",
				in:    "<tool_call><function=f><parameter=x>hello</parameter></function></tool_call>",
				calls: []FuncCallResults{{Name: "f", Arguments: `{"x":"hello"}`}},
			},
			{
				name:  "value that holds angle brackets",
				in:    callXML("f", "code", "if a < b && c > d { return \"<ok>\" }"),
				calls: []FuncCallResults{{Name: "f", Arguments: `{"code":"if a < b && c > d { return \"<ok>\" }"}`}},
			},
			{
				name:  "call without arguments",
				in:    "<tool_call>\n<function=ping>\n</function>\n</tool_call>",
				calls: []FuncCallResults{{Name: "ping", Arguments: `{}`}},
			},
			{
				name:  "missing closing tool_call tag",
				in:    "<tool_call>\n<function=ping>\n</function>",
				calls: []FuncCallResults{{Name: "ping", Arguments: `{}`}},
			},
			{
				name:  "bare function block",
				in:    "<function=ping>\n<parameter=a>\n1\n</parameter>\n</function>",
				calls: []FuncCallResults{{Name: "ping", Arguments: `{"a":1}`}},
			},
			{
				name:    "no call is plain content",
				in:      "The weather is fine. Use a < b.",
				content: "The weather is fine. Use a < b.",
			},
			{
				name:    "unfinished call is pending and stays content",
				in:      "Let me see.\n<tool_call>\n<function=get_weather>\n<parameter=city>\nRo",
				content: "Let me see.\n<tool_call>\n<function=get_weather>\n<parameter=city>\nRo",
				pending: true,
			},
			{
				name:    "cut inside the opening tag",
				in:      "ok <tool_call>\n<func",
				content: "ok <tool_call>\n<func",
				pending: true,
			},
			{
				name:    "empty function name degrades to content",
				in:      "<tool_call>\n<function=>\n</function>\n</tool_call>",
				content: "<tool_call>\n<function=>\n</function>\n</tool_call>",
			},
			{
				name:    "garbage after the tag degrades to content",
				in:      "hello <tool_call> garbage",
				content: "hello <tool_call> garbage",
			},
			{
				name:    "bad block, then a good one",
				in:      "<tool_call>oops</tool_call>\n" + callXML("a", "x", "y"),
				calls:   []FuncCallResults{{Name: "a", Arguments: `{"x":"y"}`}},
				content: "<tool_call>oops</tool_call>",
			},
			{
				name:  "later duplicate parameter wins",
				in:    callXML("f", "x", "1", "x", "2"),
				calls: []FuncCallResults{{Name: "f", Arguments: `{"x":2}`}},
			},
		}
		for _, r := range rows {
			It(r.name, func() {
				got := ParseTaggedXML(r.in)
				Expect(got.Calls).To(Equal(r.calls))
				Expect(got.Content).To(Equal(r.content))
				Expect(got.Pending).To(Equal(r.pending))
				for _, c := range got.Calls {
					Expect(json.Valid([]byte(c.Arguments))).To(BeTrue(), c.Arguments)
				}
			})
		}

		It("never panics on every prefix of a long answer", func() {
			full := "Plan.\n" + callXML("a", "x", "1", "o", "{\"k\": [1]}") + "\n" + callXML("b", "s", "t")
			for i := 0; i <= len(full); i++ {
				got := ParseTaggedXML(full[:i])
				for _, c := range got.Calls {
					Expect(json.Valid([]byte(c.Arguments))).To(BeTrue(), full[:i])
				}
			}
			Expect(ParseTaggedXML(full).Calls).To(HaveLen(2))
		})

		It("returns no half call for any prefix", func() {
			one := callXML("get_weather", "city", "Rome", "days", "3")
			for i := 0; i < len(one)-len("</function>\n</tool_call>"); i++ {
				Expect(ParseTaggedXML(one[:i]).Calls).To(BeEmpty(), one[:i])
			}
		})
	})

	Describe("ParseFunctionCall with the tagged-xml preset", func() {
		cfg := FunctionsConfig{XMLFormatPreset: TaggedXMLFormat}
		It("reads the calls and keeps a string that looks like a number", func() {
			got := ParseFunctionCall("Sure.\n"+callXML("a", "id", "42", "name", "x"), cfg)
			Expect(got).To(HaveLen(1))
			Expect(got[0].Arguments).To(MatchJSON(`{"id":42,"name":"x"}`))
		})
		It("does not return a call that was cut off", func() {
			Expect(ParseFunctionCall("<tool_call>\n<function=a>\n<parameter=x>\n1\n</parameter>\n", cfg)).To(BeEmpty())
		})
		It("is selected by the format type a backend reports", func() {
			c := FunctionsConfig{ToolFormatMarkers: &ToolFormatMarkers{FormatType: TaggedXMLFormat}}
			Expect(UsesTaggedXML(c)).To(BeTrue())
			Expect(ParseFunctionCall(callXML("a", "x", "1"), c)).To(HaveLen(1))
		})
		It("is not selected by default", func() {
			Expect(UsesTaggedXML(FunctionsConfig{})).To(BeFalse())
			Expect(UsesTaggedXML(FunctionsConfig{XMLFormatPreset: "qwen3.5"})).To(BeFalse())
		})
		It("has a preset format for the stream parsers", func() {
			Expect(GetXMLFormatPreset(TaggedXMLFormat)).NotTo(BeNil())
		})
	})

	Describe("generic parsers on the same format (no preset)", func() {
		It("still read a single and a mixed parallel answer", func() {
			Expect(ParseFunctionCall(callXML("get_weather", "city", "Rome"), FunctionsConfig{})).To(HaveLen(1))
			two := "Let me check.\n\n" + callXML("a", "x", "1") + "\n" + callXML("b", "y", "2")
			Expect(ParseFunctionCall(two, FunctionsConfig{})).To(HaveLen(2))
		})
		It("with the qwen3.5 preset read a single call", func() {
			got := ParseFunctionCall(callXML("get_weather", "city", "Rome"), FunctionsConfig{XMLFormatPreset: "qwen3.5"})
			Expect(got).To(HaveLen(1))
		})
	})

	Describe("TaggedXMLContentFilter", func() {
		answer := "Let me look <it up>.\n\n" + callXML("a", "x", "1")

		sendAt := func(cuts ...int) (string, bool) {
			f := &TaggedXMLContentFilter{}
			var out strings.Builder
			prev := 0
			for _, c := range append(cuts, len(answer)) {
				out.WriteString(f.Push(answer[prev:c]))
				prev = c
			}
			out.WriteString(f.Flush())
			return out.String(), f.InCall()
		}

		It("never sends a tag, whatever the chunk boundaries", func() {
			want := "Let me look <it up>.\n\n"
			for i := 0; i <= len(answer); i++ {
				got, in := sendAt(i)
				Expect(got).To(Equal(want), "one cut at %d", i)
				Expect(in).To(BeTrue())
				for j := i; j <= len(answer); j++ {
					got, _ := sendAt(i, j)
					Expect(got).To(Equal(want), "cuts at %d and %d", i, j)
				}
			}
		})

		It("sends one byte at a time without leaking", func() {
			f := &TaggedXMLContentFilter{}
			var out strings.Builder
			for i := 0; i < len(answer); i++ {
				out.WriteString(f.Push(answer[i : i+1]))
			}
			out.WriteString(f.Flush())
			Expect(out.String()).To(Equal("Let me look <it up>.\n\n"))
		})

		It("releases a held start that turned out to be text", func() {
			f := &TaggedXMLContentFilter{}
			Expect(f.Push("a <tool")).To(Equal("a "))
			Expect(f.Push("box> end")).To(Equal("<toolbox> end"))
			Expect(f.Flush()).To(BeEmpty())
			Expect(f.InCall()).To(BeFalse())
		})

		It("flushes a held start when the answer ends", func() {
			f := &TaggedXMLContentFilter{}
			Expect(f.Push("done <func")).To(Equal("done "))
			Expect(f.Flush()).To(Equal("<func"))
		})
	})

	Describe("CoerceArguments", func() {
		coerce := func(args string) string {
			return CoerceArguments(FuncCallResults{Name: "get_weather", Arguments: args}, weatherTools).Arguments
		}
		It("turns a number into the string the schema asks for", func() {
			Expect(coerce(`{"city":42,"units":1.50}`)).To(MatchJSON(`{"city":"42","units":"1.50"}`))
		})
		It("turns a boolean into a string", func() {
			Expect(coerce(`{"city":true}`)).To(MatchJSON(`{"city":"true"}`))
		})
		It("reads strings as the types the schema asks for", func() {
			Expect(coerce(`{"days":"3","score":"2.5","flag":"True","opts":"{\"a\": 1}","ids":"[1, 2]"}`)).
				To(MatchJSON(`{"days":3,"score":2.5,"flag":true,"opts":{"a":1},"ids":[1,2]}`))
		})
		It("leaves values that fit, unknown parameters and bad text alone", func() {
			in := `{"city":"Rome","days":3,"extra":7,"flag":"maybe","score":3}`
			Expect(coerce(in)).To(Equal(in))
		})
		It("does not turn a fraction into an integer", func() {
			Expect(coerce(`{"days":"2.5"}`)).To(MatchJSON(`{"days":"2.5"}`))
		})
		It("leaves a tool that is not declared, or has no schema, alone", func() {
			c := FuncCallResults{Name: "other", Arguments: `{"a":1}`}
			Expect(CoerceArguments(c, weatherTools)).To(Equal(c))
			Expect(CoerceArguments(FuncCallResults{Name: "n", Arguments: `{"a":1}`}, Functions{{Name: "n"}})).
				To(Equal(FuncCallResults{Name: "n", Arguments: `{"a":1}`}))
		})
		It("leaves arguments that are not an object alone", func() {
			c := FuncCallResults{Name: "get_weather", Arguments: `{"city":`}
			Expect(CoerceArguments(c, weatherTools)).To(Equal(c))
		})
		It("keeps a string value that looks like a number with the full pipeline", func() {
			calls := ParseFunctionCall(callXML("get_weather", "city", "007", "days", "3"), FunctionsConfig{XMLFormatPreset: TaggedXMLFormat})
			Expect(calls).To(HaveLen(1))
			out, dropped := SplitFuncCallsFor(DropContext{Source: DropSourceText}, calls, weatherTools, "", nil)
			Expect(dropped).To(BeEmpty())
			Expect(out[0].Arguments).To(MatchJSON(`{"city":"007","days":3}`))
		})
		It("turns 42 back into a string through the pipeline", func() {
			calls := ParseFunctionCall(callXML("get_weather", "city", "42"), FunctionsConfig{XMLFormatPreset: TaggedXMLFormat})
			out, _ := SplitFuncCallsFor(DropContext{Source: DropSourceText}, calls, weatherTools, "", nil)
			Expect(out[0].Arguments).To(MatchJSON(`{"city":"42"}`))
		})
	})
})
