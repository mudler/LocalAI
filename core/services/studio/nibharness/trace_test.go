package nibharness_test

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/mudler/cogito"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/sashabaranov/go-openai"

	"github.com/mudler/LocalAI/core/services/studio/session"
)

// streamingCallingLLM asks for two calls of a tool on its first streamed
// request, with their arguments cut in pieces, then answers.
type streamingCallingLLM struct {
	recordingLLM
	call string
	// noIDs leaves the calls without an id, as some model servers do.
	noIDs bool
	n     int
}

func (s *streamingCallingLLM) CreateChatCompletionStream(_ context.Context, req openai.ChatCompletionRequest) (<-chan cogito.StreamEvent, error) {
	s.record("CreateChatCompletionStream", req.Messages, req.Tools)
	s.mu.Lock()
	s.n++
	first := s.n == 1
	s.mu.Unlock()
	events := []cogito.StreamEvent{
		{Type: cogito.StreamEventContent, Content: "all "},
		{Type: cogito.StreamEventContent, Content: "done"},
		{Type: cogito.StreamEventDone, FinishReason: "stop"},
	}
	if first {
		events = []cogito.StreamEvent{
			{Type: cogito.StreamEventReasoning, Content: "two "},
			{Type: cogito.StreamEventReasoning, Content: "calls"},
			{Type: cogito.StreamEventToolCall, ToolCallIndex: 0, ToolCallID: "call-a", ToolName: s.call, ToolArgs: `{"q":`},
			{Type: cogito.StreamEventToolCall, ToolCallIndex: 1, ToolCallID: "call-b", ToolName: s.call},
			{Type: cogito.StreamEventToolCall, ToolCallIndex: 0, ToolArgs: `"one"}`},
			{Type: cogito.StreamEventToolCall, ToolCallIndex: 1, ToolArgs: `{"q":"two"}`},
			{Type: cogito.StreamEventDone, FinishReason: "tool_calls"},
		}
	}
	if s.noIDs {
		for i := range events {
			events[i].ToolCallID = ""
		}
	}
	ch := make(chan cogito.StreamEvent, len(events))
	for _, e := range events {
		ch <- e
	}
	close(ch)
	return ch, nil
}

// traceLog collects the steps a harness reports.
type traceLog struct {
	mu    sync.Mutex
	steps []session.TraceStep
}

func (t *traceLog) begin() func(session.TraceStep) { return t.add }

func (t *traceLog) add(s session.TraceStep) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.steps = append(t.steps, s)
}

func (t *traceLog) last() session.TraceStep {
	t.mu.Lock()
	defer t.mu.Unlock()
	Expect(t.steps).ToNot(BeEmpty(), "nothing was traced")
	return t.steps[len(t.steps)-1]
}

func (t *traceLog) all() []session.TraceStep {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]session.TraceStep(nil), t.steps...)
}

// lookup is a host tool whose schema is not in alphabetical order.
func lookup() session.Tool {
	return session.Tool{
		Name: "lookup", Description: "looks a thing up",
		Schema: json.RawMessage(`{"type":"object","properties":{"zeta":{"type":"string"},"q":{"type":"string"}}}`),
		Run: func(_ context.Context, args json.RawMessage) (string, error) {
			return "found " + string(args), nil
		},
	}
}

func expectSchemaAsSent(step session.TraceStep) {
	for _, t := range step.Tools {
		if t.Function != nil && t.Function.Name == "lookup" {
			raw, err := json.Marshal(t.Function.Parameters)
			Expect(err).ToNot(HaveOccurred())
			Expect(string(raw)).To(MatchRegexp(`"zeta".*"q"`), "the schema is not in the host's order")
			return
		}
	}
	Fail("the step holds no schema of the host tool")
}

// byRole returns the messages of a step with the role.
func byRole(step session.TraceStep, role string) []openai.ChatCompletionMessage {
	var out []openai.ChatCompletionMessage
	for _, m := range step.Messages {
		if m.Role == role {
			out = append(out, m)
		}
	}
	return out
}

var _ = Describe("the model trace", func() {
	It("holds the schemas as sent, the call, its result and the answer of a tool turn", func() {
		log := &traceLog{}
		llm := &callingLLM{call: "lookup", args: `{"q":"x"}`}
		hs := startLLM(llm, session.HarnessEnv{Tools: []session.Tool{lookup()}, Trace: log.begin})
		send(hs, "find it")

		step := log.last()
		expectSchemaAsSent(step)
		system := byRole(step, "system")
		Expect(system).ToNot(BeEmpty())
		Expect(system[0].Content).ToNot(ContainSubstring("AI terminal assistant"), "the request is traced as sent")
		assistant := byRole(step, "assistant")
		Expect(assistant).To(HaveLen(2))
		Expect(assistant[0].ToolCalls).To(HaveLen(1))
		Expect(assistant[0].ToolCalls[0].Function.Arguments).To(Equal(`{"q":"x"}`))
		results := byRole(step, "tool")
		Expect(results).To(HaveLen(1))
		Expect(results[0].Content).To(ContainSubstring("found"))
		Expect(step.Messages[len(step.Messages)-1].Content).To(Equal("all done"))
	})

	It("puts the pieces of streamed tool calls together", func() {
		log := &traceLog{}
		llm := &streamingCallingLLM{call: "lookup"}
		hs := startLLM(llm, session.HarnessEnv{Tools: []session.Tool{lookup()}, Trace: log.begin})
		send(hs, "find both")

		// The first step's reply is the trace's own reassembly; later steps
		// hold the tool loop's copy of it.
		steps := log.all()
		Expect(len(steps)).To(BeNumerically(">=", 2))
		expectSchemaAsSent(steps[0])
		reply := steps[0].Messages[len(steps[0].Messages)-1]
		Expect(reply.Role).To(Equal("assistant"))
		Expect(reply.ReasoningContent).To(Equal("two calls"))
		Expect(reply.ToolCalls).To(HaveLen(2))
		for i, want := range []struct{ id, args string }{{"call-a", `{"q":"one"}`}, {"call-b", `{"q":"two"}`}} {
			call := reply.ToolCalls[i]
			Expect(call.ID).To(Equal(want.id))
			Expect(call.Type).To(Equal(openai.ToolTypeFunction))
			Expect(call.Function.Name).To(Equal("lookup"))
			Expect(call.Function.Arguments).To(Equal(want.args))
		}
		step := log.last()
		Expect(byRole(step, "tool")).To(HaveLen(2))
		Expect(step.Messages[len(step.Messages)-1].Content).To(Equal("all done"))
	})

	DescribeTable("keeps a tool turn in one segment",
		func(llm cogito.LLM) {
			log := &traceLog{}
			send(startLLM(llm, session.HarnessEnv{Tools: []session.Tool{lookup()}, Trace: log.begin}), "find it")

			steps := log.all()
			Expect(len(steps)).To(BeNumerically(">=", 2))
			trace := session.TurnTrace{Turn: 1}
			for _, s := range steps {
				trace.Add(s, 4<<20)
			}
			Expect(trace.Truncated).To(BeFalse())
			Expect(trace.Segments).To(HaveLen(1))
			Expect(byRole(trace.Segments[0], "tool")).ToNot(BeEmpty())
		},
		Entry("not streamed", &callingLLM{call: "lookup", args: `{"q":"x"}`}),
		Entry("streamed", &streamingCallingLLM{call: "lookup"}),
		Entry("streamed, calls with no id", &streamingCallingLLM{call: "lookup", noIDs: true}),
	)
})
