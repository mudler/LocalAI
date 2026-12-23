package session

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/sashabaranov/go-openai"
)

// TraceStep is one stretch of what a turn sent to the model: the tool schemas
// and the messages of the request, then the reply.
type TraceStep struct {
	Tools    []openai.Tool                  `json:"tools" swaggertype:"array,object"`
	Messages []openai.ChatCompletionMessage `json:"messages" swaggertype:"array,object"` // request messages, then the reply
	// Incomplete says that the reply, the last message, failed or was cut
	// short, so the loop may ask again without it.
	Incomplete bool `json:"incomplete,omitempty"`
}

// TurnTrace is what one turn sent to the model. A turn has more than one
// segment only when its history was rewritten on the way (a summary).
type TurnTrace struct {
	Turn      int         `json:"turn"`
	Truncated bool        `json:"truncated,omitempty"`
	Segments  []TraceStep `json:"segments"`
}

// Add records a request and its reply. Each request of a turn repeats the
// ones before it, so a step that extends the last segment replaces it, as does
// one that asks again without a reply that was incomplete; the schema of a
// tool the new request no longer has stays in the segment. A step
// that would make the JSON of the trace larger than limit bytes is dropped and
// the trace is marked Truncated; a truncated trace takes no more steps, so it
// never has a hole. Data URLs are not kept. Add does not change step.
func (t *TurnTrace) Add(step TraceStep, limit int) {
	if t.Truncated {
		return
	}
	step = withoutData(step)
	segments := slices.Clone(t.Segments)
	if n := len(segments); n > 0 && follows(step.Messages, segments[n-1]) {
		step.Tools = withEarlierTools(step.Tools, segments[n-1].Tools)
		segments[n-1] = step
	} else {
		segments = append(segments, step)
	}
	// Measured with the mark set, so a later refusal cannot pass the limit.
	raw, err := json.Marshal(TurnTrace{Turn: t.Turn, Truncated: true, Segments: segments})
	if err != nil || len(raw) > limit {
		t.Truncated = true
		return
	}
	t.Segments = segments
}

// withEarlierTools appends to tools the schemas of earlier that it does not
// name: the model was sent them too.
func withEarlierTools(tools, earlier []openai.Tool) []openai.Tool {
	have := map[string]bool{}
	for _, t := range tools {
		if t.Function != nil {
			have[t.Function.Name] = true
		}
	}
	for _, t := range earlier {
		if t.Function != nil && !have[t.Function.Name] {
			tools = append(tools, t)
		}
	}
	return tools
}

// follows reports whether a request with messages carries on from last.
func follows(messages []openai.ChatCompletionMessage, last TraceStep) bool {
	if extends(messages, last.Messages) {
		return true
	}
	return last.Incomplete && len(last.Messages) > 0 && extends(messages, last.Messages[:len(last.Messages)-1])
}

// extends reports whether messages begins with all of prefix.
func extends(messages, prefix []openai.ChatCompletionMessage) bool {
	return len(messages) >= len(prefix) && slices.EqualFunc(messages[:len(prefix)], prefix, sameMessage)
}

// sameMessage compares what a replayed message keeps. A reply comes back
// without its reasoning and other extras, so those do not count. b is the
// earlier one: its calls may have no id yet, when the model server sent none
// and the tool loop named them afterwards.
func sameMessage(a, b openai.ChatCompletionMessage) bool {
	return a.Role == b.Role && a.Content == b.Content && a.ToolCallID == b.ToolCallID &&
		slices.EqualFunc(a.MultiContent, b.MultiContent, samePart) &&
		slices.EqualFunc(a.ToolCalls, b.ToolCalls, sameCall)
}

// sameCall compares two tool calls as sameMessage does: an earlier call with
// no id is known by the name of its function.
func sameCall(x, y openai.ToolCall) bool {
	if y.ID == "" {
		return x.Function.Name == y.Function.Name
	}
	return x.ID == y.ID
}

func samePart(a, b openai.ChatMessagePart) bool {
	url := func(p openai.ChatMessagePart) string {
		if p.ImageURL == nil {
			return ""
		}
		return p.ImageURL.URL
	}
	return a.Type == b.Type && a.Text == b.Text && url(a) == url(b)
}

const omittedData = "data:omitted"

// inlineData is a base64 data URL inside other text, such as tool arguments.
// JSON may write each slash as \/.
var inlineData = regexp.MustCompile(`data:[\w.+-]+\\?/[\w.+-]+(?:;[\w.+-]+=[^;,"'\s]*)*;base64,(?:[A-Za-z0-9+_=-]|\\?/)+`)

func omitData(s string) string { return inlineData.ReplaceAllLiteralString(s, omittedData) }

// withoutData returns a copy of step with no data URLs in its messages.
func withoutData(step TraceStep) TraceStep {
	tools := slices.Clone(step.Tools)
	for i, tool := range tools {
		if tool.Function != nil {
			f := *tool.Function
			tools[i].Function = &f
		}
	}
	messages := slices.Clone(step.Messages)
	for i := range messages {
		m := &messages[i]
		m.Content, m.ReasoningContent = omitData(m.Content), omitData(m.ReasoningContent)
		m.Refusal = omitData(m.Refusal)
		m.MultiContent = slices.Clone(m.MultiContent)
		for j := range m.MultiContent {
			p := &m.MultiContent[j]
			p.Text = omitData(p.Text)
			if p.ImageURL == nil {
				continue
			}
			u := *p.ImageURL
			if len(u.URL) >= 5 && strings.EqualFold(u.URL[:5], "data:") {
				u.URL = omittedData
			}
			p.ImageURL = &u
		}
		m.ToolCalls = slices.Clone(m.ToolCalls)
		for j := range m.ToolCalls {
			m.ToolCalls[j].Function.Arguments = omitData(m.ToolCalls[j].Function.Arguments)
		}
		if m.FunctionCall != nil {
			f := *m.FunctionCall
			f.Arguments = omitData(f.Arguments)
			m.FunctionCall = &f
		}
	}
	return TraceStep{Tools: tools, Messages: messages, Incomplete: step.Incomplete}
}
