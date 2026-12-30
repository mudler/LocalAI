package templates_test

import (
	"encoding/json"
	"strings"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	. "github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/pkg/functions"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The Go templates of a model that writes tool calls in the tagged-xml format
// (MiniCPM-o 5.5, Qwen3-Coder). They reproduce what the model's own chat
// template renders when LocalAI builds the prompt itself, that is without
// `use_tokenizer_template`. The same text is the example of the docs.
const minicpmChatMessage = `{{- if eq .RoleName "tool" -}}
{{- if ne .PrevRole "tool" }}<|im_start|>user
{{ end -}}
<tool_response>
{{ trim .Content }}
</tool_response>
{{- if ne .NextRole "tool" }}<|im_end|>{{ end -}}
{{- else if eq .RoleName "assistant" -}}
<|im_start|>assistant
<think>

</think>

{{ trim .Content }}
{{- range $i, $tc := .FunctionCall -}}
{{- if eq $i 0 }}{{ if trim $.Content }}

{{ end }}{{ else }}
{{ end -}}
<tool_call>
<function={{ $tc.FunctionCall.Name }}>
{{ range $k, $v := fromJson $tc.FunctionCall.Arguments -}}
<parameter={{ $k }}>
{{ if kindIs "string" $v }}{{ $v }}{{ else if kindIs "bool" $v }}{{ if $v }}True{{ else }}False{{ end }}{{ else }}{{ toJson $v }}{{ end }}
</parameter>
{{ end -}}
</function>
</tool_call>
{{- end }}<|im_end|>
{{- else -}}
<|im_start|>{{ .RoleName }}
{{ trim .Content }}<|im_end|>
{{- end -}}`

const minicpmFunctions = `<|im_start|>system
# Tools

You have access to the following functions:

<tools>{{ range .Functions }}
{"type":"function","function":{{ toJson . }}}{{ end }}
</tools>

If you choose to call a function ONLY reply in the following format with NO suffix:

<tool_call>
<function=example_function_name>
<parameter=example_parameter_1>
value_1
</parameter>
<parameter=example_parameter_2>
This is the value for the second parameter
that can span
multiple lines
</parameter>
</function>
</tool_call>

<IMPORTANT>
Reminder:
- Function calls MUST follow the specified format: an inner <function=...></function> block must be nested within <tool_call></tool_call> XML tags
- Required parameters MUST be specified
- You may provide optional reasoning for your function call in natural language BEFORE the function call, but NOT after
- If there is no function call available, answer the question like normal with your current knowledge and do not tell the user about function calls
</IMPORTANT>{{ if .SystemPrompt }}

{{ .SystemPrompt }}{{ end }}<|im_end|>
{{ .Input }}
<|im_start|>assistant
<think>

</think>

`

const weatherToolJSON = `{"type":"function","function":{"name":"get_weather","description":"Get weather","parameters":{"type":"object","properties":{"city":{"type":"string"},"days":{"type":"integer"}},"required":["city"]}}}`

// weatherFunctions decodes the tool from JSON, as a request does, so the
// parameters keep the key order of the client.
func weatherFunctions() []functions.Function {
	var fn functions.Function
	Expect(json.Unmarshal([]byte(`{"name":"get_weather","description":"Get weather","parameters":{"type":"object","properties":{"city":{"type":"string"},"days":{"type":"integer"}},"required":["city"]}}`), &fn)).To(Succeed())
	return []functions.Function{fn}
}

func toolCall(name, args string) schema.ToolCall {
	return schema.ToolCall{Type: "function", FunctionCall: schema.FunctionCall{Name: name, Arguments: args}}
}

var _ = Describe("tagged-xml tool prompts (MiniCPM-o 5.5)", func() {
	var (
		evaluator *Evaluator
		cfg       *config.ModelConfig
	)
	render := func(msgs []schema.Message) string {
		return evaluator.TemplateMessages(schema.OpenAIRequest{}, msgs, cfg, weatherFunctions(), true)
	}
	golden := func(s string) string { return strings.ReplaceAll(s, "<<TOOLS>>", weatherToolJSON) }

	BeforeEach(func() {
		evaluator = NewEvaluator("")
		cfg = &config.ModelConfig{
			Roles: map[string]string{"user": "user", "assistant": "assistant", "system": "system", "tool": "tool"},
			TemplateConfig: config.TemplateConfig{
				ChatMessage: minicpmChatMessage,
				Functions:   minicpmFunctions,
			},
		}
	})

	It("renders the first turn with the tools in the system turn", func() {
		got := render([]schema.Message{{Role: "user", StringContent: "Weather in Rome and Paris?"}})
		Expect(got).To(Equal(golden(minicpmGoldenFirstTurn)))
	})

	It("renders parallel calls and merges their results into one user turn", func() {
		got := render([]schema.Message{
			{Role: "user", StringContent: "Weather in Rome and Paris?"},
			{Role: "assistant", StringContent: "Checking.", ToolCalls: []schema.ToolCall{
				toolCall("get_weather", `{"city":"Rome","days":3,"flag":true}`),
				toolCall("get_weather", `{"city":"Paris","note":"line1\nline2"}`),
			}},
			{Role: "tool", StringContent: "Sunny 25C"},
			{Role: "tool", StringContent: "Rain 12C"},
		})
		Expect(got).To(Equal(golden(minicpmGoldenParallel)))
	})

	It("renders a call without text and a single result", func() {
		got := render([]schema.Message{
			{Role: "user", StringContent: "Weather in Rome and Paris?"},
			{Role: "assistant", ToolCalls: []schema.ToolCall{toolCall("get_weather", `{"city":"Rome"}`)}},
			{Role: "tool", StringContent: "Sunny 25C"},
		})
		Expect(got).To(Equal(golden(minicpmGoldenSingle)))
	})

	It("writes the config system prompt after the tool instructions", func() {
		cfg.SystemPrompt = "Be brief."
		got := render([]schema.Message{{Role: "user", StringContent: "hi"}})
		Expect(got).To(ContainSubstring("</IMPORTANT>\n\nBe brief.<|im_end|>\n<|im_start|>user\nhi<|im_end|>"))
	})
})
