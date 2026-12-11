package nibharness_test

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/mudler/cogito"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/sashabaranov/go-openai"

	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/studio/nibharness"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// wireLLM sends each request over the wire format and records the tools string
// the chat route would hand to the backend.
type wireLLM struct {
	mu    sync.Mutex
	tools []string
}

func (w *wireLLM) Ask(_ context.Context, f cogito.Fragment) (cogito.Fragment, error) {
	return f.AddMessage(cogito.AssistantMessageRole, "ok"), nil
}

func (w *wireLLM) CreateChatCompletion(_ context.Context, req openai.ChatCompletionRequest) (cogito.LLMReply, cogito.LLMUsage, error) {
	defer GinkgoRecover()
	body, err := json.Marshal(req)
	Expect(err).NotTo(HaveOccurred())
	var got schema.OpenAIRequest
	Expect(json.Unmarshal(body, &got)).To(Succeed())
	if len(got.Tools) > 0 {
		tools, err := json.Marshal(got.Tools)
		Expect(err).NotTo(HaveOccurred())
		w.mu.Lock()
		w.tools = append(w.tools, string(tools))
		w.mu.Unlock()
	}
	return cogito.LLMReply{ChatCompletionResponse: openai.ChatCompletionResponse{
		Choices: []openai.ChatCompletionChoice{{Message: openai.ChatCompletionMessage{Role: "assistant", Content: "ok"}}},
	}}, cogito.LLMUsage{}, nil
}

func (w *wireLLM) seen() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.tools...)
}

var _ = Describe("tool parameter property order", func() {
	const authored = `{"type":"object","properties":{"contacts":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"},"jobTitle":{"type":"string"},"email":{"type":"string"},"phone":{"type":"string"}},"required":["name"]}}},"required":["contacts"]}`

	// The tools go through an in-memory MCP server and client, which decode
	// every schema into a map.
	It("reaches the model request from a host tool", func() {
		llm := &wireLLM{}
		h := nibharness.New(nibharness.Config{LLM: func(workspace.Actor) (nibharness.Model, error) {
			return nibharness.Model{LLM: llm, Name: "host-model"}, nil
		}})
		hs, err := h.Start(context.Background(), session.HarnessEnv{
			Dir: GinkgoT().TempDir(), SystemPrompt: "You are a test.",
			Actor: workspace.Actor{Principal: "alice", ChatID: "c1"},
			Emit:  func(session.Event) {},
			Tools: []session.Tool{{Name: "save", Description: "save contacts", Schema: json.RawMessage(authored),
				Run: func(context.Context, json.RawMessage) (string, error) { return "", nil }}},
		})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = hs.Close() })
		Expect(hs.Send(context.Background(), "hello")).To(Succeed())

		Eventually(llm.seen).Should(ContainElement(ContainSubstring(authored)))
	})
})
