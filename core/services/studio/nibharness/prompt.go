package nibharness

import (
	"context"
	"regexp"

	"github.com/mudler/cogito"
	"github.com/sashabaranov/go-openai"
)

// nib appends text about itself to every system prompt, whatever the prompt
// is: how to add MCP servers with nib's command line, and that the model is
// "an AI terminal assistant" that loads the "about-nib" skill. A chat of LocalAI
// has no such command or skill, so the model would try to use them. nib has no
// switch for this text, so it is cut from the request on its way to the model.
var nibOwnText = []*regexp.Regexp{
	regexp.MustCompile(`(?s)\s*You can register additional MCP servers from the command line:.*?become available on the next \w+ session\.`),
	regexp.MustCompile(`(?s)\s*You are \w+, an AI terminal assistant\. When the user asks about .*? read the documentation first, then answer\.`),
}

// withoutNibText returns s without the text nib adds about itself.
func withoutNibText(s string) string {
	for _, re := range nibOwnText {
		s = re.ReplaceAllString(s, "")
	}
	return s
}

// hostPromptLLM cuts nib's own text from the system messages of each request.
// Once guard has stopped the tool loop of the turn, it also takes the tools out
// of the request, so the model answers in text and the loop ends the way it
// ends at its step limit.
type hostPromptLLM struct {
	cogito.LLM
	guard *repeatGuard
}

// finalAnswer is the message the tool loop adds when it reaches its step
// limit; the guard asks for the final answer with the same words.
const finalAnswer = "Provide a final response to the user based on the results above. Do not call any tools or output any tool call syntax."

// prepare cleans req and, when the guard has stopped the loop, makes it a
// request for the final answer.
func (l hostPromptLLM) prepare(req openai.ChatCompletionRequest) openai.ChatCompletionRequest {
	req.Messages = clean(req.Messages)
	if len(req.Tools) > 0 && l.guard != nil && l.guard.stopped() {
		req.Tools, req.ToolChoice, req.ParallelToolCalls = nil, nil, nil
		req.Messages = append(req.Messages, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: finalAnswer})
	}
	return req
}

func clean(msgs []openai.ChatCompletionMessage) []openai.ChatCompletionMessage {
	out := make([]openai.ChatCompletionMessage, len(msgs))
	copy(out, msgs)
	for i := range out {
		if out[i].Role == openai.ChatMessageRoleSystem {
			out[i].Content = withoutNibText(out[i].Content)
		}
	}
	return out
}

func (l hostPromptLLM) Ask(ctx context.Context, f cogito.Fragment) (cogito.Fragment, error) {
	f.Messages = clean(f.Messages)
	return l.LLM.Ask(ctx, f)
}

func (l hostPromptLLM) CreateChatCompletion(ctx context.Context, req openai.ChatCompletionRequest) (cogito.LLMReply, cogito.LLMUsage, error) {
	return l.LLM.CreateChatCompletion(ctx, l.prepare(req))
}

// hostPromptStreamingLLM is the same for a model that streams.
type hostPromptStreamingLLM struct {
	hostPromptLLM
	stream cogito.StreamingLLM
}

func (l hostPromptStreamingLLM) CreateChatCompletionStream(ctx context.Context, req openai.ChatCompletionRequest) (<-chan cogito.StreamEvent, error) {
	return l.stream.CreateChatCompletionStream(ctx, l.prepare(req))
}

// forHost wraps llm so that its requests carry the host's prompt only, and
// offer no tools once guard has stopped the tool loop.
func forHost(llm cogito.LLM, guard *repeatGuard) cogito.LLM {
	if s, ok := llm.(cogito.StreamingLLM); ok {
		return hostPromptStreamingLLM{hostPromptLLM: hostPromptLLM{LLM: llm, guard: guard}, stream: s}
	}
	return hostPromptLLM{LLM: llm, guard: guard}
}
