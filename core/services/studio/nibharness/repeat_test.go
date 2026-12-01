package nibharness_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/mudler/cogito"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/sashabaranov/go-openai"

	"github.com/mudler/LocalAI/core/services/studio/nibharness"
	"github.com/mudler/LocalAI/core/services/studio/session"
)

// repeatingLLM calls a tool on every request that offers tools, with the
// arguments args gives for the n-th call; a request without tools gets text.
type repeatingLLM struct {
	recordingLLM
	call  string
	args  func(n int) string
	calls int
}

func (r *repeatingLLM) CreateChatCompletion(ctx context.Context, req openai.ChatCompletionRequest) (cogito.LLMReply, cogito.LLMUsage, error) {
	r.record("CreateChatCompletion", req.Messages, req.Tools)
	msg := openai.ChatCompletionMessage{Role: "assistant", Content: "I could not find it."}
	if len(req.Tools) > 0 {
		r.mu.Lock()
		r.calls++
		n := r.calls
		r.mu.Unlock()
		msg = openai.ChatCompletionMessage{Role: "assistant", ToolCalls: []openai.ToolCall{{ID: fmt.Sprintf("call-%d", n), Type: "function",
			Function: openai.FunctionCall{Name: r.call, Arguments: r.args(n)}}}}
	}
	return cogito.LLMReply{ChatCompletionResponse: openai.ChatCompletionResponse{Choices: []openai.ChatCompletionChoice{{Message: msg}}}},
		cogito.LLMUsage{PromptTokens: 10, TotalTokens: 11}, nil
}

// toolRequests counts the requests that offered tools.
func (r *repeatingLLM) toolRequests() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, t := range r.tools {
		if len(t) > 0 {
			n++
		}
	}
	return n
}

// notes counts the tool results that told the model it repeats itself, in the
// last request the model got.
func (r *repeatingLLM) notes() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.messages) == 0 {
		return 0
	}
	n := 0
	for _, m := range r.messages[len(r.messages)-1] {
		if m.Role == openai.ChatMessageRoleTool && strings.Contains(m.Content, "Do not repeat it") {
			n++
		}
	}
	return n
}

// searchTool is a search that finds nothing and counts its runs; result, when
// set, gives the output of the n-th run.
type searchTool struct {
	mu     sync.Mutex
	runs   int
	result func(n int) string
}

func (s *searchTool) tool() session.Tool {
	return session.Tool{Name: "tool_search", Description: "find a tool",
		Schema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"limit":{"type":"integer"}}}`),
		Run: func(context.Context, json.RawMessage) (string, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.runs++
			if s.result != nil {
				return s.result(s.runs), nil
			}
			return "No tool matches.", nil
		}}
}

func (s *searchTool) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runs
}

// pausedEvents collects the events of a session and counts the paused ones.
type pausedEvents struct {
	mu     sync.Mutex
	events []session.Event
}

func (p *pausedEvents) emit(e session.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, e)
}

func (p *pausedEvents) paused() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, e := range p.events {
		if e.Kind == session.KindPaused {
			n++
		}
	}
	return n
}

var _ = Describe("a tool call the model repeats", func() {
	const limit = 40

	startWith := func(llm *repeatingLLM, tool *searchTool, ev *pausedEvents) session.HarnessSession {
		return start(&llm.recordingLLM, session.HarnessEnv{Tools: []session.Tool{tool.tool()}, Emit: ev.emit},
			func(m *nibharness.Model) { m.LLM = llm; m.Agent.Iterations = limit })
	}

	It("runs twice, then gets a note, then ends the tool loop long before the step limit", func() {
		// The same call in other key order and spacing is the same call.
		llm := &repeatingLLM{call: "tool_search", args: func(n int) string {
			if n%2 == 0 {
				return `{ "limit": 5, "query": "nfon" }`
			}
			return `{"query":"nfon","limit":5}`
		}}
		tool := &searchTool{}
		ev := &pausedEvents{}
		hs := startWith(llm, tool, ev)
		send(hs, "call the phone system")

		Expect(tool.count()).To(Equal(2), "an identical call with the same result runs only twice")
		Expect(llm.toolRequests()).To(Equal(4), "the loop ends at the call after the note, not at the step limit of %d", limit)
		Expect(llm.notes()).To(Equal(2), "the third and the fourth call get the note instead of a run")

		llm.mu.Lock()
		last := llm.messages[len(llm.messages)-1]
		lastTools := llm.tools[len(llm.tools)-1]
		llm.mu.Unlock()
		Expect(lastTools).To(BeEmpty(), "the final request offers no tools")
		Expect(last[len(last)-1].Role).To(Equal(openai.ChatMessageRoleUser))
		Expect(last[len(last)-1].Content).To(ContainSubstring("Provide a final response"), "the model is asked for its answer as at the step limit")
		Expect(ev.paused()).To(Equal(1), "the turn ends as paused, as at the step limit")
	})

	It("runs a call with other arguments every time", func() {
		llm := &repeatingLLM{call: "tool_search", args: func(n int) string { return fmt.Sprintf(`{"query":"nfon %d"}`, n) }}
		tool := &searchTool{}
		ev := &pausedEvents{}
		hs := start(&llm.recordingLLM, session.HarnessEnv{Tools: []session.Tool{tool.tool()}, Emit: ev.emit},
			func(m *nibharness.Model) { m.LLM = llm; m.Agent.Iterations = 6 })
		send(hs, "call the phone system")

		Expect(llm.toolRequests()).To(BeNumerically(">=", 6), "only the step limit ends this loop")
		Expect(tool.count()).To(Equal(llm.toolRequests()), "every call with new arguments runs")
		Expect(llm.notes()).To(BeZero())
	})

	It("runs an identical call every time while its result changes", func() {
		llm := &repeatingLLM{call: "tool_search", args: func(int) string { return `{"query":"job 7"}` }}
		tool := &searchTool{result: func(n int) string { return fmt.Sprintf("%d%% done", n*10) }}
		ev := &pausedEvents{}
		hs := start(&llm.recordingLLM, session.HarnessEnv{Tools: []session.Tool{tool.tool()}, Emit: ev.emit},
			func(m *nibharness.Model) { m.LLM = llm; m.Agent.Iterations = 6 })
		send(hs, "wait for the job")

		Expect(tool.count()).To(Equal(llm.toolRequests()), "a call whose result changes is not a loop")
		Expect(tool.count()).To(BeNumerically(">=", 6))
		Expect(llm.notes()).To(BeZero())
	})

	It("forgets the calls of a turn when the next turn starts", func() {
		llm := &repeatingLLM{call: "tool_search", args: func(int) string { return `{"query":"nfon"}` }}
		tool := &searchTool{}
		ev := &pausedEvents{}
		hs := startWith(llm, tool, ev)
		send(hs, "call the phone system")
		Expect(tool.count()).To(Equal(2))
		before := llm.toolRequests()

		send(hs, "try once more")
		Expect(tool.count()).To(Equal(4), "the same call runs again in a new turn")
		Expect(llm.toolRequests()-before).To(Equal(4), "the new turn has its own count")
		Expect(ev.paused()).To(Equal(2))
	})
})
